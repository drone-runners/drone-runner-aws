package azure

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/drone/runner-go/logger"

	"github.com/drone-runners/drone-runner-aws/app/drivers"
	"github.com/drone-runners/drone-runner-aws/app/lehelper"
	"github.com/drone-runners/drone-runner-aws/app/oshelp"
	ierrors "github.com/drone-runners/drone-runner-aws/app/types"
	"github.com/drone-runners/drone-runner-aws/command/harness/storage"
	"github.com/drone-runners/drone-runner-aws/types"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/compute/armcompute"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/network/armnetwork"
	"github.com/dchest/uniuri"
)

var _ drivers.Driver = (*config)(nil)

type config struct {
	tenantID          string
	clientID          string
	clientSecret      string
	subscriptionID    string
	resourceGroupName string

	securityGroupName string

	rootDir      string
	id           string
	securityType string

	location string // region, example: East US

	// image data
	publisher string
	offer     string
	sku       string
	version   string

	IPAddress string

	size        string
	tags        map[string]string
	zones       []*string
	userData    string
	userDataKey string

	username string
	password string

	// network configuration
	privateIP  bool   // if true, don't create public IP
	vnetName   string // existing VNet name (optional)
	subnetName string // existing subnet name (optional)

	service *armcompute.VirtualMachinesClient
	cred    azcore.TokenCredential
}

func New(opts ...Option) (drivers.Driver, error) {
	p := new(config)
	for _, opt := range opts {
		opt(p)
	}

	if p.tenantID == "" || p.clientID == "" || p.clientSecret == "" || p.subscriptionID == "" {
		return nil, errors.New("missing required azure account credentials (tenant_id, client_id, client_secret, subscription_id)")
	}
	if p.service == nil {
		cred, err := azidentity.NewClientSecretCredential(p.tenantID, p.clientID, p.clientSecret, nil)
		p.cred = cred
		if err != nil {
			return nil, err
		}

		p.service, err = armcompute.NewVirtualMachinesClient(p.subscriptionID, cred, nil)
		if err != nil {
			return nil, err
		}
	}
	return p, nil
}

func (c *config) RootDir() string {
	return c.rootDir
}

func (c *config) DriverName() string {
	return string(types.Azure)
}

func (c *config) InstanceType() string {
	return c.offer
}

func (c *config) CanHibernate() bool {
	return false
}

func (c *config) GetFullyQualifiedImage(_ context.Context, config *types.VMImageConfig) (string, error) {
	return c.offer, nil
}

func (c *config) Zones() string {
	var z string
	if len(z) == 1 {
		return *c.zones[0]
	}
	for _, zone := range c.zones {
		z = fmt.Sprintf("%s%s,", z, *zone)
	}

	return z
}

// ReserveCapacity reserves capacity for a VM
func (c *config) ReserveCapacity(ctx context.Context, opts *types.InstanceCreateOpts) (*types.CapacityReservation, error) {
	return nil, &ierrors.ErrCapacityReservationNotSupported{Driver: c.DriverName()}
}

// DestroyCapacity destroys capacity for a VM
func (c *config) DestroyCapacity(ctx context.Context, capacity *types.CapacityReservation) (err error) {
	return &ierrors.ErrCapacityReservationNotSupported{Driver: c.DriverName()}
}

func azureCreateTags(poolTags map[string]string, opts *types.InstanceCreateOpts) map[string]*string {
	tags := map[string]*string{}
	for k, v := range poolTags {
		tagValue := v
		tags[k] = &tagValue
	}
	if opts.EphemeralDelegate {
		for k, v := range opts.VMLabels {
			tagValue := v
			tags[k] = &tagValue
		}
	}
	return tags
}

func (c *config) cleanupEphemeralCreate(name string, createErr error, logr logger.Logger) {
	if createErr == nil {
		return
	}
	if _, destroyErr := c.DestroyInstanceAndStorage(context.Background(), []*types.Instance{{ID: name}}, nil); destroyErr != nil {
		logr.WithError(destroyErr).Warnln("azure: failed to clean up ephemeral VM after create failure")
	}
}

