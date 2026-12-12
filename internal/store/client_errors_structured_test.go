package store

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/AntSan813/rill/internal/insights"
)

// Read every retained column so privacy assertions also cover metadata and keys.
func storedClientError(t *testing.T, s *Store) map[string]any {
	t.Helper()
	rows, err := s.db.Query(`SELECT * FROM client_errors ORDER BY id DESC LIMIT 1`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	if !rows.Next() {
		t.Fatal("missing retained error", rows.Err())
	}
	values, targets := make([]any, len(columns)), make([]any, len(columns))
	for i := range targets {
		targets[i] = &values[i]
	}
	if err := rows.Scan(targets...); err != nil {
		t.Fatal(err)
	}
	row := make(map[string]any, len(columns))
	for i, column := range columns {
		row[column] = values[i]
	}
	return row
}

func TestClientErrorStorageRejectsAdversarialCorpus(t *testing.T) {
	// Exact inputs and sensitive fragments from Astra's third redaction matrix.
	data, err := os.ReadFile("testdata/client_errors_adversarial.json")
	if err != nil {
		t.Fatal(err)
	}
	var corpus []struct {
		Case, Input string
		Sensitive   []string
	}
	if err := json.Unmarshal(data, &corpus); err != nil || len(corpus) != 36 {
		t.Fatal("incomplete adversarial corpus", len(corpus), err)
	}
	f := seedInsightListening(t)
	for _, tc := range corpus {
		t.Run(tc.Case, func(t *testing.T) {
			for _, field := range []string{"name", "code", "media_code", "frame"} {
				t.Run(field, func(t *testing.T) {
					e := ClientError{Kind: "js_error", Name: "TypeError", Code: "play_failed", Build: "r1", Frame: "index-ZX0OnBQj.js:12:3"}
					wantName, wantCode, wantFrame := e.Name, e.Code, e.Frame
					switch field {
					case "name":
						e.Name, wantName = tc.Input, "Other"
					case "code":
						e.Code, wantCode = tc.Input, ""
					case "media_code":
						e.Kind, e.Code, wantCode = "media_error", tc.Input, ""
					case "frame":
						e.Frame, wantFrame = tc.Input, ""
					}
					if n, err := f.db.RecordClientErrors(context.Background(), ClientErrorListenerKey("listener"), []ClientError{e}, f.window.From); err != nil || n != 1 {
						t.Fatal("storage", n, err)
					}
					row := storedClientError(t, f.db)
					if _, exists := row["message"]; exists {
						t.Fatal("free-text message column retained")
					}
					if row["name"] != wantName || row["code"] != wantCode || row["frame"] != wantFrame {
						t.Fatalf("unexpected structured fields: %+v", row)
					}
					for column, value := range row {
						for _, candidate := range corpus {
							for _, sensitive := range candidate.Sensitive {
								if strings.Contains(strings.ToLower(fmt.Sprint(value)), strings.ToLower(sensitive)) {
									t.Fatalf("%s retained sensitive substring %q", column, sensitive)
								}
							}
						}
					}
				})
			}
		})
	}
	var count int
	if err := f.db.db.QueryRow(`SELECT COUNT(*) FROM client_errors`).Scan(&count); err != nil || count != 4*len(corpus) {
		t.Fatal("missing retained corpus rows", count, err)
	}
}

func TestClientErrorStorageAndFingerprint(t *testing.T) {
	f := seedInsightListening(t)
	for _, tc := range []struct {
		kind, name, code, frame, fingerprint string
	}{
		{"js_error", "TypeError", "play_failed", "index-ZX0OnBQj.js:12:3", "506f80c1c777dfe5"},
		{"media_error", "MediaError", "3", "index-ZX0OnBQj.js:12:3", "6a81866749265a80"},
		{"autoplay_blocked", "NotAllowedError", "", "index-ZX0OnBQj.js:12:3", "0f536802917ae544"},
		{"unhandled_rejection", "AbortError", "", "Info.es-f6i_fMBW.js:4:9", "59aaa190ec1292e9"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := ClientError{Kind: tc.kind, Name: tc.name, Code: tc.code, Frame: tc.frame, Build: "release-abc", Route: "/stations/:stationId", Client: "phone_browser", PlayID: "play-one", StationID: "station-a"}
			key := ClientErrorListenerKey("private-listener-id")
			for range 2 {
				if n, err := f.db.RecordClientErrors(context.Background(), key, []ClientError{e}, f.window.From); err != nil || n != 1 {
					t.Fatal("storage", n, err)
				}
				row := storedClientError(t, f.db)
				if row["kind"] != tc.kind || row["name"] != tc.name || row["code"] != tc.code || row["frame"] != tc.frame || row["fingerprint"] != tc.fingerprint || row["build"] != e.Build || row["route"] != e.Route || row["client"] != e.Client || row["listener_key"] != key {
					t.Fatalf("structured record changed: %+v", row)
				}
			}
			other := e
			other.Frame = e.Frame[:strings.LastIndex(e.Frame, ":")+1] + "99"
			other.Build, other.Route, other.Client, other.PlayID, other.StationID = "r2", "/", "desktop_browser", "other-play", "station-b"
			if got := other.Sanitized().Fingerprint; got != tc.fingerprint {
				t.Fatal("column or metadata changed grouping", got)
			}
			// Exact line, bundle hash, kind, name and code remain significant.
			for _, change := range []func(*ClientError){
				func(e *ClientError) { e.Frame = e.Frame[:strings.LastIndex(e.Frame, ":")] + "0:3" },
				func(e *ClientError) { e.Frame = "index-ZX0OnBQk.js:12:3" },
				func(e *ClientError) { e.Kind = "first_audio_failed" },
				func(e *ClientError) { e.Name = "OtherError" },
				func(e *ClientError) {
					e.Code = ""
					if tc.code == "" {
						e.Code = "failed"
					}
				},
			} {
				changed := e
				change(&changed)
				if got := changed.Sanitized().Fingerprint; got == tc.fingerprint {
					t.Fatal("distinct failure collapsed", changed)
				}
			}
			page, err := f.db.InsightRecords(context.Background(), "client_errors", f.window, "fingerprint", tc.fingerprint, "", 100)
			if err != nil || len(page.Records) != 2 {
				t.Fatal("diagnostic projection", page, err)
			}
			for _, record := range page.Records {
				raw, err := json.Marshal(record)
				if err != nil {
					t.Fatal(err)
				}
				var fields map[string]any
				if err := json.Unmarshal(raw, &fields); err != nil {
					t.Fatal(err)
				}
				if fields["name"] != tc.name || fields["frame"] != tc.frame {
					t.Fatal("structured fields missing from projection", fields)
				}
				for _, forbidden := range []string{"message", "listener_key", "listener_id", "device_id"} {
					if _, ok := fields[forbidden]; ok {
						t.Fatal("private field exposed", forbidden)
					}
				}
			}
		})
	}
}

