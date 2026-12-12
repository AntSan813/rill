package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

func TestBackgroundLeaseTwoHandlesReleaseExpiryAndFencing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shared.sqlite")
	blue, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer blue.Close()
	green, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer green.Close()
	ctx, now := context.Background(), time.Now()
	acquire := func(db *Store, owner string, at time.Time, want bool) {
		t.Helper()
		ok, err := db.AcquireBackgroundLease(ctx, "background", owner, at, 45*time.Second)
		if err != nil || ok != want {
			t.Fatalf("acquire %s=%v, %v; want %v", owner, ok, err, want)
		}
	}
	acquire(blue, "blue", now, true)
	acquire(green, "green", now, false)
	if err := blue.ReleaseBackgroundLease(ctx, "background", "blue"); err != nil {
		t.Fatal(err)
	}
	acquire(green, "green", now.Add(time.Second), true)
	acquire(blue, "blue", now.Add(45*time.Second), false)
	acquire(blue, "blue", now.Add(46*time.Second), true)
	if ok, err := green.RenewBackgroundLease(ctx, "background", "green", now.Add(46*time.Second), time.Minute); err != nil || ok {
		t.Fatalf("stale heartbeat revived term: %v %v", ok, err)
	}
	if err := green.ReleaseBackgroundLease(ctx, "background", "green"); err != nil {
		t.Fatal(err)
	}
	acquire(green, "green", now.Add(47*time.Second), false)
}

func TestRecoveryPreservesLiveJobsAcrossHandles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shared.sqlite")
	blue, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer blue.Close()
	green, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer green.Close()
	ctx, now := context.Background(), time.Now()
	channel, err := blue.EnsureChannel(ctx, domain.DefaultChannel())
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"live", "dead"} {
		_, err = blue.db.Exec(`INSERT INTO creator_draft_generations(id,station_id,owner_id,account_id,credential_version,request_id,payload_hash,data,channel_data,document_data)
VALUES(?,?,'owner','account',1,?,'hash','{"status":"running"}','{}','{}')`, id, channel.ID, id)
		if err != nil {
			t.Fatal(err)
		}
		_, err = blue.db.Exec(`INSERT INTO station_setup_suggestions(id,station_id,request_id,payload_hash,data,input_data) VALUES(?, ?,?,'hash','{"status":"running"}','{}')`, id, channel.ID, id)
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err = blue.db.Exec(`INSERT INTO production_capacity(id,owner_id,kind,payer_id,station_id,resource_id,expires_at_ns) VALUES('live-job','blue','job','owner',?,'live',?)`, channel.ID, now.Add(45*time.Second).UnixNano())
	if err != nil {
		t.Fatal(err)
	}
	check := func(at time.Time, liveStatus string) {
		t.Helper()
		if err := green.RecoverCreatorGenerations(ctx, at); err != nil {
			t.Fatal(err)
		}
		if err := green.RecoverStationSuggestions(ctx, at); err != nil {
			t.Fatal(err)
		}
		for _, table := range []string{"creator_draft_generations", "station_setup_suggestions"} {
			for id, want := range map[string]string{"live": liveStatus, "dead": "failed"} {
				var got string
				if err := blue.db.QueryRow("SELECT json_extract(data,'$.status') FROM "+table+" WHERE id=?", id).Scan(&got); err != nil || got != want {
					t.Fatalf("%s %s=%s, %v; want %s", table, id, got, err, want)
				}
			}
		}
	}
	check(now, "running")
	check(now.Add(46*time.Second), "failed")
}
