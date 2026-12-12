package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/plans"
	"github.com/AntSan813/rill/internal/usage"
)

// ActiveListenerPrincipal resolves the server-owned listener/account mapping,
// including explicitly migrated legacy listener IDs.
func (s *Store) ActiveListenerPrincipal(ctx context.Context, listenerID string) (auth.Principal, error) {
	var principal auth.Principal
	err := s.db.QueryRowContext(ctx, "SELECT id,listener_id,role,handle FROM accounts WHERE listener_id=? AND active=1", listenerID).Scan(&principal.AccountID, &principal.ListenerID, &principal.Role, &principal.Handle)
	if errors.Is(err, sql.ErrNoRows) {
		return principal, auth.ErrUnauthorized
	}
	return principal, err
}

// ListenerAccountAccess resolves a persisted owner's plan without accepting a
// caller-supplied payer or role. Suspended/unmapped owners cannot start work.
func (s *Store) ListenerAccountAccess(ctx context.Context, listenerID string, now time.Time) (plans.Access, error) {
	var accountID string
	err := s.db.QueryRowContext(ctx, "SELECT id FROM accounts WHERE listener_id=? AND active=1", listenerID).Scan(&accountID)
	if errors.Is(err, sql.ErrNoRows) {
		return plans.Access{}, usage.Denied("payer_unavailable")
	}
	if err != nil {
		return plans.Access{}, err
	}
	return accountAccess(ctx, s.db, accountID, now)
}