func (c *config) subnetForCreate(ctx context.Context, useExistingNetwork bool, vnetName, subnetName string, logr logger.Logger) (string, error) {
	if useExistingNetwork {
		subnet, subnetErr := c.getExistingSubnet(ctx, vnetName, subnetName)
		if subnetErr != nil {
			logr.WithError(subnetErr).Error("could not get existing subnet")
			return "", subnetErr
		}
		if subnet.ID == nil {
			err := errors.New("existing subnet has nil ID")
			logr.WithError(err).Error("could not get subnet ID")
			return "", err
		}
		logr.Debugf("using existing VNet: %s, Subnet: %s", vnetName, subnetName)
		return *subnet.ID, nil
	}
	if _, err := c.createVirtualNetwork(ctx, vnetName); err != nil {
		logr.WithError(err).Error("could not create virtual network")
		return "", err
	}
	subnet, subnetErr := c.createSubnets(ctx, subnetName, vnetName)
	if subnetErr != nil {
		logr.WithError(subnetErr).Error("could not create subnet")
		return "", subnetErr
	}
	if subnet.ID == nil {
		err := errors.New("created subnet has nil ID")
		logr.WithError(err).Error("could not get subnet ID")
		return "", err
	}
	return *subnet.ID, nil
}

func (c *config) networkInterfaceForCreate(ctx context.Context, networkInterfaceName, publicIPName, subnetID string, logr logger.Logger) (*armnetwork.Interface, error) {
	if c.privateIP {
		networkInterface, err := c.createNetworkInterfacePrivate(ctx, networkInterfaceName, subnetID)
		if err != nil {
			logr.WithError(err).Error("could not create network interface (private)")
			return nil, err
		}
		c.IPAddress = c.getPrivateIPFromInterface(networkInterface)
		if c.IPAddress == "" {
			err = errors.New("failed to get private IP address from network interface")
			logr.WithError(err).Error("could not obtain private IP")
			return nil, err
		}
		logr.Infof("azure: using private IP: %s", c.IPAddress)
		return networkInterface, nil
	}
	publicIP, publicIPErr := c.createPublicIP(ctx, publicIPName)
	if publicIPErr != nil {
		logr.WithError(publicIPErr).Error("could not create public IP")
		return nil, publicIPErr
	}
	if publicIP.Properties == nil || publicIP.Properties.IPAddress == nil {
		err := errors.New("failed to get public IP address: properties or IP address is nil")
		logr.WithError(err).Error("could not obtain public IP")
		return nil, err
	}
	c.IPAddress = *publicIP.Properties.IPAddress
	networkInterface, err := c.createNetworkInterface(ctx, networkInterfaceName, subnetID, *publicIP.ID)
	if err != nil {
		logr.WithError(err).Error("could not create network interface")
		return nil, err
	}
	return networkInterface, nil
}

