package digitalocean

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/drone/runner-go/logger"

	"github.com/drone-runners/drone-runner-aws/app/drivers"
	"github.com/drone-runners/drone-runner-aws/app/lehelper"
	ierrors "github.com/drone-runners/drone-runner-aws/app/types"
	"github.com/drone-runners/drone-runner-aws/command/harness/storage"
	"github.com/drone-runners/drone-runner-aws/types"

	"github.com/dchest/uniuri"
	"github.com/digitalocean/godo"
	"golang.org/x/oauth2"
)

var _ drivers.Driver = (*config)(nil)

// config is a struct that implements drivers.Pool interface
type config struct {
	pat        string
	region     string
	size       string
	tags       []string
	FirewallID string
	SSHKeys    []string
	// configuredFirewallID is the firewall from the pool file. FirewallID may
	// also hold a firewall cached by a lite-engine create, which ephemeral
	// creates must not reuse because it opens the lite-engine port.
	configuredFirewallID string
	ephemeralFirewallMu  sync.Mutex
	ephemeralFirewallID  string
	userData             string
	rootDir              string

	image string

	hibernate bool
}

func New(opts ...Option) (drivers.Driver, error) {
	p := new(config)
	for _, opt := range opts {
		opt(p)
	}
	p.configuredFirewallID = p.FirewallID
	return p, nil
}

func (p *config) DriverName() string {
	return string(types.DigitalOcean)
}

func (p *config) InstanceType() string {
	return p.image
}

func (p *config) RootDir() string {
	return p.rootDir
}

func (p *config) CanHibernate() bool {
	return p.hibernate
}

func (p *config) GetFullyQualifiedImage(_ context.Context, config *types.VMImageConfig) (string, error) {
	// If no image name is provided, return the default image
	if config.ImageName == "" {
		return p.image, nil
	}

	// For DigitalOcean, images are identified by their slug or ID
	// The image name can be either a slug (e.g., "ubuntu-20-04-x64")
	// or an ID (numeric string)
	return config.ImageName, nil
}

func (p *config) Ping(ctx context.Context) error {
	client := newClient(ctx, p.pat)
	_, _, err := client.Droplets.List(ctx, &godo.ListOptions{})
	return err
}

// ReserveCapacity reserves capacity for a VM
func (p *config) ReserveCapacity(ctx context.Context, opts *types.InstanceCreateOpts) (*types.CapacityReservation, error) {
	return nil, &ierrors.ErrCapacityReservationNotSupported{Driver: p.DriverName()}
}

// DestroyCapacity destroys capacity for a VM
func (p *config) DestroyCapacity(ctx context.Context, capacity *types.CapacityReservation) (err error) {
	return &ierrors.ErrCapacityReservationNotSupported{Driver: p.DriverName()}
}

