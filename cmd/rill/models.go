package main

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/AntSan813/rill/internal/credentials"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

// loadModelRuntime restores durable selections before constructing any service
// jobs. Adapter construction, catalog checks and identity registration are local.
func loadModelRuntime(ctx context.Context, db *store.Store, registry *providers.Registry, config providers.Config, client *http.Client, admission *usage.Gate, at time.Time) (*providers.Runtime, error) {
	entries, err := credentials.LoadProviders(ctx, db)
	if err != nil {
		return nil, err
	}
	settings, state, err := db.ModelSettings(ctx)
	if errors.Is(err, store.ErrNotFound) {
		text, speech, buildErr := registry.Build(providers.ConfigWithEntries(config, entries), client)
		if buildErr != nil {
			return nil, buildErr
		}
		settings, state, err = db.InitializeModelSettings(ctx, text.Info(), speech.Info(), at)
	}
	if err != nil {
		return nil, err
	}
	runtime, err := providers.NewRuntimeWithEntries(registry, config, client, db, admission, settings, state, entries)
	if err != nil {
		return nil, err
	}
	return runtime, nil
}
