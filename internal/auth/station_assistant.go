package auth

import "context"

type StationAssistantScope struct {
	ID                string
	AccountID         string
	CredentialVersion int
	Actor             string
	Applying          bool
}
type stationAssistantKey struct{}

func WithStationAssistant(ctx context.Context, value StationAssistantScope) context.Context {
	return context.WithValue(ctx, stationAssistantKey{}, value)
}
func StationAssistantFromContext(ctx context.Context) (StationAssistantScope, bool) {
	value, ok := ctx.Value(stationAssistantKey{}).(StationAssistantScope)
	return value, ok
}