// Create an AWS instance for the pool, it will not perform build specific setup.
func (p *config) Create(ctx context.Context, opts *types.InstanceCreateOpts) (instance *types.Instance, err error) {
	startTime := time.Now()
	logr := logger.FromContext(ctx).
		WithField("driver", types.DigitalOcean).
		WithField("pool", opts.PoolName).
		WithField("image", p.image).
		WithField("hibernate", p.CanHibernate())
	var name = fmt.Sprintf("%s-%s-%s", opts.RunnerName, opts.PoolName, uniuri.NewLen(8)) //nolint:mnd
	logr.Infof("digitalocean: creating instance %s", name)

	userData, err := lehelper.GenerateUserdata(p.userData, opts)
	if err != nil {
		logr.WithError(err).
			Errorln("digitalocean: failed to generate user data")
		return nil, err
	}

	// create a new digitalocean request
	image, err := p.GetFullyQualifiedImage(ctx, &opts.VMImageConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to get image: %w", err)
	}

	req := &godo.DropletCreateRequest{
		Name:     name,
		Region:   p.region,
		Size:     p.size,
		Tags:     dropletTags(p.tags, opts.VMLabels),
		IPv6:     false,
		UserData: userData,
		Image: godo.DropletCreateImage{
			Slug: image,
		},
	}
	// set the ssh keys if they are provided
	if len(p.SSHKeys) > 0 {
		req.SSHKeys = createSSHKeys(p.SSHKeys)
	}
	// create droplet
	client := newClient(ctx, p.pat)
	droplet, _, err := client.Droplets.Create(ctx, req)
	if err != nil {
		logr.WithError(err).
			Errorln("cannot create instance")
		return nil, err
	}
	logr.Infof("digitalocean: instance created %s", name)
	if opts.EphemeralDelegate {
		// No store row exists for a later cleanup, so remove the droplet if create fails.
		dropletID := droplet.ID
		defer func() {
			if err == nil {
				return
			}
			if _, delErr := client.Droplets.Delete(context.Background(), dropletID); delErr != nil {
				logr.WithError(delErr).Warnln("digitalocean: failed to delete ephemeral droplet after create failure")
			}
		}()
	}
	// get firewall id
	var firewallID string
	if opts.EphemeralDelegate {
		id, getFirewallErr := p.getEphemeralFirewallID(ctx, client)
		if getFirewallErr != nil {
			logr.WithError(getFirewallErr).
				Errorln("cannot get ephemeral firewall id")
			return nil, getFirewallErr
		}
		firewallID = id
	} else {
		if p.FirewallID == "" {
			id, getFirewallErr := getFirewallID(ctx, client, len(p.SSHKeys) > 0)
			if getFirewallErr != nil {
				logr.WithError(getFirewallErr).
					Errorln("cannot get firewall id")
				return nil, getFirewallErr
			}
			p.FirewallID = id
		}
		firewallID = p.FirewallID
	}
	// setup the firewall
	_, firewallErr := client.Firewalls.AddDroplets(ctx, firewallID, droplet.ID)
	if firewallErr != nil {
		logr.WithError(firewallErr).
			Errorln("cannot assign instance to firewall")
		return nil, firewallErr
	}
	logr.Infof("digitalocean: firewall configured %s", name)
	// initialize the instance
	instance = &types.Instance{
		Name:         name,
		Provider:     types.DigitalOcean,
		State:        types.StateProvisioning,
		Pool:         opts.PoolName,
		Region:       p.region,
		Image:        image,
		Size:         p.size,
		Platform:     opts.Platform,
		CAKey:        opts.CAKey,
		CACert:       opts.CACert,
		TLSKey:       opts.TLSKey,
		TLSCert:      opts.TLSCert,
		Started:      startTime.Unix(),
		Updated:      startTime.Unix(),
		IsHibernated: false,
		Port:         lehelper.LiteEnginePort,
	}
	// poll the digitalocean endpoint for server updates and exit when a network address is allocated.
	interval := time.Duration(0)
poller:
	for {
		select {
		case <-ctx.Done():
			logr.WithField("name", instance.Name).
				Debugln("cannot ascertain network")

			return instance, ctx.Err()
		case <-time.After(interval):
			interval = time.Minute

			logr.WithField("name", instance.Name).
				Debugln("find instance network")

			droplet, _, err = client.Droplets.Get(ctx, droplet.ID)
			if err != nil {
				logr.WithError(err).
					Errorln("cannot find instance")
				return instance, err
			}
			instance.ID = fmt.Sprint(droplet.ID)
			for _, network := range droplet.Networks.V4 {
				if network.Type == "public" {
					instance.Address = network.IPAddress
				}
			}

			if instance.Address != "" {
				break poller
			}
		}
	}

	return instance, err
}

func (p *config) Destroy(ctx context.Context, instances []*types.Instance) ([]*types.Instance, error) {
	return p.DestroyInstanceAndStorage(ctx, instances, nil)
}

// DestroyInstanceAndStorage destroys the server DigitalOcean droplets.
func (p *config) DestroyInstanceAndStorage(ctx context.Context, instances []*types.Instance, _ *storage.CleanupType) ([]*types.Instance, error) {
	var instanceIDs []string
	for _, instance := range instances {
		instanceIDs = append(instanceIDs, instance.ID)
	}
	if len(instanceIDs) == 0 {
		return nil, fmt.Errorf("no instance ids provided")
	}

	logr := logger.FromContext(ctx).
		WithField("id", instanceIDs).
		WithField("driver", types.DigitalOcean)

	client := newClient(ctx, p.pat)
	for _, instanceID := range instanceIDs {
		id, err := strconv.Atoi(instanceID)
		if err != nil {
			return nil, err
		}

		_, res, err := client.Droplets.Get(ctx, id)
		if err != nil && res != nil && res.StatusCode == http.StatusNotFound {
			logr.WithError(err).
				Warnln("droplet does not exist, treating as already deleted")
			continue
		} else if err != nil {
			logr.WithError(err).
				Errorln("cannot find droplet")
			return nil, err
		}
		logr.Debugln("deleting droplet")

		delRes, err := client.Droplets.Delete(ctx, id)
		if err != nil && delRes != nil && delRes.StatusCode == http.StatusNotFound {
			logr.WithError(err).
				Warnln("droplet already deleted")
			continue
		} else if err != nil {
			logr.WithError(err).
				Errorln("deleting droplet failed")
			return nil, err
		}
		logr.Debugln("droplet deleted")
	}
	logr.Traceln("digitalocean: VM terminated")
	return nil, nil
}

func (p *config) Logs(ctx context.Context, instanceID string) (string, error) {
	return "no logs here", nil
}

