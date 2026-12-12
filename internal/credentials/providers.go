package credentials

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
)

var ErrProviderEntries = errors.New("saved provider configuration is invalid")

func LoadProviders(ctx context.Context, db *store.Store) (map[string]providers.ProviderEntry, error) {
	entries, err := db.ProviderEntries(ctx)
	if err != nil {
		return nil, err
	}
	result := make(map[string]providers.ProviderEntry, len(entries))
	for _, entry := range entries {
		if entry.Removed {
			result[entry.ID] = providers.ProviderEntry{Removed: true, Revision: entry.Revision}
			continue
		}
		var definition providers.ProviderDefinition
		if json.Unmarshal(entry.Definition, &definition) != nil || definition.ID != entry.ID {
			return nil, ErrProviderEntries
		}
		definition.Revision = entry.Revision
		result[entry.ID] = providers.ProviderEntry{Definition: &definition, Revision: entry.Revision}
	}
	return result, nil
}