func (c *config) Create(ctx context.Context, opts *types.InstanceCreateOpts) (instance *types.Instance, err error) {
	sanitizedRunnerName := strings.ReplaceAll(opts.RunnerName, " ", "-")
	sanitizedPoolName := strings.ReplaceAll(opts.PoolName, " ", "-")
	var name = fmt.Sprintf("%s-%s-%s", sanitizedRunnerName, sanitizedPoolName, uniuri.NewLen(8)) //nolint:mnd
	vnetName := fmt.Sprintf("%s-vnet", name)
	subnetName := fmt.Sprintf("%s-subnet", name)
	publicIPName := fmt.Sprintf("%s-publicip", name)
	networkInterfaceName := fmt.Sprintf("%s-networkinterface", name)
	diskName := fmt.Sprintf("%s-disk", name)

	// Use existing VNet/Subnet if provided
	useExistingNetwork := c.vnetName != "" && c.subnetName != ""
	if useExistingNetwork {
		vnetName = c.vnetName
		subnetName = c.subnetName
	}

	tags := azureCreateTags(c.tags, opts)

	logr := logger.FromContext(ctx).
		WithField("cloud", types.Azure).
		WithField("name", name).
		WithField("image", c.InstanceType()).
		WithField("pool", opts.PoolName).
		WithField("zone", c.zones).
		WithField("image", c.offer).
		WithField("size", c.size).
		WithField("private_ip", c.privateIP)

	if opts.EphemeralDelegate {
		// No store row exists for a later cleanup, so remove whatever this create built.
		defer func() {
			c.cleanupEphemeralCreate(name, err, logr)
		}()
	}

	logr.Info("starting Azure Setup")

	_, err = c.createResourceGroup(ctx)
	if err != nil {
		logr.WithError(err).Errorln("failed to get/create resource group")
		return
	}

	subnetID, err := c.subnetForCreate(ctx, useExistingNetwork, vnetName, subnetName, logr)
	if err != nil {
		return nil, err
	}
	networkInterface, err := c.networkInterfaceForCreate(ctx, networkInterfaceName, publicIPName, subnetID, logr)
	if err != nil {
		return nil, err
	}

	// create the instance
	startTime := time.Now()

	userData, err := lehelper.GenerateUserdata(c.userData, opts)
	if err != nil {
		logr.WithError(err).
			Errorln("azure: failed to generate user data")
		return nil, err
	}
	uData := base64.StdEncoding.EncodeToString([]byte(userData))

	logr.Traceln("azure: creating VM")
	var imageReference *armcompute.ImageReference
	if c.id != "" {
		imageReference = &armcompute.ImageReference{
			ID: to.Ptr(c.id),
		}
	} else {
		imageReference = &armcompute.ImageReference{
			Publisher: to.Ptr(c.publisher),
			Offer:     to.Ptr(c.offer),
			SKU:       to.Ptr(c.sku),
			Version:   to.Ptr(c.version),
		}
	}

	var in = armcompute.VirtualMachine{
		Location: to.Ptr(c.location),
		Zones:    c.zones,
		Tags:     tags,
		Properties: &armcompute.VirtualMachineProperties{
			HardwareProfile: &armcompute.HardwareProfile{
				VMSize: to.Ptr(armcompute.VirtualMachineSizeTypes(c.size)),
			},
			StorageProfile: &armcompute.StorageProfile{
				ImageReference: imageReference,
				OSDisk: &armcompute.OSDisk{
					Name:         to.Ptr(diskName),
					CreateOption: to.Ptr(armcompute.DiskCreateOptionTypesFromImage),
					Caching:      to.Ptr(armcompute.CachingTypesReadWrite),
					ManagedDisk: &armcompute.ManagedDiskParameters{
						StorageAccountType: to.Ptr(armcompute.StorageAccountTypesStandardLRS), // OSDisk type Standard/Premium HDD/SSD
					},
				},
			},
			OSProfile: &armcompute.OSProfile{ //
				ComputerName:             to.Ptr("vm-runner"),
				AdminUsername:            to.Ptr(c.username),
				AdminPassword:            to.Ptr(c.password),
				CustomData:               to.Ptr(uData),
				AllowExtensionOperations: to.Ptr(true),
			},
			NetworkProfile: &armcompute.NetworkProfile{
				NetworkInterfaces: []*armcompute.NetworkInterfaceReference{
					{
						ID: to.Ptr(*networkInterface.ID),
					},
				},
			},
		},
	}

	if c.securityType != "" {
		securityProfile := &armcompute.SecurityProfile{
			SecurityType: (*armcompute.SecurityTypes)(&c.securityType),
		}
		in.Properties.SecurityProfile = securityProfile
	}

	poller, err := c.service.BeginCreateOrUpdate(ctx, c.resourceGroupName, name, in, nil)
	if err != nil {
		return nil, err
	}
	vm, err := poller.PollUntilDone(ctx, nil)
	if err != nil {
		return nil, err
	}
	// if windows add extension to vm
	if opts.OS == oshelp.OSWindows {
		_, extensionErr := c.addExtension(ctx, name)
		if extensionErr != nil {
			return nil, extensionErr
		}
	}

	logr.Debugln("instance insert operation completed")

	logr.
		WithField("ip", vm.ID).
		WithField("time", fmt.Sprintf("%.2fs", time.Since(startTime).Seconds())).
		Debugln("azure: [provision] VM provisioned")

	instanceMap := c.mapToInstance(&vm, opts)
	logr.
		WithField("ip", instanceMap.Address).
		WithField("time", fmt.Sprintf("%.2fs", time.Since(startTime).Seconds())).
		Debugln("azure: [provision] complete")

	return &instanceMap, nil
}

