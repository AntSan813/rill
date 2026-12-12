package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/audio"
	"github.com/AntSan813/rill/internal/audio/audiotest"
	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
)

// These expectations follow the release's writer switch while the transport
// matrix below always exercises both persisted recording formats.
func expectedRecordingContentType(sampleRate int) string {
	_, contentType := audiotest.StoredFormat(audio.WriteOpusRecordings, sampleRate)
	return contentType
}

func expectedRecordingContainer(raw []byte, sampleRate int) bool {
	suffix, _ := audiotest.StoredFormat(audio.WriteOpusRecordings, sampleRate)
	return audiotest.IsContainer(raw, suffix)
}

type recordingRoute struct {
	name  string
	url   string
	asset audio.Asset
}

// Install a complete cached recording, as a recovered archive would. This
// deliberately bypasses the current writer so Release A and B test both formats.
func installRecordingFormat(t *testing.T, dir string, asset audio.Asset, format string, duration float64, raw []byte) {
	t.Helper()
	asset.Format = format
	asset.DurationSeconds, asset.SampleRate, asset.Channels = duration, 24000, 1
	suffix := ".wav"
	if format == "opus" {
		suffix = ".mp4"
	}
	if err := os.WriteFile(filepath.Join(dir, asset.Key+suffix), raw, 0600); err != nil {
		t.Fatal(err)
	}
	metadata, err := json.Marshal(asset)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, asset.Key+".json"), metadata, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestRecordingRoutesServeBothPersistedFormats(t *testing.T) {
	opus, err := os.ReadFile("../../frontend/tests/fixtures/opus-tone.mp4")
	if err != nil {
		t.Fatal(err)
	}
	if len(opus) < 32 || string(opus[4:8]) != "ftyp" || !bytes.Contains(opus, []byte("dOps")) {
		t.Fatal("Opus fixture must be a real Opus-in-MP4 recording")
	}
	wav := audio.WAV(providers.Audio{PCM: make([]byte, 48000), SampleRate: 24000, Channels: 1})
	for _, fixture := range []struct {
		name, format, contentType string
		duration                  float64
		raw                       []byte
	}{
		{"legacy-wav", "", "audio/wav", 1, wav},
		{"opus-mp4", "opus", "audio/mp4", 2, opus},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			speech := &catalogSpeech{}
			s, h := setup(t, speech)
			writer := &segueWriter{}
			s.Producer.Text = writer
			show, segments, seguePath := publishedTransition(t, s, "ai-tech", false)
			// Historical handoffs remain available alongside story and show audio.
			bridgeShow := show
			bridgeShow.ID = domain.Hash(show.ID, "format-transport-bridge")
			bridgeShow.Items = append([]domain.ShowItem(nil), show.Items...)
			bridgeShow.Items[0].BridgeAfter = []domain.Turn{{HostID: show.Hosts[0].ID, Kind: "commentary", Text: "Let's turn to the next story."}}
			if err := s.Store.Publish(context.Background(), bridgeShow, nil); err != nil {
				t.Fatal(err)
			}
			prepare := func(name, path string, body any) recordingRoute {
				t.Helper()
				w := request(t, h, http.MethodPost, path, body, http.StatusOK)
				var result struct {
					URL   string      `json:"url"`
					Audio audio.Asset `json:"audio"`
				}
				if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.Audio.Key == "" || result.URL == "" {
					t.Fatal("preparation omitted an exact recording", w.Body.String(), err)
				}
				return recordingRoute{name, result.URL, result.Audio}
			}
			routes := []recordingRoute{
				prepare("segment", "/v1/segments/"+segments[0].ID+"/audio", map[string]any{}),
				prepare("show", "/v1/shows/"+show.ID+"/audio", map[string]any{}),
				prepare("bridge", "/v1/shows/"+bridgeShow.ID+"/bridges/0/audio", map[string]any{}),
				prepare("segue", seguePath, map[string]any{}),
				prepare("audition", "/v1/channels/ai-tech/voice-auditions", map[string]any{"hosts": []map[string]string{{"id": "mara", "voice": "soft"}}}),
			}
			routes = append(routes, recordingRoute{"public", "/v1/public/stations/ai-tech/segments/" + segments[0].ID + "/audio?key=" + routes[0].asset.Key, routes[0].asset})
			for _, route := range routes {
				installRecordingFormat(t, s.Audio.Dir, route.asset, fixture.format, fixture.duration, fixture.raw)
			}
			before, writerBefore := speech.calls.Load(), writer.calls.Load()
			server := httptest.NewServer(h)
			defer server.Close()
			for _, route := range routes {
				t.Run(route.name, func(t *testing.T) {
					etag := `"` + route.asset.Key + `"`
					otherTag := `"` + route.asset.Key + `.opus"`
					if fixture.format == "opus" {
						etag, otherTag = otherTag, etag
					}
					for _, check := range []struct {
						name, method string
						headers      map[string]string
						status       int
						body         []byte
					}{
						{"get", "GET", nil, 200, fixture.raw},
						{"head", "HEAD", nil, 200, nil},
						{"range", "GET", map[string]string{"Range": "bytes=0-31"}, 206, fixture.raw[:32]},
						{"revalidate", "GET", map[string]string{"If-None-Match": etag}, 304, nil},
						{"head-revalidate", "HEAD", map[string]string{"If-None-Match": etag}, 304, nil},
						{"if-range-current", "GET", map[string]string{"Range": "bytes=0-31", "If-Range": etag}, 206, fixture.raw[:32]},
						{"if-range-other-format", "GET", map[string]string{"Range": "bytes=0-31", "If-Range": otherTag}, 200, fixture.raw},
						{"other-format-etag", "GET", map[string]string{"If-None-Match": otherTag}, 200, fixture.raw},
					} {
						t.Run(check.name, func(t *testing.T) {
							r, err := http.NewRequest(check.method, server.URL+route.url, nil)
							if err != nil {
								t.Fatal(err)
							}
							for name, value := range check.headers {
								r.Header.Set(name, value)
							}
							response, err := server.Client().Do(r)
							if err != nil {
								t.Fatal(err)
							}
							defer response.Body.Close()
							body, err := io.ReadAll(response.Body)
							if err != nil {
								t.Fatal(err)
							}
							if response.StatusCode != check.status || !bytes.Equal(body, check.body) {
								t.Fatalf("got status %d, %d bytes; want %d, %d bytes", response.StatusCode, len(body), check.status, len(check.body))
							}
							if response.Header.Get("ETag") != etag {
								t.Fatalf("ETag %q, want %q", response.Header.Get("ETag"), etag)
							}
							if check.status != 304 && response.Header.Get("Content-Type") != fixture.contentType {
								t.Fatalf("Content-Type %q, want %q", response.Header.Get("Content-Type"), fixture.contentType)
							}
							if check.status == 206 && response.Header.Get("Content-Range") != fmt.Sprintf("bytes 0-31/%d", len(fixture.raw)) {
								t.Fatal("range does not identify the exact media bytes", response.Header)
							}
							if check.method == "HEAD" && check.status == 200 && response.Header.Get("Content-Length") != strconv.Itoa(len(fixture.raw)) {
								t.Fatal("HEAD lost the full recording length", response.Header)
							}
							if route.name == "public" && response.Header.Get("Cache-Control") != "private, no-cache, must-revalidate" {
								t.Fatal("public cached media must recheck live access", response.Header)
							}
						})
					}
				})
			}
			// Cached conditional and range reads must still pass current access.
			service, err := auth.New(s.Store, secureOrigin)
			if err != nil {
				t.Fatal(err)
			}
			service.Now = func() time.Time { return now }
			owner, err := service.CreateAccount(context.Background(), "format-owner", "listener", "")
			if err != nil {
				t.Fatal(err)
			}
			stranger, err := service.CreateAccount(context.Background(), "format-stranger", "listener", "")
			if err != nil {
				t.Fatal(err)
			}
			channel := s.Producer.SnapshotChannel()
			channel.OwnerID, channel.Visibility = owner.ListenerID, "private"
			if _, err := s.Store.SaveChannel(context.Background(), channel, channel.SettingsVersion); err != nil {
				t.Fatal(err)
			}
			if err := s.Store.GrantAudition(context.Background(), routes[4].asset.Key, owner.AccountID, channel.ID); err != nil {
				t.Fatal(err)
			}
			s.Auth = service
			invited := s.Handler()
			cookie := loginCookie(t, s, invited, stranger)
			for _, route := range routes {
				for _, method := range []string{"GET", "HEAD"} {
					etag := `"` + route.asset.Key + `"`
					if fixture.format == "opus" {
						etag = `"` + route.asset.Key + `.opus"`
					}
					secureRequest(t, invited, cookie, method, route.url, nil, 404, map[string]string{"Range": "bytes=0-31", "If-None-Match": etag})
				}
			}
			if speech.calls.Load() != before || writer.calls.Load() != writerBefore {
				t.Fatal("cached transport or access checks called a provider")
			}
		})
	}
}
