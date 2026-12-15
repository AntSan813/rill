package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/AntSan813/rill/internal/credentials"
	"github.com/AntSan813/rill/internal/providers"
)

func TestProviderMetadataSavesShareOneRevision(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	attachModelRuntime(t, s, providers.Config{TextProvider: "preview", SpeechProvider: "none"}, nil)
	start := make(chan struct{})
	type result struct {
		name     string
		response *httptest.ResponseRecorder
	}
	done := make(chan result, 2)
	for _, name := range []string{"First provider", "Second provider"} {
		raw, err := json.Marshal(providerEntryBody(name, "https://fixture.invalid", ""))
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodPut, "http://127.0.0.1:8768"+modelSettingsPath+"/providers/custom", bytes.NewReader(raw))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-FinalFM-Admin", "true")
		r.Header.Set("Origin", "http://localhost:5173")
		go func() {
			<-start
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			done <- result{name, w}
		}()
	}
	close(start)
	winner := ""
	for range 2 {
		result := <-done
		switch result.response.Code {
		case http.StatusOK:
			if winner != "" {
				t.Fatal("both metadata saves won")
			}
			winner = result.name
		case http.StatusConflict:
			if !strings.Contains(result.response.Body.String(), "provider_key_changed") {
				t.Fatal("wrong conflict")
			}
		default:
			t.Fatal("metadata save failed", result.response.Code, result.response.Body.String())
		}
	}
	entries, err := credentials.LoadProviders(context.Background(), s.Store)
	if err != nil || winner == "" || entries["custom"].Revision != 1 || entries["custom"].Definition.Name != winner {
		t.Fatal("stored metadata differs from winning save", err)
	}
}
