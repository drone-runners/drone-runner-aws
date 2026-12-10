package drivers

import (
	"fmt"

	"github.com/drone-runners/drone-runner-aws/app/oshelp"
	"github.com/drone-runners/drone-runner-aws/command/config"
	"github.com/drone-runners/drone-runner-aws/types"
)

// ephemeralDrivers lists the drivers that support ephemeral-delegate creates.
var ephemeralDrivers = map[string]bool{
	string(types.Google):       true,
	string(types.Amazon):       true,
	string(types.Azure):        true,
	string(types.DigitalOcean): true,
	string(types.Anka):         true,
	string(types.AnkaBuild):    true,
	string(types.VMFusion):     true,
	string(types.Nomad):        true,
	string(types.Orka):         true,
}

// EphemeralCreateInput is the pool and caller data for one ephemeral VM.
// Store writes stay with setupInstance. This path does not call it.
type EphemeralCreateInput struct {
	Pool                 *Pool
	RunnerName           string
	Env                  string
	AccountID            string
	StageRuntimeID       string
	PipelineExecutionID  string
	Platform             types.Platform
	ImageName            string
	MachineType          string
	Zones                []string
	Timeout              int64
	IsHosted             bool
	DelegatePath         string
	DelegateFallbackPath string
	Token                string
	ManagerEndpoint      string
	TransactionID        string
	DelegateName         string
	Tags                 string
	ParallelWorkers      string
	EgressNoProxy        string
	EgressCACert         string
	ProxyUser            string
	ProxyPassword        string
}

// PrepareEphemeralCreateOpts builds create options for an ephemeral linux, darwin, or windows VM.
// Certificates and instance-store fields are left empty. The Google driver
// fills egress control and the network proxy URL during Create.
func PrepareEphemeralCreateOpts(in *EphemeralCreateInput) (*types.InstanceCreateOpts, error) {
	if in == nil || in.Pool == nil {
		return nil, fmt.Errorf("pool is required")
	}
	if in.DelegatePath == "" {
		return nil, fmt.Errorf("delegate download path is required")
	}
	tenantID := in.Pool.ResolveTenant(in.AccountID)
	driver := in.Pool.DriverForTenant(tenantID)
	if driver == nil || !ephemeralDrivers[driver.DriverName()] {
		return nil, fmt.Errorf("ephemeral create supports the google, amazon, azure, digitalocean, anka, ankabuild, vmfusion, nomad and orka drivers only")
	}
	platform := in.Platform
	if platform.OS == "" {
		platform = in.Pool.Platform
	}
	switch platform.OS {
	case oshelp.OSLinux, oshelp.OSMac, oshelp.OSWindows:
	default:
		return nil, fmt.Errorf("ephemeral create supports linux, darwin and windows only")
	}
	// Egress control exists only on Google pools.
	var egress bool
	if driver.DriverName() == string(types.Google) {
		var err error
		egress, err = googlePoolEgress(in.Pool, tenantID)
		if err != nil {
			return nil, err
		}
	}
	if egress && in.EgressCACert == "" {
		return nil, fmt.Errorf("egress CA certificate is required")
	}

	// The ephemeral create path has no Manager/ManagerConfig (those only exist for the
	// pool-database flow), so it reads DRONE_PLUGIN_BINARY_URI / _FALLBACK_URI the same way
	// ManagerConfig itself does - via envconfig, same env vars and defaults.
	env, err := config.FromEnviron()
	if err != nil {
		return nil, fmt.Errorf("failed to load config: %w", err)
	}

	opts := &types.InstanceCreateOpts{
		EphemeralDelegate:       true,
		Platform:                platform,
		PoolName:                in.Pool.Name,
		RunnerName:              in.RunnerName,
		AccountID:               in.AccountID,
		StageRuntimeID:          in.StageRuntimeID,
		PipelineExecutionID:     in.PipelineExecutionID,
		TenantID:                tenantID,
		DriverName:              driver.DriverName(),
		Timeout:                 in.Timeout,
		IsHosted:                in.IsHosted,
		Zones:                   append([]string(nil), in.Zones...),
		MachineType:             in.MachineType,
		VMImageConfig:           types.VMImageConfig{ImageName: in.ImageName},
		DelegatePath:            in.DelegatePath,
		DelegateFallbackPath:    in.DelegateFallbackPath,
		PluginBinaryURI:         env.Settings.PluginBinaryURI,
		PluginBinaryFallbackURI: env.Settings.PluginBinaryFallbackURI,
		DelegateToken:           in.Token,
		DelegateManagerEndpoint: in.ManagerEndpoint,
		DelegateTransactionID:   in.TransactionID,
		DelegateName:            in.DelegateName,
		DelegateTags:            in.Tags,
		DelegateParallelWorkers: in.ParallelWorkers,
		EgressNoProxy:           in.EgressNoProxy,
		EgressCACert:            in.EgressCACert,
		EgressProxyUser:         in.ProxyUser,
		EgressProxyPassword:     in.ProxyPassword,
	}
	opts.VMLabels = buildIdentityVMLabels(&types.SetupInstanceParams{
		AccountID:           in.AccountID,
		StageRuntimeID:      in.StageRuntimeID,
		PipelineExecutionID: in.PipelineExecutionID,
		Source:              types.InstanceSourceOnDemand,
	}, in.Timeout, in.Env, in.Pool.Name, types.InstanceSourceOnDemand)
	return opts, nil
}

func googlePoolEgress(pool *Pool, tenantID string) (bool, error) {
	spec := specForTenant(pool, tenantID)
	g, ok := spec.(*config.Google)
	if !ok || g == nil {
		return false, fmt.Errorf("ephemeral create requires a google pool spec")
	}
	return g.EgressControl, nil
}
