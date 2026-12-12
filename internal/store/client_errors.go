package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/AntSan813/rill/internal/insights"
)

var ErrInvalidClientError = errors.New("invalid client error")

// clientErrorRoutes mirrors the resolved templates in frontend/src/router.tsx.
// Only these exact templates may enter diagnostics, never concrete route values.
var clientErrorRoutes = []string{
	"/", "/sign-in", "/stories", "/stations", "/stations/:stationId",
	"/stations/:stationId/stories", "/stations/:stationId/studio/:section?",
	"/sources", "/you", "/you/preferences", "/you/budget", "/admin",
	"/admin/production", "/admin/usage-limits", "/admin/ai", "/admin/sources",
	"/admin/pipeline", "/admin/accounts", "/admin/reports", "/admin/reports/:reportId", "/admin/insights",
	"/admin/advertising", "/admin/developer", "/*",
}

type ClientError struct {
	Kind        string `json:"kind"`
	Name        string `json:"name,omitempty"`
	Code        string `json:"code,omitempty"`
	Frame       string `json:"frame,omitempty"`
	Build       string `json:"build"`
	Route       string `json:"route,omitempty"`
	Client      string `json:"client,omitempty"`
	PlayID      string `json:"play_id,omitempty"`
	StationID   string `json:"station_id,omitempty"`
	Fingerprint string `json:"-"`
}

func (e ClientError) Validate() error {
	switch e.Kind {
	case "js_error", "unhandled_rejection", "media_error", "autoplay_blocked", "recording_retry_exhausted", "first_audio_failed":
	default:
		return ErrInvalidClientError
	}
	if strings.TrimSpace(e.Build) == "" || utf8.RuneCountInString(e.Build) > insights.ClientErrorBuildMax || utf8.RuneCountInString(e.Route) > insights.ClientErrorRouteMax || e.Client != "" && !validTelemetryClient(e.Client) || e.PlayID != "" && !validPlayKey(e.PlayID, insights.PlayIDMax) {
		return ErrInvalidClientError
	}
	return nil
}

var (
	clientErrorName  = regexp.MustCompile(fmt.Sprintf(`^[A-Z][A-Za-z0-9]{0,%d}$`, insights.ClientErrorNameMax-1))
	clientErrorCode  = regexp.MustCompile(fmt.Sprintf(`^[a-z][a-z0-9_]{0,%d}$`, insights.ClientErrorCodeMax-1))
	clientErrorBuild = regexp.MustCompile(fmt.Sprintf(`^[A-Za-z0-9][A-Za-z0-9._-]{0,%d}$`, insights.ClientErrorBuildMax-1))
	// Vite emits [name]-[hash].js, including dotted names such as Info.es.
	// Accept only a bare basename: extracting from URLs would admit extensions
	// and other origins. Capture the line but omit the column for grouping.
	clientErrorFrame = regexp.MustCompile(`^([A-Za-z0-9_.-]+-[A-Za-z0-9_-]{` + fmt.Sprint(insights.ClientErrorAssetHashLength) + `}\.js:[0-9]+):[0-9]+$`)
)

// Sanitized retains only structured diagnostics, without normalizing or
// extracting fragments from free text. The server derives the fingerprint.
func (e ClientError) Sanitized() ClientError {
	if !clientErrorName.MatchString(e.Name) {
		e.Name = "Other"
	}
	if e.Kind == "media_error" {
		switch e.Code {
		case "1", "2", "3", "4":
		default:
			e.Code = ""
		}
	} else if !clientErrorCode.MatchString(e.Code) {
		e.Code = ""
	}
	if !clientErrorBuild.MatchString(e.Build) {
		e.Build = "unknown"
	}
	if !slices.Contains(clientErrorRoutes, e.Route) {
		e.Route = "other"
	}
	frameLine := ""
	if len(e.Frame) <= insights.ClientErrorFrameMax {
		if match := clientErrorFrame.FindStringSubmatch(e.Frame); match != nil {
			frameLine = match[1]
		}
	}
	if frameLine == "" {
		e.Frame = ""
	}
	if e.Client == "" {
		e.Client = "unknown"
	}
	sum := sha256.Sum256([]byte(strings.Join([]string{e.Kind, e.Name, e.Code, frameLine}, "|")))
	e.Fingerprint = fmt.Sprintf("%x", sum)[:insights.ClientErrorFingerprintHexLength]
	return e
}

// RecordClientErrors receives a one-way listener key; raw listener/device
// identifiers must never cross this storage boundary.
func (s *Store) RecordClientErrors(ctx context.Context, listenerKey string, items []ClientError, now time.Time) (int, error) {
	if len(items) > insights.ClientErrorsPerRequest || len(listenerKey) != sha256.Size*2 {
		return 0, ErrInvalidClientError
	}
	if _, err := hex.DecodeString(listenerKey); err != nil {
		return 0, ErrInvalidClientError
	}
	for _, e := range items {
		if err := e.Validate(); err != nil {
			return 0, err
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	for _, e := range items {
		e = e.Sanitized()
		if _, err := tx.ExecContext(ctx, `INSERT INTO client_errors(at,fingerprint,kind,name,code,frame,build,route,client,play_id,station_id,listener_key) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, now.UTC().Format(sqlTimeLayout), e.Fingerprint, e.Kind, e.Name, e.Code, e.Frame, e.Build, e.Route, e.Client, e.PlayID, e.StationID, listenerKey); err != nil {
			return 0, err
		}
	}
	return len(items), tx.Commit()
}