func (c *config) Destroy(ctx context.Context, instances []*types.Instance) ([]*types.Instance, error) {
	return c.DestroyInstanceAndStorage(ctx, instances, nil)
}

func (c *config) DestroyInstanceAndStorage(ctx context.Context, instances []*types.Instance, _ *storage.CleanupType) ([]*types.Instance, error) {
	var instanceIDs []string
	for _, instance := range instances {
		instanceIDs = append(instanceIDs, instance.ID)
	}
	logr := logger.FromContext(ctx).
		WithField("cloud", types.Azure).
		WithField("image", c.InstanceType()).
		WithField("zone", c.zones).
		WithField("image", c.offer).
		WithField("size", c.size)

	if c.resourceGroupName == "" {
		c.resourceGroupName = defaultResourceGroup
	}
	if len(instanceIDs) == 0 {
		return nil, nil
	}

	// Check if using existing network (don't delete VNet if so)
	useExistingNetwork := c.vnetName != "" && c.subnetName != ""

	for _, instanceID := range instanceIDs {
		vnetName := fmt.Sprintf("%s-vnet", instanceID)
		publicIPName := fmt.Sprintf("%s-publicip", instanceID)
		networkInterfaceName := fmt.Sprintf("%s-networkinterface", instanceID)
		diskName := fmt.Sprintf("%s-disk", instanceID)

		poller, err := c.service.BeginDelete(ctx, c.resourceGroupName, instanceID, nil)
		switch {
		case isNotFound(err):
			logr.Warnln("azure: VM not found, continuing with resource cleanup")
		case err != nil:
			return nil, err
		default:
			if _, err = poller.PollUntilDone(ctx, nil); err != nil && !isNotFound(err) {
				return nil, err
			}
		}
		logr.Info("azure: begin delete VM")
		err = c.deleteNetworkInterface(ctx, networkInterfaceName)
		if err != nil && !isNotFound(err) {
			logr.Errorln(err)
			return nil, err
		}
		logr.Info("azure: deleted network interface: ", networkInterfaceName)

		// Only delete public IP if we're not using private IP mode
		if !c.privateIP {
			err = c.deletePublicIP(ctx, publicIPName)
			if err != nil && !isNotFound(err) {
				logr.Errorln(err)
				return nil, err
			}
			logr.Info("azure: deleted public ip: ", publicIPName)
		}

		// Only delete VNet if we're not using an existing network
		if !useExistingNetwork {
			err = c.deleteVirtualNetWork(ctx, vnetName)
			if err != nil && !isNotFound(err) {
				logr.Errorln(err)
				return nil, err
			}
			logr.Info("azure: deleted virtual network: ", vnetName)
		}
		err = c.deleteDisk(ctx, diskName)
		if err != nil && !isNotFound(err) {
			logr.Errorln(err)
			return nil, err
		}
		logr.Info("azure: deleted disk: ", diskName)
		logr.Info("azure: VM deleted")
	}
	return nil, nil
}

// isNotFound reports whether err is an Azure 404, meaning the resource is already gone.
func isNotFound(err error) bool {
	var respErr *azcore.ResponseError
	return errors.As(err, &respErr) && respErr.StatusCode == http.StatusNotFound
}

