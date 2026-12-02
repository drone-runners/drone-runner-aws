package config

import "testing"

// TestLiteEngineTelemetryConfig verifies lite-engine telemetry is off by default
// and that the DRONE_LITE_ENGINE_TELEMETRY_* variables switch it on.
func TestLiteEngineTelemetryConfig(t *testing.T) {
	t.Run("defaults", func(t *testing.T) {
		cfg, err := FromEnviron()
		if err != nil {
			t.Fatalf("FromEnviron: %v", err)
		}
		if cfg.LiteEngine.TelemetryEnabled || cfg.LiteEngine.TelemetryMetricsVMID || cfg.LiteEngine.TelemetryEndpoint != "" {
			t.Errorf("telemetry must default to off, got %+v", cfg.LiteEngine)
		}
	})
	t.Run("env overrides", func(t *testing.T) {
		t.Setenv("DRONE_LITE_ENGINE_TELEMETRY_ENABLED", "true")
		t.Setenv("DRONE_LITE_ENGINE_TELEMETRY_ENDPOINT", "http://haul.internal:4318")
		t.Setenv("DRONE_LITE_ENGINE_TELEMETRY_METRICS_VM_ID", "true")
		cfg, err := FromEnviron()
		if err != nil {
			t.Fatalf("FromEnviron: %v", err)
		}
		if !cfg.LiteEngine.TelemetryEnabled || !cfg.LiteEngine.TelemetryMetricsVMID {
			t.Errorf("flags not set: %+v", cfg.LiteEngine)
		}
		if got := cfg.LiteEngine.TelemetryEndpoint; got != "http://haul.internal:4318" {
			t.Errorf("endpoint = %q", got)
		}
	})
}
