package anka

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/drone/runner-go/logger"

	"github.com/drone-runners/drone-runner-aws/app/drivers"
	"github.com/drone-runners/drone-runner-aws/app/lehelper"
	ierrors "github.com/drone-runners/drone-runner-aws/app/types"
	"github.com/drone-runners/drone-runner-aws/command/harness/storage"
	"github.com/drone-runners/drone-runner-aws/types"

	"github.com/dchest/uniuri"
	"github.com/sirupsen/logrus"
)

var _ drivers.Driver = (*config)(nil)

const BIN = "/usr/local/bin/anka"

type config struct {
	username string
	password string
	rootDir  string
	vmID     string
	userData string
	// labelsDir holds per-VM label files used by List. Empty means defaultLabelsDir().
	labelsDir string
}

// deleteAnkaVM deletes a VM by UUID or name. It is a variable so tests can stub it.
var deleteAnkaVM = func(ctx context.Context, vmID string) ([]byte, error) {
	return commandDeleteVM(ctx, vmID).CombinedOutput()
}

type ankaShow struct {
	UUID    string `json:"uuid"`
	Name    string `json:"name"`
	Created string `json:"created"`
	Memory  string `json:"memory"`
	IP      string `json:"ip"`
}

func New(opts ...Option) (drivers.Driver, error) {
	p := new(config)
	for _, opt := range opts {
		opt(p)
	}
	return p, nil
}

func (p *config) RootDir() string {
	return p.rootDir
}

func (p *config) DriverName() string {
	return string(types.Anka)
}

func (p *config) Ping(_ context.Context) error {
	_, err := exec.LookPath(BIN)
	if err != nil {
		return err
	}
	return nil
}

func (p *config) CanHibernate() bool {
	return false
}

// ReserveCapacity reserves capacity for a VM
func (p *config) ReserveCapacity(ctx context.Context, opts *types.InstanceCreateOpts) (*types.CapacityReservation, error) {
	return nil, &ierrors.ErrCapacityReservationNotSupported{Driver: p.DriverName()}
}

// DestroyCapacity destroys capacity for a VM
func (p *config) DestroyCapacity(ctx context.Context, capacity *types.CapacityReservation) (err error) {
	return &ierrors.ErrCapacityReservationNotSupported{Driver: p.DriverName()}
}

func (p *config) GetFullyQualifiedImage(_ context.Context, config *types.VMImageConfig) (string, error) {
	// If no image name is provided, return the default VM ID
	if config.ImageName == "" {
		return p.vmID, nil
	}

	// For Anka, the image name is the VM ID or VM template name
	return config.ImageName, nil
}

func (p *config) Create(ctx context.Context, opts *types.InstanceCreateOpts) (instance *types.Instance, err error) {
	startTime := time.Now()
	machineName := fmt.Sprintf("%s-%s-%s", opts.RunnerName, opts.PoolName, uniuri.NewLen(8)) //nolint:mnd

	logr := logger.FromContext(ctx).
		WithField("cloud", types.Anka).
		WithField("name", machineName).
		WithField("pool", opts.PoolName)

	uData, err := lehelper.GenerateUserdata(p.userData, opts)
	if err != nil {
		logr.WithError(err).
			Errorln("anka: Failed to generate user data")
		return nil, err
	}

	var result []byte
	vmID, err := p.GetFullyQualifiedImage(ctx, &opts.VMImageConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to get image: %w", err)
	}
	cmdCloneVM := commandCloneVM(ctx, vmID, machineName)
	_, err = cmdCloneVM.CombinedOutput()
	if err != nil {
		logr.WithError(err).Error("Failed to clone VM")
		return nil, err
	}
	// Persist labels as soon as the VM exists so List can find it even if a
	// later step fails and the caller never learns the instance.
	if labelErr := p.saveLabels(machineName, startTime, opts.VMLabels); labelErr != nil {
		logr.WithError(labelErr).Errorln("anka: failed to save VM labels")
	}

	cmdStartVM := commandAnka(ctx, machineName, "start")
	_, err = cmdStartVM.CombinedOutput()
	if err != nil {
		logr.WithError(err).Error("Failed to start VM")
		return nil, err
	}
	var ip string
	for i := 1; i <= 60; i++ { // loop for 60s until we get an IP
		cmdIP := commandIP(ctx, machineName, "show")
		result, err = cmdIP.CombinedOutput()
		if err != nil {
			logrus.Debugf("Not there yet %d/%d, error: %s", i, 60, err) //nolint
			time.Sleep(2 * time.Second)                                 //nolint
			continue
		}
		ip = strings.TrimSpace(string(result))
		logr.Debugf("got IP %s", ip)
		break
	}
	var createdVM struct {
		Status string   `json:"status"`
		Body   ankaShow `json:"body"`
	}
	cmdShow := commandAnka(ctx, machineName, "show")
	result, err = cmdShow.CombinedOutput()
	if err != nil {
		logr.WithError(err).Errorf("Failed to get VM info")
		return nil, err
	}
	err = json.Unmarshal(result, &createdVM)
	if err != nil {
		logr.WithError(err).Errorf("Failed to parse VM info")
		return nil, err
	}
	createdVM.Body.IP = ip

	f, err := os.CreateTemp("/tmp/", machineName+".sh")
	if err != nil {
		logrus.WithError(err).Warnln("Cannot generate temporary file")
		return nil, err
	}

	defer f.Close()
	defer os.RemoveAll("/tmp/" + machineName + ".sh")

	_, err = f.WriteString(uData)
	if err != nil {
		logrus.WithError(err).Warnln("Cannot write userdata to temporary file")
		return nil, err
	}

	cmdCopy := commandCP(ctx, f.Name(), fmt.Sprintf("%s:%s", createdVM.Body.UUID, f.Name()))
	_, err = cmdCopy.CombinedOutput()
	if err != nil {
		logr.WithError(err).Errorf("Failed to copy userdata to VM")
		return nil, err
	}

	logr.Info("Running script in VM")

	cmdRunScript := commandRunScript(ctx, createdVM.Body.UUID, f.Name())
	_, err = cmdRunScript.CombinedOutput()
	if err != nil {
		logr.WithError(err).Errorf("Failed to run script in VM")
		return nil, err
	}

	instance = &types.Instance{
		ID:       createdVM.Body.UUID,
		Name:     machineName,
		Provider: types.Anka, // this is driver, though its the old legacy name of provider
		State:    types.StateProvisioning,
		Pool:     opts.PoolName,
		Platform: opts.Platform,
		Address:  ip,
		CACert:   opts.CACert,
		CAKey:    opts.CAKey,
		TLSCert:  opts.TLSCert,
		TLSKey:   opts.TLSKey,
		Started:  startTime.Unix(),
		Updated:  time.Now().Unix(),
		Port:     lehelper.LiteEnginePort,
	}
	logr.
		WithField("ip", ip).
		WithField("time", fmt.Sprintf("%.2fs", time.Since(startTime).Seconds())).
		Debugln("anka: [creation] complete")

	return instance, nil
}

