package api_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
)

func TestSourcePublisherAPIRoundTripAndLegacyEdits(t *testing.T) {
	for _, admin := range []bool{false, true} {
		name := "owner"
		if admin {
			name = "admin"
		}
		t.Run(name, func(t *testing.T) {
			f := invitedFixture(t)
			f.server.DynamicSources = true
			client, calls := apiBlueskyClient(t)
			f.server.FeedClient = client
			cookie, path := f.aliceCookie, "/v1/sources"
			if admin {
				account, err := f.server.Auth.CreateAccount(context.Background(), "publisher-admin", "admin", "")
				if err != nil {
					t.Fatal(err)
				}
				cookie, path = loginCookie(t, f.server, f.handler, account), "/v1/admin/sources"
			}
			body := domain.Source{Name: "The Verge (Bluesky)", Publisher: " The Verge ", Kind: "bluesky", URL: domain.BlueskyProfileURL(apiBlueskyDID), Access: "public", Enabled: true}
			w := secureRequest(t, f.handler, cookie, "POST", path, body, 200, nil)
			var saved domain.Source
			if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil {
				t.Fatal(err)
			}
			if saved.Publisher != "The Verge" {
				t.Errorf("save response lost publisher: %s", w.Body.String())
			}
			w = secureRequest(t, f.handler, cookie, "GET", "/v1/sources", nil, 200, nil)
			var sources []domain.Source
			if err := json.Unmarshal(w.Body.Bytes(), &sources); err != nil {
				t.Fatal(err)
			}
			found := false
			for _, source := range sources {
				if source.ID == saved.ID {
					found = true
					if source.Publisher != "The Verge" {
						t.Errorf("source listing lost publisher: %s", w.Body.String())
					}
				}
			}
			if !found {
				t.Fatal("saved source missing from listing")
			}
			// Previous browser releases send complete source settings without
			// the additive publisher field when editing any setting.
			legacy := map[string]any{"version": saved.Version, "name": "The Verge (Bluesky, edited)", "kind": body.Kind, "url": body.URL, "categories": []string{}, "access": body.Access, "enabled": false}
			w = secureRequest(t, f.handler, cookie, "PATCH", path+"/"+saved.ID, legacy, 200, nil)
			current, err := f.server.Store.Source(context.Background(), saved.ID)
			if err != nil {
				t.Fatal(err)
			}
			if current.Publisher != "The Verge" || current.Name != legacy["name"] || current.Enabled {
				t.Errorf("legacy edit cleared publisher or lost settings: %+v; response=%s", current, w.Body.String())
			}
			legacy["version"], legacy["publisher"] = current.Version, ""
			secureRequest(t, f.handler, cookie, "PATCH", path+"/"+saved.ID, legacy, 200, nil)
			current, err = f.server.Store.Source(context.Background(), saved.ID)
			if err != nil || current.Publisher != "" || current.PublisherName() != current.Name {
				t.Fatal("explicit empty publisher did not reset the default", current, err)
			}
			if calls.Load() != 0 {
				t.Fatal("publisher configuration made a feed request", calls.Load())
			}
		})
	}
}
