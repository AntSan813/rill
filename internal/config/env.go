// Package config loads local settings without exposing credentials in errors.
package config

import (
	"errors"
	"fmt"
	"os"

	"github.com/joho/godotenv"
)

// LoadEnvFile preserves values already present in the process environment.
// The default .env is optional; an explicitly supplied path must exist.
func LoadEnvFile(path string, optional bool) error {
	if path == "" {
		return nil
	}
	values, err := godotenv.Read(path)
	if optional && errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("could not load environment file %q; check the path and KEY=value syntax", path)
	}
	for key, value := range values {
		if _, exists := os.LookupEnv(key); !exists {
			if err := os.Setenv(key, value); err != nil {
				return fmt.Errorf("could not apply a setting from environment file %q", path)
			}
		}
	}
	return nil
}
