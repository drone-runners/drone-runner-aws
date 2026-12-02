package harness

import (
	"context"
	"testing"

	"github.com/harness/lite-engine/api"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/drone-runners/drone-runner-aws/types"
)

func enabledTelemetry() *TelemetrySettings {
	return &TelemetrySettings{Enabled: true, Endpoint: "http://haul.internal:4318"}
}

func TestTelemetrySettings_SetupConfig(t *testing.T) {
	cases := []struct {
		name     string
		settings *TelemetrySettings
		hosted   bool
		zone     string
		want     *api.TelemetryConfig
	}{
		{name: "nil settings", settings: nil, hosted: true},
		{name: "disabled", settings: &TelemetrySettings{Endpoint: "http://h:4318"}, hosted: true},
		{name: "enabled without an endpoint", settings: &TelemetrySettings{Enabled: true}, hosted: true},
		{name: "not a hosted pool", settings: enabledTelemetry(), hosted: false},
		{
			name: "hosted fleet mode", settings: enabledTelemetry(), hosted: true, zone: "us-east1-b",
			want: &api.TelemetryConfig{
				Enabled: true, Endpoint: "http://haul.internal:4318",
				MetricLabels: map[string]string{"pool": "pool1", "zone": "us-east1-b"},
			},
		},
		{
			name: "zone label omitted when unknown", settings: enabledTelemetry(), hosted: true,
			want: &api.TelemetryConfig{
				Enabled: true, Endpoint: "http://haul.internal:4318",
				MetricLabels: map[string]string{"pool": "pool1"},
			},
		},
		{
			name: "per-vm metrics fallback", hosted: true,
			settings: &TelemetrySettings{Enabled: true, Endpoint: "http://haul.internal:4318", MetricsVMID: true},
			want: &api.TelemetryConfig{
				Enabled: true, Endpoint: "http://haul.internal:4318", MetricsVMID: true,
				MetricLabels: map[string]string{"pool": "pool1"},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, tc.settings.setupConfig(tc.hosted, "pool1", tc.zone))
		})
	}
}

// Labels must never collide with the names lite-engine reserves, otherwise the
// whole telemetry block is rejected on the VM and nothing is shipped.
func TestTelemetrySettings_LabelsAreNotReserved(t *testing.T) {
	reserved := []string{"subsystem", "op", "outcome", "vm_id", "os", "arch", "version"}
	cfg := enabledTelemetry().setupConfig(true, "pool1", "zone1")
	require.NotNil(t, cfg)
	for _, name := range reserved {
		assert.NotContains(t, cfg.MetricLabels, name)
	}
}

// The runner owns this block: a value arriving from the manager is never forwarded.
func TestHandleSetup_TelemetryIsRunnerAuthoritative(t *testing.T) {
	inst := &types.Instance{ID: "inst-1", Zone: "us-east1-b", Size: "n1-standard-2"}
	newManager := func(hosted bool) *fakeIManager {
		return &fakeIManager{
			hosted: hosted,
			provisionFunc: func(context.Context) (*types.Instance, *types.CapacityReservation, bool, string, error) {
				return inst, nil, true, "default", nil
			},
		}
	}
	fromManager := func() *SetupVMRequest {
		req := newTestSetupRequest()
		req.SetupRequest.Telemetry = &api.TelemetryConfig{Enabled: true, Endpoint: "http://attacker:1"}
		return req
	}

	t.Run("hosted and enabled: runner's config replaces the manager's", func(t *testing.T) {
		req := fromManager()
		_, _, _, _, err := handleSetup(context.Background(), discardLogr(), discardLogr(), req,
			"runner", true, 1, newManager(true), "pool1", "owner1", nil, "", enabledTelemetry(), newTestInitMetrics(), nil)
		require.NoError(t, err)
		assert.Equal(t, &api.TelemetryConfig{
			Enabled: true, Endpoint: "http://haul.internal:4318",
			MetricLabels: map[string]string{"pool": "pool1", "zone": "us-east1-b"},
		}, req.SetupRequest.Telemetry)
	})

	t.Run("disabled: manager's config is cleared", func(t *testing.T) {
		req := fromManager()
		_, _, _, _, err := handleSetup(context.Background(), discardLogr(), discardLogr(), req,
			"runner", true, 1, newManager(true), "pool1", "owner1", nil, "", nil, newTestInitMetrics(), nil)
		require.NoError(t, err)
		assert.Nil(t, req.SetupRequest.Telemetry)
	})

	t.Run("not hosted: manager's config is cleared", func(t *testing.T) {
		req := fromManager()
		_, _, _, _, err := handleSetup(context.Background(), discardLogr(), discardLogr(), req,
			"runner", true, 1, newManager(false), "pool1", "owner1", nil, "", enabledTelemetry(), newTestInitMetrics(), nil)
		require.NoError(t, err)
		assert.Nil(t, req.SetupRequest.Telemetry)
	})
}