func (p *config) Hibernate(_ context.Context, _, _, _ string) error {
	return nil
}

func (p *config) Start(_ context.Context, _ *types.Instance, _ string) (string, error) {
	return "", nil
}

func (p *config) SetTags(ctx context.Context, instance *types.Instance,
	tags map[string]string) error {
	return nil
}

func (p *config) SetLabels(context.Context, *types.Instance, map[string]string) error {
	return nil
}

// helper function returns a new digitalocean client.
func newClient(ctx context.Context, pat string) *godo.Client {
	return godo.NewClient(
		oauth2.NewClient(ctx, oauth2.StaticTokenSource(
			&oauth2.Token{
				AccessToken: pat,
			},
		)),
	)
}

// take a slice of ssh keys and return a slice of godo.DropletCreateSSHKey
func createSSHKeys(sshKeys []string) []godo.DropletCreateSSHKey {
	var keys []godo.DropletCreateSSHKey
	for _, key := range sshKeys {
		keys = append(keys, godo.DropletCreateSSHKey{
			Fingerprint: key,
		})
	}
	return keys
}

const ephemeralFirewallName = "harness-runner-ephemeral"

// defaultOutboundRules allows all outbound traffic.
func defaultOutboundRules() []godo.OutboundRule {
	return []godo.OutboundRule{
		{
			Protocol:  "icmp",
			PortRange: "0",
			Destinations: &godo.Destinations{
				Addresses: []string{"0.0.0.0/0", "::/0"},
			},
		},
		{
			Protocol:  "tcp",
			PortRange: "0",
			Destinations: &godo.Destinations{
				Addresses: []string{"0.0.0.0/0", "::/0"},
			},
		},
		{
			Protocol:  "udp",
			PortRange: "0",
			Destinations: &godo.Destinations{
				Addresses: []string{"0.0.0.0/0", "::/0"},
			},
		},
	}
}

// getEphemeralFirewallID returns the firewall for ephemeral droplets: the pool
// file firewall when set, otherwise a shared firewall with no inbound rules
// (SSH only when the pool has ssh keys). It never uses the lite-engine firewall.
func (p *config) getEphemeralFirewallID(ctx context.Context, client *godo.Client) (string, error) {
	if p.configuredFirewallID != "" {
		return p.configuredFirewallID, nil
	}
	p.ephemeralFirewallMu.Lock()
	defer p.ephemeralFirewallMu.Unlock()
	if p.ephemeralFirewallID != "" {
		return p.ephemeralFirewallID, nil
	}
	firewalls, _, listErr := client.Firewalls.List(ctx, &godo.ListOptions{})
	if listErr != nil {
		return "", listErr
	}
	for i := range firewalls {
		if firewalls[i].Name == ephemeralFirewallName {
			p.ephemeralFirewallID = firewalls[i].ID
			return p.ephemeralFirewallID, nil
		}
	}
	var inboundRules []godo.InboundRule
	if len(p.SSHKeys) > 0 {
		inboundRules = append(inboundRules, godo.InboundRule{
			Protocol:  "tcp",
			PortRange: "22",
			Sources: &godo.Sources{
				Addresses: []string{"0.0.0.0/0", "::/0"},
			},
		})
	}
	firewall, _, createErr := client.Firewalls.Create(ctx, &godo.FirewallRequest{
		Name:          ephemeralFirewallName,
		InboundRules:  inboundRules,
		OutboundRules: defaultOutboundRules(),
	})
	if createErr != nil {
		return "", createErr
	}
	p.ephemeralFirewallID = firewall.ID
	return p.ephemeralFirewallID, nil
}

// retrieve the runner firewall id or create a new one.
func getFirewallID(ctx context.Context, client *godo.Client, sshException bool) (string, error) {
	firewalls, _, listErr := client.Firewalls.List(ctx, &godo.ListOptions{})
	if listErr != nil {
		return "", listErr
	}
	// if the firewall already exists, return the id. NB we do not update any new firewall rules.
	for i := range firewalls {
		if firewalls[i].Name == "harness-runner" {
			return firewalls[i].ID, nil
		}
	}

	inboundRules := []godo.InboundRule{
		{
			Protocol:  "tcp",
			PortRange: "9079",
			Sources: &godo.Sources{
				Addresses: []string{"0.0.0.0/0", "::/0"},
			},
		},
	}
	if sshException {
		inboundRules = append(inboundRules, godo.InboundRule{
			Protocol:  "tcp",
			PortRange: "22",
			Sources: &godo.Sources{
				Addresses: []string{"0.0.0.0/0", "::/0"},
			},
		})
	}
	// firewall does not exist, create one.
	firewall, _, createErr := client.Firewalls.Create(ctx, &godo.FirewallRequest{
		Name:         "harness-runner",
		InboundRules: inboundRules,
		OutboundRules: []godo.OutboundRule{
			{
				Protocol:  "icmp",
				PortRange: "0",
				Destinations: &godo.Destinations{
					Addresses: []string{"0.0.0.0/0", "::/0"},
				},
			},
			{
				Protocol:  "tcp",
				PortRange: "0",
				Destinations: &godo.Destinations{
					Addresses: []string{"0.0.0.0/0", "::/0"},
				},
			},
			{
				Protocol:  "udp",
				PortRange: "0",
				Destinations: &godo.Destinations{
					Addresses: []string{"0.0.0.0/0", "::/0"},
				},
			},
		},
	})

	if createErr != nil {
		return "", createErr
	}
	return firewall.ID, nil
}