func TestClientErrorStructuredFieldRules(t *testing.T) {
	f := seedInsightListening(t)
	for _, tc := range []struct{ field, input, want string }{
		{"name", "A", "A"}, {"name", "T0", "T0"},
		{"name", strings.Repeat("A", insights.ClientErrorNameMax), strings.Repeat("A", insights.ClientErrorNameMax)},
		{"name", strings.Repeat("A", insights.ClientErrorNameMax+1), "Other"},
		{"name", "", "Other"}, {"name", "typeError", "Other"}, {"name", "Type_Error", "Other"}, {"name", "Type-Error", "Other"}, {"name", "TypeError\n", "Other"}, {"name", " TypeError", "Other"}, {"name", "ＴypeError", "Other"},
		{"code", "a", "a"}, {"code", "decode_failed_3", "decode_failed_3"},
		{"code", strings.Repeat("a", insights.ClientErrorCodeMax), strings.Repeat("a", insights.ClientErrorCodeMax)},
		{"code", strings.Repeat("a", insights.ClientErrorCodeMax+1), ""},
		{"code", "TypeError", ""}, {"code", "3", ""}, {"code", "decode-failed", ""}, {"code", "decode.failed", ""}, {"code", "failed\n", ""}, {"code", "ｆailed", ""},
		{"media_code", "1", "1"}, {"media_code", "2", "2"}, {"media_code", "3", "3"}, {"media_code", "4", "4"},
		{"media_code", "0", ""}, {"media_code", "5", ""}, {"media_code", "03", ""}, {"media_code", "3.0", ""}, {"media_code", "-1", ""}, {"media_code", "decode_failed", ""}, {"media_code", "3\n", ""}, {"media_code", "３", ""},
		{"build", "rill-20261026.abc_123", "rill-20261026.abc_123"}, {"build", "Invalid ?token='pvtK9sW4'", "unknown"}, {"build", "alice@example.test", "unknown"},
		{"frame", "admin-insights-qGHFf1Dr.js:12:3", "admin-insights-qGHFf1Dr.js:12:3"},
		{"frame", "textarea-Cf-Ybdon.js:12:3", "textarea-Cf-Ybdon.js:12:3"},
		{"frame", "Info.es-f6i_fMBW.js:1:2", "Info.es-f6i_fMBW.js:1:2"},
		{"frame", "", ""}, {"frame", "app.js:1:2", ""}, {"frame", "app.abc123.js:1:2", ""}, {"frame", "index-abc123.js:1:2", ""}, {"frame", "index-AbCd12345.js:1:2", ""},
		{"frame", "index-AbCd1234.mjs:1:2", ""}, {"frame", "index-AbCd1234.js.map:1:2", ""},
		{"frame", "/assets/index-AbCd1234.js:1:2", ""}, {"frame", `C:\private\index-AbCd1234.js:1:2`, ""},
		{"frame", "index-AbCd1234.js?token=private:1:2", ""}, {"frame", "index-AbCd1234.js:1:2#token=private", ""},
		{"frame", "index-AbCd1234.js:line:2", ""}, {"frame", "index-AbCd1234.js:1:-2", ""}, {"frame", "index-AbCd1234.js:1:2\n", ""},
		{"frame", "index-AbCd1234.js：1：2", ""}, {"frame", "index-AbCd1234.js:1:2)", ""},
		{"frame", strings.Repeat("a", insights.ClientErrorFrameMax) + "-AbCd1234.js:1:2", ""},
	} {
		t.Run(tc.field+"/"+tc.input, func(t *testing.T) {
			e := ClientError{Kind: "js_error", Build: "r1"}
			switch tc.field {
			case "name":
				e.Name = tc.input
			case "code":
				e.Code = tc.input
			case "media_code":
				e.Kind, e.Code = "media_error", tc.input
			case "build":
				e.Build = tc.input
			case "frame":
				e.Frame = tc.input
			}
			if n, err := f.db.RecordClientErrors(context.Background(), ClientErrorListenerKey("listener"), []ClientError{e}, f.window.From); err != nil || n != 1 {
				t.Fatal("storage", n, err)
			}
			field := tc.field
			if field == "media_code" {
				field = "code"
			}
			if got := storedClientError(t, f.db)[field]; got != tc.want {
				t.Fatalf("retained %s=%q, want %q", field, got, tc.want)
			}
		})
	}
}