func (c *config) Hibernate(_ context.Context, _, _, _ string) error {
	return errors.New("unimplemented")
}

func (c *config) Start(_ context.Context, _ *types.Instance, _ string) (ipAddress string, err error) {
	return "", errors.New("unimplemented")
}

func (c *config) Ping(ctx context.Context) error {
	_, err := azidentity.NewClientSecretCredential(c.tenantID, c.clientID, c.clientSecret, nil)
	if err != nil {
		return err
	}
	return nil
}

func (c *config) Logs(ctx context.Context, instanceID string) (string, error) {
	return "", nil
}

func (c *config) SetTags(ctx context.Context, instance *types.Instance,
	tags map[string]string) error {
	return nil
}

func (c *config) SetLabels(context.Context, *types.Instance, map[string]string) error {
	return nil
}

func (c *config) mapToInstance(vm *armcompute.VirtualMachinesClientCreateOrUpdateResponse, opts *types.InstanceCreateOpts) types.Instance {
	return types.Instance{
		ID:           *vm.Name,
		Name:         *vm.Name,
		Provider:     types.Azure,
		State:        types.StateProvisioning,
		Pool:         opts.PoolName,
		Image:        c.offer,
		Zone:         c.Zones(),
		Size:         c.size,
		Platform:     opts.Platform,
		Address:      c.IPAddress,
		CACert:       opts.CACert,
		CAKey:        opts.CAKey,
		TLSCert:      opts.TLSCert,
		TLSKey:       opts.TLSKey,
		Started:      vm.Properties.TimeCreated.Unix(),
		Updated:      time.Now().Unix(),
		IsHibernated: false,
		Port:         lehelper.LiteEnginePort,
	}
}

// List returns VMs in the configured resource group whose tags contain every
// key/value pair in labels. Azure has no server-side tag filter on the VM
// list API, so matching is done client-side. An empty filter is rejected.
func (c *config) List(ctx context.Context, labels map[string]string) ([]*types.Instance, error) {
	if len(labels) == 0 {
		return nil, drivers.ErrListFilterRequired
	}
	resourceGroup := c.resourceGroupName
	if resourceGroup == "" {
		resourceGroup = defaultResourceGroup
	}

	var out []*types.Instance
	pager := c.service.NewListPager(resourceGroup, nil)
	for pager.More() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("azure: list virtual machines: %w", err)
		}
		for _, vm := range page.Value {
			if vm == nil || vm.Name == nil {
				continue
			}
			tags := azureTagMap(vm.Tags)
			if !drivers.MatchLabels(tags, labels) {
				continue
			}
			out = append(out, c.listedInstance(vm, tags))
		}
	}
	return out, nil
}

func azureTagMap(tags map[string]*string) map[string]string {
	m := make(map[string]string, len(tags))
	for k, v := range tags {
		if v != nil {
			m[k] = *v
		}
	}
	return m
}

// listedInstance maps a listed VM to an Instance usable by Destroy, which
// keys every resource off the VM name stored in ID.
func (c *config) listedInstance(vm *armcompute.VirtualMachine, tags map[string]string) *types.Instance {
	inst := &types.Instance{
		ID:       *vm.Name,
		Name:     *vm.Name,
		Provider: types.Azure,
		Image:    c.offer,
		Zone:     c.Zones(),
		Size:     c.size,
		Labels:   drivers.MarshalListLabels(tags),
		Port:     lehelper.LiteEnginePort,
	}
	if vm.Location != nil {
		inst.Region = *vm.Location
	}
	if len(vm.Zones) > 0 && vm.Zones[0] != nil {
		inst.Zone = *vm.Zones[0]
	}
	if p := vm.Properties; p != nil {
		if p.HardwareProfile != nil && p.HardwareProfile.VMSize != nil {
			inst.Size = string(*p.HardwareProfile.VMSize)
		}
		if p.TimeCreated != nil {
			inst.Started = p.TimeCreated.Unix()
		}
	}
	return inst
}