func (p *config) Destroy(ctx context.Context, instances []*types.Instance) ([]*types.Instance, error) {
	return p.DestroyInstanceAndStorage(ctx, instances, nil)
}

func (p *config) DestroyInstanceAndStorage(ctx context.Context, instances []*types.Instance, _ *storage.CleanupType) ([]*types.Instance, error) {
	var instanceIDs []string
	for _, instance := range instances {
		instanceIDs = append(instanceIDs, instance.ID)
	}
	if len(instanceIDs) == 0 {
		return nil, nil
	}
	logr := logger.FromContext(ctx).
		WithField("id", instanceIDs).
		WithField("driver", types.Anka)

	for _, instance := range instances {
		// stop & delete VM
		_, err := deleteAnkaVM(ctx, instance.ID)
		if err != nil {
			logr.WithError(err).Errorln("Anka: error deleting VM")
			return nil, err
		}
		if rmErr := p.removeLabels(instance.Name); rmErr != nil {
			logr.WithError(rmErr).Warnln("Anka: error removing VM label file")
		}
	}
	return nil, nil
}

func (p *config) Hibernate(ctx context.Context, _, _, _ string) error {
	return errors.New("unimplemented")
}

func (p *config) Start(_ context.Context, _ *types.Instance, _ string) (string, error) {
	return "", errors.New("unimplemented")
}

func (p *config) Logs(ctx context.Context, instance string) (string, error) {
	return "", nil
}

func (p *config) SetTags(ctx context.Context, instance *types.Instance,
	tags map[string]string) error {
	return nil
}

func (p *config) SetLabels(context.Context, *types.Instance, map[string]string) error {
	return nil
}

func commandCloneVM(ctx context.Context, vmID, newVMName string) *exec.Cmd {
	return exec.CommandContext(
		ctx,
		BIN, "clone",
		vmID,
		newVMName,
	)
}

func commandAnka(ctx context.Context, vmID, command string) *exec.Cmd {
	return exec.CommandContext(
		ctx,
		BIN,
		"--machine-readable",
		command,
		vmID,
	)
}

func commandIP(ctx context.Context, vmID, command string) *exec.Cmd {
	return exec.CommandContext(
		ctx,
		BIN,
		command,
		vmID,
		"ip",
	)
}

func commandCP(ctx context.Context, src, dest string) *exec.Cmd {
	return exec.CommandContext(
		ctx,
		BIN,
		"cp",
		src,
		dest,
	)
}

func commandRunScript(ctx context.Context, vmID, command string) *exec.Cmd {
	return exec.CommandContext(
		ctx,
		BIN,
		"run",
		vmID,
		"bash",
		command,
	)
}

func commandDeleteVM(ctx context.Context, vmID string) *exec.Cmd {
	return exec.CommandContext(
		ctx,
		BIN,
		"delete",
		"--yes",
		vmID,
	)
}
