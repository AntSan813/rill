package providers

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestProviderKeysUseEnvironmentAndEntryIDs(t *testing.T) {
	for name, value := range map[string]string{
		"GEMINI_API_KEY": "fixture-gemini", "GOOGLE_API_KEY": "fixture-legacy-google",
		"OPENAI_API_KEY": "fixture-openai", "ANTHROPIC_API_KEY": "fixture-anthropic",
		"FINALFM_COMPATIBLE_API_KEY": "fixture-compatible", "FINALFM_PROVIDER_KEY_MY_VENDOR_2": "fixture-custom",
	} {
		t.Setenv(name, value)
	}
	config := ConfigFromEnv()
	for id, expected := range map[string]string{"gemini": "fixture-legacy-google", "openai": "fixture-openai", "anthropic": "fixture-anthropic", "openai-compatible": "fixture-compatible", "my-vendor-2": "fixture-custom"} {
		if got := providerKey(config, id); got != expected {
			t.Fatal("provider did not use its environment key", id)
		}
	}
	if ProviderKeyEnv("my-vendor-2") != "FINALFM_PROVIDER_KEY_MY_VENDOR_2" || ProviderKeyEnv("myvendor-2") == ProviderKeyEnv("my-vendor-2") {
		t.Fatal("provider entry names collide")
	}
	t.Setenv("GEMINI_API_KEY", "")
	if providerKey(ConfigFromEnv(), "gemini") != "fixture-legacy-google" {
		t.Fatal("legacy Google key fallback was lost")
	}
	t.Setenv("GOOGLE_API_KEY", "")
	t.Setenv("GEMINI_API_KEY", "fixture-gemini")
	if providerKey(ConfigFromEnv(), "gemini") != "fixture-gemini" {
		t.Fatal("Gemini key fallback was lost")
	}
	t.Setenv("FINALFM_PROVIDER_KEY_MY_VENDOR_2", "")
	if providerKey(ConfigFromEnv(), "my-vendor-2") != "" {
		t.Fatal("missing custom key inherited a built-in key")
	}
}

func TestProviderEntriesKeepEnvironmentKeysAndReportDeploymentStatus(t *testing.T) {
	config := Config{TextProvider: "preview", SpeechProvider: "none", GeminiKey: "fixture-env-gemini", OpenAIKey: "fixture-env-openai", AnthropicKey: "fixture-env-anthropic", CompatibleKey: "fixture-env-compatible", CompatibleBaseURL: "https://old.example/v1"}
	runtime, _ := runtimeFixture(t, config, nil, nil, nil)
	value := entryFixture("openai-compatible", "Compatible", "openai-compatible", "https://new.example/v1")
	entries := map[string]ProviderEntry{"openai-compatible": {Definition: &value}}
	if err := runtime.SetEntries(entries); err != nil {
		t.Fatal(err)
	}
	for _, status := range runtime.ProviderStatuses() {
		if status.KeySource != "deployment" || status.KeyEnv != ProviderKeyEnv(status.Provider) || !status.Ready || status.Namespace == "" {
			t.Fatal("incorrect deployment status", status)
		}
	}
	if providerKey(runtime.config, "openai-compatible") != config.CompatibleKey || providerEndpoint(runtime.config, "openai-compatible") != value.BaseURL {
		t.Fatal("metadata edit changed an environment key or lost the endpoint")
	}
	data, err := json.Marshal([]any{entries, runtime.ProviderStatuses(), runtime.ProviderDefinitions(), runtime.TextCatalog(), runtime.SpeechCatalog()})
	if err != nil || strings.Contains(string(data), "fixture-env-") {
		t.Fatal("environment credentials exposed in JSON", err)
	}
	plain, _ := runtimeFixture(t, Config{TextProvider: "preview", SpeechProvider: "none"}, nil, nil, nil)
	for _, status := range plain.ProviderStatuses() {
		if status.KeySource != "none" || status.Ready || status.KeyEnv == "" {
			t.Fatal("unconfigured provider was ready", status)
		}
	}
}

func TestInvalidProviderEntriesCannotReplaceRuntime(t *testing.T) {
	runtime, _ := runtimeFixture(t, Config{TextProvider: "preview", SpeechProvider: "none"}, nil, nil, nil)
	before := runtime.Current()
	invalid := entryFixture("custom", "Custom", "openai-compatible", "https://user:secret@example.com/v1")
	for _, entries := range []map[string]ProviderEntry{{"unknown": {}}, {"custom": {Definition: &invalid}}} {
		if _, err := runtime.PrepareEntries(entries); !errors.Is(err, ErrInvalidCredential) {
			t.Fatal("invalid provider preparation accepted", err)
		}
		if err := runtime.SetEntries(entries); !errors.Is(err, ErrInvalidCredential) || runtime.Current().Text != before.Text {
			t.Fatal("invalid provider changed runtime", err)
		}
	}
}

func TestProviderStatusNeverExposesCredentialInEndpoint(t *testing.T) {
	for _, field := range []string{"CompatibleKey", "OpenAIKey"} {
		t.Run(field, func(t *testing.T) {
			config := Config{TextProvider: "preview", SpeechProvider: "none", CompatibleBaseURL: "https://example.com/fixture-private-key/v1"}
			if field == "CompatibleKey" {
				config.CompatibleKey = "fixture-private-key"
			} else {
				config.OpenAIKey = "fixture-private-key"
			}
			runtime, _ := runtimeFixture(t, config, nil, nil, nil)
			data, err := json.Marshal(runtime.ProviderStatuses())
			if err != nil || strings.Contains(string(data), "fixture-private-key") {
				t.Fatal("provider status echoed key embedded in endpoint", string(data), err)
			}
		})
	}
}
