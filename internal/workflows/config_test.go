package workflows

import (
	"strings"
	"testing"
	"time"
)

func clearTemporalEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{"ENABLED", "ADDRESS", "NAMESPACE", "TASK_QUEUE", "API_KEY", "TLS", "ALLOW_INSECURE_PRIVATE", "PRODUCTION_DEADLINE"} {
		t.Setenv("FINALFM_TEMPORAL_"+name, "")
	}
}

func TestConfigDisabledByDefault(t *testing.T) {
	clearTemporalEnv(t)
	cfg, err := ConfigFromEnv()
	if err != nil || cfg.Enabled || cfg.TaskQueue != DefaultTaskQueue || cfg.ProductionDeadline != 6*time.Hour {
		t.Fatalf("disabled/default task queue: enabled=%v queue=%q err=%v", cfg.Enabled, cfg.TaskQueue, err)
	}
}

func TestConfigFromEnv(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  map[string]string
		tls  bool
		err  string
	}{
		{name: "self hosted loopback", env: map[string]string{"ADDRESS": "127.0.0.1:7233", "NAMESPACE": "rill"}},
		{name: "self hosted IPv6 loopback", env: map[string]string{"ADDRESS": "[::1]:7233", "NAMESPACE": "rill", "TLS": "false"}},
		{name: "remote defaults to TLS", env: map[string]string{"ADDRESS": "temporal.example.test:7233", "NAMESPACE": "rill"}, tls: true},
		{name: "API key defaults to TLS", env: map[string]string{"ADDRESS": "localhost:7233", "NAMESPACE": "rill", "API_KEY": "private-fixture-key"}, tls: true},
		{name: "missing address", env: map[string]string{"NAMESPACE": "rill"}, err: "FINALFM_TEMPORAL_ADDRESS"},
		{name: "missing namespace", env: map[string]string{"ADDRESS": "localhost:7233"}, err: "FINALFM_TEMPORAL_NAMESPACE"},
		{name: "invalid port", env: map[string]string{"ADDRESS": "localhost:70000", "NAMESPACE": "rill"}, err: "FINALFM_TEMPORAL_ADDRESS"},
		{name: "plaintext remote rejected", env: map[string]string{"ADDRESS": "temporal.example.test:7233", "NAMESPACE": "rill", "TLS": "false"}, err: "FINALFM_TEMPORAL_TLS"},
		{name: "plaintext container rejected by default", env: map[string]string{"ADDRESS": "temporal:7233", "NAMESPACE": "rill", "TLS": "false"}, err: "FINALFM_TEMPORAL_TLS"},
		{name: "plaintext container allowed with private opt-in", env: map[string]string{"ADDRESS": "temporal:7233", "NAMESPACE": "rill", "TLS": "false", "ALLOW_INSECURE_PRIVATE": "true"}},
		{name: "plaintext private IP allowed with opt-in", env: map[string]string{"ADDRESS": "172.18.0.2:7233", "NAMESPACE": "rill", "TLS": "false", "ALLOW_INSECURE_PRIVATE": "true"}},
		{name: "plaintext internal DNS allowed with opt-in", env: map[string]string{"ADDRESS": "temporal.internal:7233", "NAMESPACE": "rill", "TLS": "false", "ALLOW_INSECURE_PRIVATE": "true"}},
		{name: "plaintext public domain still rejected with private opt-in", env: map[string]string{"ADDRESS": "temporal.example.test:7233", "NAMESPACE": "rill", "TLS": "false", "ALLOW_INSECURE_PRIVATE": "true"}, err: "FINALFM_TEMPORAL_TLS"},
		{name: "plaintext public IP still rejected with private opt-in", env: map[string]string{"ADDRESS": "198.51.100.10:7233", "NAMESPACE": "rill", "TLS": "false", "ALLOW_INSECURE_PRIVATE": "true"}, err: "FINALFM_TEMPORAL_TLS"},
		{name: "plaintext container with API key still rejected", env: map[string]string{"ADDRESS": "temporal:7233", "NAMESPACE": "rill", "TLS": "false", "ALLOW_INSECURE_PRIVATE": "true", "API_KEY": "private-fixture-key"}, err: "FINALFM_TEMPORAL_TLS"},
		{name: "invalid private opt-in flag", env: map[string]string{"ADDRESS": "temporal:7233", "NAMESPACE": "rill", "ALLOW_INSECURE_PRIVATE": "private-invalid-value"}, err: "FINALFM_TEMPORAL_ALLOW_INSECURE_PRIVATE"},
		{name: "plaintext credentials rejected", env: map[string]string{"ADDRESS": "localhost:7233", "NAMESPACE": "rill", "TLS": "false", "API_KEY": "private-fixture-key"}, err: "FINALFM_TEMPORAL_TLS"},
		{name: "invalid enable flag", env: map[string]string{"ENABLED": "private-invalid-value"}, err: "FINALFM_TEMPORAL_ENABLED"},
		{name: "invalid TLS flag", env: map[string]string{"TLS": "private-invalid-value"}, err: "FINALFM_TEMPORAL_TLS"},
		{name: "one line queue", env: map[string]string{"ADDRESS": "localhost:7233", "NAMESPACE": "rill", "TASK_QUEUE": "private\nqueue"}, err: "FINALFM_TEMPORAL_TASK_QUEUE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clearTemporalEnv(t)
			t.Setenv("FINALFM_TEMPORAL_ENABLED", "true")
			for name, value := range tc.env {
				t.Setenv("FINALFM_TEMPORAL_"+name, value)
			}
			cfg, err := ConfigFromEnv()
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("expected safe error for %s, got %v", tc.err, err)
				}
				if strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), "example.test") {
					t.Fatalf("configuration error disclosed a value: %v", err)
				}
				return
			}
			if err != nil || !cfg.Enabled || cfg.TLS != tc.tls {
				t.Fatalf("expected enabled TLS=%v, got enabled=%v TLS=%v err=%v", tc.tls, cfg.Enabled, cfg.TLS, err)
			}
		})
	}
}

func TestProductionDeadlineIsConfigurableAndRejectsInvalidDurations(t *testing.T) {
	for _, tc := range []struct {
		value   string
		want    time.Duration
		invalid bool
	}{
		{value: "2h30m", want: 150 * time.Minute},
		{value: "0s", invalid: true},
		{value: "-1h", invalid: true},
		{value: "private-invalid", invalid: true},
	} {
		t.Run(tc.value, func(t *testing.T) {
			clearTemporalEnv(t)
			t.Setenv("FINALFM_TEMPORAL_PRODUCTION_DEADLINE", tc.value)
			cfg, err := ConfigFromEnv()
			if tc.invalid {
				if err == nil || !strings.Contains(err.Error(), "FINALFM_TEMPORAL_PRODUCTION_DEADLINE") || strings.Contains(err.Error(), "private") {
					t.Fatalf("invalid duration accepted or exposed: %v", err)
				}
				return
			}
			if err != nil || cfg.ProductionDeadline != tc.want || New(cfg, nil, nil).ProductionDeadline() != tc.want {
				t.Fatalf("duration not applied: %+v, %v", cfg, err)
			}
		})
	}
}
