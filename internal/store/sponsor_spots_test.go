package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/advertising"
	"github.com/AntSan813/rill/internal/auth"
)

func sponsorDatabase(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "sponsors.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func sponsorInput(at time.Time) advertising.SponsorSpot {
	return advertising.SponsorSpot{Sponsor: "  Fictional sponsor  ", Script: "  A fictional local sponsor message.  ", Voice: "fixture", StartsAt: at.Add(-24 * time.Hour)}
}

func sponsorRecorded(t *testing.T, s *Store, at time.Time) advertising.SponsorSpot {
	t.Helper()
	spot, err := s.CreateSponsorSpot(context.Background(), sponsorInput(at), at)
	if err != nil {
		t.Fatal(err)
	}
	spot, err = s.SaveSponsorRecording(context.Background(), spot.ID, spot.Revision, advertising.SponsorRecording{AudioKey: "fictional-cached-key", DurationSeconds: 12, Fingerprint: spot.Fingerprint(), RecordedAt: at}, at)
	if err != nil {
		t.Fatal(err)
	}
	spot.Enabled = true
	spot, err = s.SaveSponsorSpot(context.Background(), spot, spot.Revision, at)
	if err != nil {
		t.Fatal(err)
	}
	return spot
}

func TestSponsorSpotRevisionWindowAndCurrentRecording(t *testing.T) {
	s := sponsorDatabase(t)
	ctx := context.Background()
	at := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	spot, err := s.CreateSponsorSpot(ctx, sponsorInput(at), at)
	if err != nil || spot.Revision != 1 || spot.Sponsor != "Fictional sponsor" || spot.Script != "A fictional local sponsor message." || spot.DailyCap != 3 || spot.Recording != nil {
		t.Fatal("invalid create", spot, err)
	}
	spot.Enabled = true
	if _, err := s.SaveSponsorSpot(ctx, spot, 1, at); !errors.Is(err, advertising.ErrInvalidSponsorSpot) {
		t.Fatal("enabled unrecorded spot", err)
	}
	spot.Enabled = false
	recording := advertising.SponsorRecording{AudioKey: "first-key", DurationSeconds: 30, Fingerprint: spot.Fingerprint(), RecordedAt: at}
	spot, err = s.SaveSponsorRecording(ctx, spot.ID, 1, recording, at)
	if err != nil || spot.Revision != 2 || !spot.CurrentRecording() {
		t.Fatal("recording not pinned", spot, err)
	}
	if _, err := s.SaveSponsorSpot(ctx, spot, 1, at); !errors.Is(err, ErrConflict) {
		t.Fatal("stale save changed spot", err)
	}
	spot.Enabled = true
	end := at.Add(time.Hour)
	spot.StartsAt, spot.EndsAt = at, &end
	spot, err = s.SaveSponsorSpot(ctx, spot, 2, at)
	if err != nil || spot.Revision != 3 || spot.Active(at.Add(-time.Nanosecond)) || !spot.Active(at) || !spot.Active(end.Add(-time.Nanosecond)) || spot.Active(end) {
		t.Fatal("active window changed", spot, err)
	}
	active, err := s.ActiveSponsorSpots(ctx, at)
	if err != nil || len(active) != 1 || active[0].ID != spot.ID {
		t.Fatal("active selection", active, err)
	}
	spot.Script = "A changed script needs a new read."
	if _, err := s.SaveSponsorSpot(ctx, spot, 3, at); !errors.Is(err, advertising.ErrInvalidSponsorSpot) {
		t.Fatal("enabled stale recording", err)
	}
	spot.Enabled = false
	spot, err = s.SaveSponsorSpot(ctx, spot, 3, at)
	if err != nil || spot.CurrentRecording() || spot.Recording == nil || spot.Recording.AudioKey != "first-key" {
		t.Fatal("save discarded old read or retained currency", spot, err)
	}
	if allowed, err := s.SponsorAudioAllowed(ctx, spot.ID, "first-key", true, at); err != nil || !allowed {
		t.Fatal("admin lost historical preview", allowed, err)
	}
	if allowed, err := s.SponsorAudioAllowed(ctx, spot.ID, "first-key", false, at); err != nil || allowed {
		t.Fatal("listener read stale audio", allowed, err)
	}
}