func TestClientErrorSchemaIsStructured(t *testing.T) {
	f := seedInsightListening(t)
	rows, err := f.db.db.Query(`SELECT name FROM pragma_table_info('client_errors') ORDER BY cid`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var column string
		if err := rows.Scan(&column); err != nil {
			t.Fatal(err)
		}
		got = append(got, column)
	}
	want := []string{"id", "at", "fingerprint", "kind", "name", "code", "frame", "build", "route", "client", "play_id", "station_id", "listener_key"}
	if err := rows.Err(); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatal("unexpected client error schema", got, err)
	}
}

func TestClientErrorStorageRejectsOriginFrames(t *testing.T) {
	f := seedInsightListening(t)
	for _, frame := range []string{
		"https://other.example/assets/index-AbCd1234.js:12:3",
		"chrome-extension://private-extension/index-AbCd1234.js:12:3",
		"moz-extension://private-extension/index-AbCd1234.js:12:3",
		"file:///Users/alice/index-AbCd1234.js:12:3",
		"at play (https://rill.example/assets/index-AbCd1234.js:12:3)",
	} {
		t.Run(frame, func(t *testing.T) {
			e := ClientError{Kind: "js_error", Build: "r1", Frame: frame}
			if n, err := f.db.RecordClientErrors(context.Background(), ClientErrorListenerKey("listener"), []ClientError{e}, f.window.From); err != nil || n != 1 {
				t.Fatal("storage", n, err)
			}
			var stored string
			if err := f.db.db.QueryRow(`SELECT frame FROM client_errors ORDER BY id DESC LIMIT 1`).Scan(&stored); err != nil {
				t.Fatal(err)
			}
			if stored != "" {
				t.Fatalf("origin frame retained as %q", stored)
			}
		})
	}
}
