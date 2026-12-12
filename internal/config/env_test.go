package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AntSan813/rill/internal/config"
)

func TestLocalEnvIsFallbackAndLoadsQuotedValues(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(path, []byte("FINALFM_FIXTURE_EXPORTED=file\nFINALFM_FIXTURE_LOADED='quoted-local-key' # comment\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FINALFM_FIXTURE_EXPORTED", "process")
	// An unset variable lets the file supply a default; restore it after the test.
	old, exists := os.LookupEnv("FINALFM_FIXTURE_LOADED")
	os.Unsetenv("FINALFM_FIXTURE_LOADED")
	t.Cleanup(func() {
		if exists {
			os.Setenv("FINALFM_FIXTURE_LOADED", old)
		} else {
			os.Unsetenv("FINALFM_FIXTURE_LOADED")
		}
	})
	if err := config.LoadEnvFile(path, false); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("FINALFM_FIXTURE_EXPORTED") != "process" || os.Getenv("FINALFM_FIXTURE_LOADED") != "quoted-local-key" {
		t.Fatal("environment precedence or dotenv parsing failed")
	}
}

func TestMissingAndMalformedEnvNeverLeaksValues(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "absent")
	if err := config.LoadEnvFile(missing, true); err != nil {
		t.Fatal("default file must be optional")
	}
	if err := config.LoadEnvFile(missing, false); err == nil {
		t.Fatal("explicit missing file was accepted")
	}
	if err := config.LoadEnvFile("", false); err != nil {
		t.Fatal("disabled loading failed")
	}
	path := filepath.Join(t.TempDir(), "bad.env")
	os.WriteFile(path, []byte("GEMINI_API_KEY='sensitive-fixture-unterminated\n"), 0600)
	err := config.LoadEnvFile(path, false)
	if err == nil || strings.Contains(err.Error(), "sensitive-fixture") {
		t.Fatal("malformed file was accepted or exposed credential text")
	}
}
