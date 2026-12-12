package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestWorkClaimsFenceExpiredOwnersAndRetainJoinedOutcomeAcrossRetry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "claims.sqlite")
	a, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	ctx := context.Background()
	at := time.Now().UTC()
	claim, acquired, err := a.AcquireWorkClaim(ctx, "key", "blue", "first", at, at, time.Second)
	if err != nil || !acquired {
		t.Fatal("first owner did not acquire", acquired, err)
	}
	joined, acquired, err := b.AcquireWorkClaim(ctx, "key", "green", "second", at, at.Add(time.Millisecond), time.Second)
	if err != nil || acquired || joined.Token != claim.Token {
		t.Fatal("other process did not join exact generation", joined, acquired, err)
	}
	if renewed, err := a.RenewWorkClaim(ctx, claim, at.Add(500*time.Millisecond), time.Second); err != nil || !renewed {
		t.Fatal("live owner could not renew", renewed, err)
	}
	joined, acquired, err = b.AcquireWorkClaim(ctx, "key", "green", "second", at, at.Add(1200*time.Millisecond), time.Second)
	if err != nil || acquired || joined.Token != claim.Token {
		t.Fatal("renewed owner lost its extended lifetime", joined, acquired, err)
	}
	takeover, acquired, err := b.AcquireWorkClaim(ctx, "key", "green", "second", at, at.Add(2*time.Second), time.Second)
	if err != nil || !acquired || takeover.Owner != "green" {
		t.Fatal("expired claim did not transfer", takeover, acquired, err)
	}
	if renewed, err := a.RenewWorkClaim(ctx, claim, at.Add(2*time.Second), time.Second); err != nil || renewed {
		t.Fatal("old owner resurrected after expiry", renewed, err)
	}
	if finished, err := a.FinishWorkClaim(ctx, claim, []byte("late"), at.Add(2*time.Second)); err != nil || finished {
		t.Fatal("expired owner published an outcome", finished, err)
	}
	if finished, err := b.FinishWorkClaim(ctx, takeover, []byte("original failure"), at.Add(2500*time.Millisecond)); err != nil || !finished {
		t.Fatal("new owner could not finish", finished, err)
	}
	retryAt := at.Add(2600 * time.Millisecond)
	_, acquired, err = a.AcquireWorkClaim(ctx, "key", "blue", "retry", retryAt, retryAt, time.Second)
	if err != nil || !acquired {
		t.Fatal("explicit later request could not retry", acquired, err)
	}
	prior, err := a.WorkClaim(ctx, "key", joined.Token)
	if err != nil || prior.State != "expired" {
		t.Fatal("expired generation was overwritten", prior, err)
	}
	prior, err = a.WorkClaim(ctx, "key", takeover.Token)
	if err != nil || prior.State != "completed" || string(prior.Outcome) != "original failure" {
		t.Fatal("joined generation outcome was overwritten by retry", prior, err)
	}
}

func TestWorkClaimCompletedBetweenCacheCheckAndAcquireIsJoined(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "claims.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	at := time.Now().UTC()
	claim, _, err := db.AcquireWorkClaim(ctx, "key", "owner", "first", at, at, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := db.FinishWorkClaim(ctx, claim, []byte("saved"), at.Add(time.Second)); err != nil || !ok {
		t.Fatal(ok, err)
	}
	joined, acquired, err := db.AcquireWorkClaim(ctx, "key", "other", "second", at.Add(500*time.Millisecond), at.Add(2*time.Second), time.Minute)
	if err != nil || acquired || joined.Token != claim.Token || string(joined.Outcome) != "saved" {
		t.Fatal("completion raced initial cache lookup and was bought again", joined, acquired, err)
	}
}
