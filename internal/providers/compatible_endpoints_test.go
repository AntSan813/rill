package providers

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

func compatibleFixture(t *testing.T, secure bool) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	calls := &atomic.Int32{}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer fixture-key" {
			t.Error("fixture credential missing")
		}
		switch r.URL.Path {
		case "/v1/models":
			fmt.Fprint(w, `{"data":[{"id":"fixture-model"}]}`)
		case "/v1/chat/completions":
			fmt.Fprint(w, `{"choices":[{"message":{"content":"{}"}}]}`)
		default:
			t.Error("unexpected fixture request", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	server := httptest.NewUnstartedServer(handler)
	if secure {
		server.StartTLS()
	} else {
		server.Start()
	}
	t.Cleanup(server.Close)
	return server, calls
}

func compatibleJSONRequest() JSONRequest {
	return JSONRequest{Task: "fixture", Input: map[string]string{"text": "fixture"}, Schema: json.RawMessage(`{"type":"object"}`)}
}

func compatibleEntry(endpoint string) ProviderEntry {
	value := entryFixture("openai-compatible", "Compatible", "openai-compatible", endpoint)
	return ProviderEntry{Definition: &value}
}

func TestSavedCompatibleEndpointRequiresHTTPS(t *testing.T) {
	server, calls := compatibleFixture(t, false)
	config := Config{TextProvider: "preview", SpeechProvider: "none", CompatibleKey: "fixture-key"}
	runtime, _ := runtimeFixture(t, config, server.Client(), nil, nil)
	saved := map[string]ProviderEntry{"openai-compatible": compatibleEntry(server.URL + "/v1")}
	if _, err := runtime.listModels(context.Background(), ConfigWithEntries(config, saved), "openai-compatible"); !errors.Is(err, ErrInvalidCredential) {
		t.Fatal("HTTP admin endpoint reached metadata validation", err)
	}
	if err := runtime.SetEntries(saved); !errors.Is(err, ErrInvalidCredential) {
		t.Fatal("HTTP admin endpoint activated", err)
	}
	overlaid := ConfigWithEntries(config, saved)
	overlaid.TextProvider, overlaid.TextModel = "openai-compatible", "fixture-model"
	if _, _, err := NewRegistry().Build(overlaid, server.Client()); !errors.Is(err, ErrInvalidCredential) {
		t.Fatal("HTTP saved endpoint constructed a generation adapter", err)
	}
	if calls.Load() != 0 {
		t.Fatal("HTTP endpoint received a credential", calls.Load())
	}
}

func TestSavedCompatibleEndpointBlocksResolvedPrivateAddresses(t *testing.T) {
	for _, hostname := range []string{"127.0.0.1", "localhost"} {
		t.Run(hostname, func(t *testing.T) {
			server, calls := compatibleFixture(t, true)
			endpoint := strings.Replace(server.URL, "127.0.0.1", hostname, 1) + "/v1"
			client := server.Client()
			client.Transport.(*http.Transport).TLSClientConfig.ServerName = "127.0.0.1"
			config := Config{TextProvider: "preview", SpeechProvider: "none", CompatibleKey: "fixture-key"}
			runtime, _ := runtimeFixture(t, config, client, nil, nil)
			saved := map[string]ProviderEntry{"openai-compatible": compatibleEntry(endpoint)}
			if _, err := runtime.listModels(context.Background(), ConfigWithEntries(config, saved), "openai-compatible"); err == nil {
				t.Fatal("saved private endpoint validated a key")
			}
			if err := runtime.SetEntries(saved); err != nil {
				t.Fatal("local adapter reconstruction should not resolve DNS", err)
			}
			runtime.RefreshCatalog(context.Background(), true)
			if len(catalogIDs(runtime, "openai-compatible", true)) != 0 {
				t.Fatal("private model list entered the catalog")
			}
			pair, err := runtime.Prepare(ModelSelection{Provider: "openai-compatible", Model: "fixture-model"}, ModelSelection{Provider: "none"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := pair.Text.GenerateJSON(context.Background(), compatibleJSONRequest()); err == nil {
				t.Fatal("generation reached saved private endpoint")
			}
			state := InitialModelState(pair.Text.Info(), pair.Speech.Info())
			settings := ModelSettings{Revision: 1, Text: state.Text, Speech: state.Speech}
			restored, err := NewRuntimeWithEntries(NewRegistry(), config, client, nil, nil, settings, state, saved)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := restored.Current().Text.GenerateJSON(context.Background(), compatibleJSONRequest()); err == nil {
				t.Fatal("restart lost saved-endpoint connection policy")
			}
			if calls.Load() != 0 {
				t.Fatal("a resolved private destination received a credential", calls.Load())
			}
		})
	}
}

func TestCompatibleEnvironmentAndServerAllowanceKeepLocalEndpoints(t *testing.T) {
	for _, secure := range []bool{false, true} {
		for _, savedEndpoint := range []bool{false, true} {
			t.Run(fmt.Sprintf("https_%t_saved_%t", secure, savedEndpoint), func(t *testing.T) {
				server, calls := compatibleFixture(t, secure)
				config := Config{TextProvider: "openai-compatible", TextModel: "fixture-model", SpeechProvider: "none", CompatibleKey: "fixture-key", CompatibleBaseURL: server.URL + "/v1", AllowPrivateCompatibleEndpoints: savedEndpoint}
				runtime, _ := runtimeFixture(t, config, server.Client(), nil, nil)
				if savedEndpoint {
					if err := runtime.SetEntries(map[string]ProviderEntry{"openai-compatible": compatibleEntry(config.CompatibleBaseURL)}); err != nil {
						t.Fatal(err)
					}
				}
				if _, err := runtime.listModels(context.Background(), runtime.config, "openai-compatible"); err != nil {
					t.Fatal("server-configured endpoint stopped working", err)
				}
				runtime.RefreshCatalog(context.Background(), true)
				if _, err := runtime.Current().Text.GenerateJSON(context.Background(), compatibleJSONRequest()); err != nil {
					t.Fatal("local server endpoint stopped generating", err)
				}
				if calls.Load() != 3 {
					t.Fatal("missing metadata or generation fixture calls", calls.Load())
				}
			})
		}
	}
}

func TestPrivateCompatibleEndpointAllowanceRequiresExplicitServerSetting(t *testing.T) {
	for _, value := range []string{"", "false", "TRUE", "true"} {
		t.Run("value_"+value, func(t *testing.T) {
			t.Setenv("FINALFM_ALLOW_PRIVATE_COMPATIBLE_ENDPOINTS", value)
			if got := ConfigFromEnv().AllowPrivateCompatibleEndpoints; got != (value == "true") {
				t.Fatal("private endpoints allowed without the explicit server setting", got)
			}
		})
	}
}

func TestPublicProviderConnectionChecksResolvedSocketAddresses(t *testing.T) {
	for _, address := range []string{"8.8.8.8:443", "[2606:4700:4700::1111]:8443"} {
		if err := publicProviderConnection(context.Background(), "tcp", address, nil); err != nil {
			t.Fatal("public connection refused", err)
		}
	}
	for _, address := range []string{"127.0.0.1:443", "169.254.169.254:443", "10.0.0.1:443", "172.16.0.1:443", "192.168.0.1:443", "100.64.0.1:443", "[::1]:443", "[::ffff:127.0.0.1]:443", "[fc00::1]:443", "[fe80::1]:443", "[2001:db8::1]:443", "0.0.0.0:443", "models.fixture.invalid:443"} {
		t.Run(address, func(t *testing.T) {
			if err := publicProviderConnection(context.Background(), "tcp", address, nil); err == nil {
				t.Fatal("unsafe resolved connection accepted", address)
			}
		})
	}
}

func TestSavedCompatibleTransportCannotBypassConnectionGuard(t *testing.T) {
	for _, hook := range []string{"proxy", "dial", "dial_context", "dial_tls", "dial_tls_context", "nonstandard_transport"} {
		t.Run(hook, func(t *testing.T) {
			server, calls := compatibleFixture(t, true)
			var bypass atomic.Int32
			client := server.Client()
			transport := client.Transport.(*http.Transport).Clone()
			client.Transport = transport
			plainDial := func(network, address string) (net.Conn, error) { bypass.Add(1); return net.Dial(network, address) }
			tlsDial := func(network, address string) (net.Conn, error) {
				bypass.Add(1)
				return tls.Dial(network, address, transport.TLSClientConfig)
			}
			switch hook {
			case "proxy":
				transport.Proxy = func(*http.Request) (*url.URL, error) { bypass.Add(1); return nil, nil }
			case "dial":
				transport.Dial = plainDial
			case "dial_context":
				transport.DialContext = func(_ context.Context, network, address string) (net.Conn, error) { return plainDial(network, address) }
			case "dial_tls":
				transport.DialTLS = tlsDial
			case "dial_tls_context":
				transport.DialTLSContext = func(_ context.Context, network, address string) (net.Conn, error) { return tlsDial(network, address) }
			case "nonstandard_transport":
				client.Transport = attemptRoundTrip(func(r *http.Request) (*http.Response, error) { bypass.Add(1); return transport.RoundTrip(r) })
			}
			config := ConfigWithEntries(Config{CompatibleKey: "fixture-key"}, map[string]ProviderEntry{"openai-compatible": compatibleEntry(server.URL + "/v1")})
			guarded, err := compatibleClient(config, client)
			if err == nil {
				request, _ := http.NewRequest(http.MethodGet, server.URL+"/v1/models", nil)
				request.Header.Set("Authorization", "Bearer fixture-key")
				response, requestErr := guarded.Do(request)
				if response != nil {
					response.Body.Close()
				}
				if requestErr == nil {
					t.Error("a custom transport bypassed the public destination policy")
				}
			}
			if bypass.Load() != 0 || calls.Load() != 0 {
				t.Fatal("unsafe transport hook or fixture received a credential", bypass.Load(), calls.Load())
			}
		})
	}
}

func TestCompatibleGenerationRefusesRedirects(t *testing.T) {
	var leaked atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked.Add(1)
		fmt.Fprint(w, `{"choices":[{"message":{"content":"{}"}}]}`)
	}))
	defer target.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer origin.Close()
	config := Config{TextProvider: "openai-compatible", TextModel: "fixture-model", SpeechProvider: "none", CompatibleKey: "fixture-key", CompatibleBaseURL: origin.URL + "/v1", AllowPrivateCompatibleEndpoints: true}
	text, _, err := NewRegistry().Build(ConfigWithEntries(config, map[string]ProviderEntry{"openai-compatible": compatibleEntry(config.CompatibleBaseURL)}), origin.Client())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := text.GenerateJSON(context.Background(), compatibleJSONRequest()); err == nil || leaked.Load() != 0 {
		t.Fatal("generation followed a redirect outside the configured endpoint", err, leaked.Load())
	}
}