// maxTagLen is the longest tag DigitalOcean accepts.
const maxTagLen = 255

// labelTag encodes a label as a droplet tag `<key>:<value>`. Tags only allow
// letters, digits, colons, dashes and underscores, so any other character
// becomes `_`; keys also lose colons so decoding can split on the first one.
func labelTag(key, value string) string {
	tag := sanitizeTagPart(key, false) + ":" + sanitizeTagPart(value, true)
	if len(tag) > maxTagLen {
		tag = tag[:maxTagLen]
	}
	return tag
}

func sanitizeTagPart(s string, allowColon bool) string {
	b := []byte(s)
	for i, c := range b {
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '_' || (allowColon && c == ':')
		if !ok {
			b[i] = '_'
		}
	}
	return string(b)
}

// dropletTags returns the pool tags plus one encoded tag per VM label.
func dropletTags(poolTags []string, vmLabels map[string]string) []string {
	if len(vmLabels) == 0 {
		return poolTags
	}
	tags := make([]string, 0, len(poolTags)+len(vmLabels))
	tags = append(tags, poolTags...)
	for _, k := range sortedKeys(vmLabels) {
		tags = append(tags, labelTag(k, vmLabels[k]))
	}
	return tags
}

// tagLabels decodes the `<key>:<value>` tags of a droplet. Tags without a
// colon are plain pool tags and are skipped.
func tagLabels(tags []string) map[string]string {
	labels := make(map[string]string, len(tags))
	for _, tag := range tags {
		if k, v, ok := strings.Cut(tag, ":"); ok && k != "" {
			labels[k] = v
		}
	}
	return labels
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// List returns the droplets whose label tags contain every pair in labels.
// Filter keys and values are encoded the same way Create encodes VM labels.
func (p *config) List(ctx context.Context, labels map[string]string) ([]*types.Instance, error) {
	if len(labels) == 0 {
		return nil, drivers.ErrListFilterRequired
	}
	return listDroplets(ctx, newClient(ctx, p.pat), labels)
}

func listDroplets(ctx context.Context, client *godo.Client, labels map[string]string) ([]*types.Instance, error) {
	want := tagLabels(dropletTags(nil, labels))
	keys := sortedKeys(labels)
	queryTag := labelTag(keys[0], labels[keys[0]])

	var out []*types.Instance
	opt := &godo.ListOptions{Page: 1, PerPage: 200} //nolint:mnd
	for {
		droplets, resp, err := client.Droplets.ListByTag(ctx, queryTag, opt)
		if err != nil {
			return nil, fmt.Errorf("digitalocean: list droplets: %w", err)
		}
		for i := range droplets {
			d := &droplets[i]
			have := tagLabels(d.Tags)
			if drivers.MatchLabels(have, want) {
				out = append(out, listedDroplet(d, have))
			}
		}
		if resp == nil || resp.Links == nil || resp.Links.IsLastPage() {
			return out, nil
		}
		page, err := resp.Links.CurrentPage()
		if err != nil {
			return nil, fmt.Errorf("digitalocean: list droplets: %w", err)
		}
		opt.Page = page + 1
	}
}

// listedDroplet maps a listed droplet to the fields Destroy needs.
func listedDroplet(d *godo.Droplet, labels map[string]string) *types.Instance {
	started, _ := time.Parse(time.RFC3339, d.Created)
	inst := &types.Instance{
		ID:       strconv.Itoa(d.ID),
		Name:     d.Name,
		Provider: types.DigitalOcean,
		Size:     d.SizeSlug,
		Started:  started.Unix(),
		Labels:   drivers.MarshalListLabels(labels),
	}
	if d.Region != nil {
		inst.Region = d.Region.Slug
	}
	if d.Networks != nil {
		for _, network := range d.Networks.V4 {
			if network.Type == "public" {
				inst.Address = network.IPAddress
			}
		}
	}
	return inst
}
