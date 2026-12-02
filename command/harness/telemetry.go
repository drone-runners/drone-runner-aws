package harness

import "github.com/harness/lite-engine/api"

// Fleet-level metric label names sent to lite-engine. None of them may collide
// with the names lite-engine reserves (subsystem, op, outcome, vm_id, os, arch, version).
const (
	telemetryLabelPool = "pool"
	telemetryLabelZone = "zone"
)

// TelemetrySettings is the runner-level configuration for lite-engine's own
// health telemetry (OTLP push to the collector). The runner owns this: the
// block lite-engine receives in the setup request is always derived from these
// settings and never taken from the caller, so that a request cannot point a
// VM at an arbitrary endpoint.
//
// A nil *TelemetrySettings means telemetry is off, which is the default.
type TelemetrySettings struct {
	// Enabled turns telemetry on. Telemetry is only ever sent for hosted pools.
	Enabled bool
	// Endpoint is the OTLP/HTTP base URL of the collector.
	Endpoint string
	// MetricsVMID labels metrics per VM. It is a fallback for when the backend
	// cannot aggregate fleet-wide, and it is off by default.
	MetricsVMID bool
}

// setupConfig returns the telemetry block for the setup request, or nil when
// lite-engine must not push telemetry for this VM. pool and zone become
// fleet-level metric labels; zone is omitted when it is not known.
func (t *TelemetrySettings) setupConfig(hosted bool, pool, zone string) *api.TelemetryConfig {
	if t == nil || !t.Enabled || t.Endpoint == "" || !hosted {
		return nil
	}
	labels := map[string]string{telemetryLabelPool: pool}
	if zone != "" {
		labels[telemetryLabelZone] = zone
	}
	return &api.TelemetryConfig{
		Enabled:      true,
		Endpoint:     t.Endpoint,
		MetricsVMID:  t.MetricsVMID,
		MetricLabels: labels,
	}
}