func TestSponsorPlayMonotonicCapIdentityAndTestTrafficReport(t *testing.T) {
	s := sponsorDatabase(t)
	ctx := context.Background()
	at := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	spot := sponsorRecorded(t, s, at.Add(-8*24*time.Hour))
	play := SponsorPlay{PlayID: "first-play", SpotID: spot.ID, AudioKey: spot.Recording.AudioKey}
	if err := s.RecordSponsorPlay(ctx, "listener-one", play, false, "", at.Add(-8*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	play.HeardMS, play.Completed = 999999, true
	if err := s.RecordSponsorPlay(ctx, "listener-one", play, false, "", at); err != nil {
		t.Fatal(err)
	}
	play.HeardMS, play.Completed = 1, false
	if err := s.RecordSponsorPlay(ctx, "listener-one", play, false, "", at.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	var heard int64
	var completed bool
	if err := s.db.QueryRow(`SELECT heard_ms,completed FROM sponsor_spot_plays WHERE play_id='first-play'`).Scan(&heard, &completed); err != nil || heard != 14000 || !completed {
		t.Fatal("nonmonotonic/capped receipt", heard, completed, err)
	}
	for _, mutate := range []func(*SponsorPlay){func(p *SponsorPlay) { p.AudioKey = "another-key" }, func(p *SponsorPlay) { p.SpotID = "another-spot" }} {
		changed := play
		mutate(&changed)
		if err := s.RecordSponsorPlay(ctx, "listener-one", changed, false, "", at); !errors.Is(err, ErrPlayChanged) {
			t.Fatal("changed occurrence identity accepted", err)
		}
	}
	if err := s.RecordSponsorPlay(ctx, "listener-one", play, true, "", at); !errors.Is(err, ErrPlayChanged) {
		t.Fatal("changed guest provenance", err)
	}
	play.PlayID, play.Completed = "guest-play", true
	if err := s.RecordSponsorPlay(ctx, GuestListenerID("fixture-device"), play, true, "", at); err != nil {
		t.Fatal(err)
	}
	account := auth.Account{Principal: auth.Principal{AccountID: "test-account", ListenerID: "test-listener", Handle: "test-handle", Role: "listener"}, Active: true, CreatedAt: at}
	if err := s.CreateAccount(ctx, account); err != nil {
		t.Fatal(err)
	}
	if err := s.SetAccountTestTraffic(ctx, account.AccountID, true); err != nil {
		t.Fatal(err)
	}
	play.PlayID = "test-play"
	if err := s.RecordSponsorPlay(ctx, account.ListenerID, play, false, account.AccountID, at); err != nil {
		t.Fatal(err)
	}
	var testTraffic, guest bool
	if err := s.db.QueryRow(`SELECT test_traffic,guest FROM sponsor_spot_plays WHERE play_id='test-play'`).Scan(&testTraffic, &guest); err != nil || !testTraffic || guest {
		t.Fatal("incorrect account provenance", testTraffic, guest, err)
	}
	report, err := s.SponsorSpots(ctx, at)
	if err != nil || len(report) != 1 || report[0].Report != (SponsorSpotReport{Plays: 2, Completed: 2, Listeners: 2, Plays7D: 1, Completed7D: 1}) {
		t.Fatal("test traffic included or report windows moved", report, err)
	}
	play.PlayID, play.HeardMS = "bad-play", -1
	if err := s.RecordSponsorPlay(ctx, "listener", play, false, "", at); !errors.Is(err, ErrInvalidPlay) {
		t.Fatal("negative heard time accepted", err)
	}
}
