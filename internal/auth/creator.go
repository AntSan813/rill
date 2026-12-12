package auth

import "context"

// CreatorCredential is an internal, authenticated station scope. The hash is
// retained only for transactional rechecks; plaintext credentials never enter
// a principal, publication, request diagnostic or persisted receipt.
type CreatorCredential struct {
	TokenID   string
	StationID string
	AccountID string
	Hash      string
}

type creatorCredentialKey struct{}

func WithCreatorCredential(ctx context.Context, value CreatorCredential) context.Context {
	return context.WithValue(ctx, creatorCredentialKey{}, value)
}

func CreatorCredentialFromContext(ctx context.Context) (CreatorCredential, bool) {
	value, ok := ctx.Value(creatorCredentialKey{}).(CreatorCredential)
	return value, ok
}

// CreatorGenerationScope pins the receipt and requesting account credential
// epoch across the bounded job and every provider dispatch. No secret is stored.
type CreatorGenerationScope struct {
	ID                string
	AccountID         string
	CredentialVersion int
	Actor             string
}

type creatorGenerationKey struct{}

func WithCreatorGeneration(ctx context.Context, value CreatorGenerationScope) context.Context {
	return context.WithValue(ctx, creatorGenerationKey{}, value)
}

func CreatorGenerationFromContext(ctx context.Context) (CreatorGenerationScope, bool) {
	value, ok := ctx.Value(creatorGenerationKey{}).(CreatorGenerationScope)
	return value, ok
}
