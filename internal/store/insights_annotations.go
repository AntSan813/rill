package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/insights"
)

var ErrInsightAnnotation = errors.New("invalid insight annotation")

// InsightAnnotation is the safe chart-marker projection. Audit identity stays
// in storage and never becomes an account identifier in the chart response.
type InsightAnnotation struct {
	ID        string    `json:"id"`
	At        time.Time `json:"at"`
	Kind      string    `json:"kind"`
	Label     string    `json:"label"`
	Ref       string    `json:"ref,omitempty"`
	StationID string    `json:"station_id,omitempty"`
}

type InsightAnnotationInput struct {
	Kind  string     `json:"kind"`
	Label string     `json:"label"`
	Ref   string     `json:"ref,omitempty"`
	At    *time.Time `json:"at,omitempty"`
}

func (s *Store) ensureInsightAnnotationsSchema(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS insight_annotations(
id TEXT PRIMARY KEY, at TEXT NOT NULL, kind TEXT NOT NULL CHECK(kind IN ('deploy','note')),
label TEXT NOT NULL, ref TEXT, created_by TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS insight_annotation_at ON insight_annotations(at);
CREATE UNIQUE INDEX IF NOT EXISTS insight_annotation_deploy_ref ON insight_annotations(ref) WHERE kind='deploy' AND ref IS NOT NULL;`)
	return err
}

func (s *Store) CreateInsightAnnotation(ctx context.Context, input InsightAnnotationInput, actor string, now time.Time) (InsightAnnotation, error) {
	input.Label, input.Ref = strings.TrimSpace(input.Label), strings.TrimSpace(input.Ref)
	if (input.Kind != "deploy" && input.Kind != "note") || input.Label == "" || !utf8.ValidString(input.Label) || !utf8.ValidString(input.Ref) || utf8.RuneCountInString(input.Label) > insights.InsightAnnotationLabelMax || utf8.RuneCountInString(input.Ref) > insights.InsightAnnotationRefMax || actor == "" || now.IsZero() {
		return InsightAnnotation{}, ErrInsightAnnotation
	}
	at := now.UTC()
	if input.At != nil {
		if input.At.IsZero() {
			return InsightAnnotation{}, ErrInsightAnnotation
		}
		at = input.At.UTC()
	}
	var entropy [16]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		return InsightAnnotation{}, err
	}
	value := InsightAnnotation{ID: "annotation_" + hex.EncodeToString(entropy[:]), At: at, Kind: input.Kind, Label: input.Label, Ref: input.Ref}
	var ref any
	if input.Ref != "" {
		ref = input.Ref
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return value, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `INSERT INTO insight_annotations(id,at,kind,label,ref,created_by) VALUES(?,?,?,?,?,?) ON CONFLICT DO NOTHING`, value.ID, value.At.Format(sqlTimeLayout), value.Kind, value.Label, ref, actor); err != nil {
		return value, err
	}
	if value.Kind == "deploy" && value.Ref != "" {
		var storedAt string
		if err = tx.QueryRowContext(ctx, `SELECT id,at,label FROM insight_annotations WHERE kind='deploy' AND ref=?`, value.Ref).Scan(&value.ID, &storedAt, &value.Label); err != nil {
			return value, err
		}
		if value.At, err = time.Parse(time.RFC3339Nano, storedAt); err != nil {
			return value, err
		}
	}
	return value, tx.Commit()
}

// InsightAnnotations merges saved markers with live immutable configuration
// revisions. Current visibility is checked before any station/source label is
// projected; neither configuration content nor editor identities are returned.
func (s *Store) InsightAnnotations(ctx context.Context, actor string, from, to time.Time) ([]InsightAnnotation, error) {
	if from.IsZero() || !to.After(from) || to.Sub(from) > time.Duration(insights.InsightWindowMaxDays)*24*time.Hour {
		return nil, ErrInsightAnnotation
	}
	values := []InsightAnnotation{}
	appendAt := func(value InsightAnnotation, at string) error {
		parsed, err := time.Parse(time.RFC3339Nano, at)
		if err != nil {
			return err
		}
		if !parsed.Before(from) && parsed.Before(to) {
			value.At = parsed.UTC()
			values = append(values, value)
		}
		return nil
	}
	// Date bounds preserve plain-column range indexes and tolerate legacy JSON
	// clocks with variable RFC 3339 fractional precision; Go checks exact bounds.
	lo, hi := from.UTC().Format(time.DateOnly), to.UTC().AddDate(0, 0, 1).Format(time.DateOnly)
	rows, err := s.db.QueryContext(ctx, `SELECT id,at,kind,label,coalesce(ref,'') FROM insight_annotations WHERE at>=? AND at<?`, lo, hi)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var value InsightAnnotation
		var at string
		if err = rows.Scan(&value.ID, &at, &value.Kind, &value.Label, &value.Ref); err != nil {
			break
		}
		if err = appendAt(value, at); err != nil {
			break
		}
	}
	if err = errors.Join(err, rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	rows, err = s.db.QueryContext(ctx, `SELECT b.station_id,b.revision,b.saved_at,c.data FROM station_brief_revisions b JOIN channels c ON c.id=b.station_id WHERE b.saved_at>=? AND b.saved_at<?`, lo, hi)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var station, at string
		var revision int
		var raw []byte
		if err = rows.Scan(&station, &revision, &at, &raw); err != nil {
			break
		}
		var channel domain.Channel
		if err = json.Unmarshal(raw, &channel); err != nil {
			break
		}
		if channel.HiddenFrom(actor) {
			continue
		}
		value := InsightAnnotation{ID: fmt.Sprintf("brief:%s:%d", station, revision), Kind: "brief", Label: channel.Name + " brief revised", StationID: station}
		if err = appendAt(value, at); err != nil {
			break
		}
	}
	if err = errors.Join(err, rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	rows, err = s.db.QueryContext(ctx, `SELECT revision,at FROM system_settings_revisions WHERE key=? AND at>=? AND at<?`, ProductionModelsSetting, lo, hi)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var revision int64
		var at string
		if err = rows.Scan(&revision, &at); err != nil {
			break
		}
		if err = appendAt(InsightAnnotation{ID: "models:" + strconv.FormatInt(revision, 10), Kind: "models", Label: "Model settings revised"}, at); err != nil {
			break
		}
	}
	if err = errors.Join(err, rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	rows, err = s.db.QueryContext(ctx, `SELECT revision,json_extract(data,'$.updated_at') FROM developer_settings_revisions WHERE json_extract(data,'$.updated_at')>=? AND json_extract(data,'$.updated_at')<?`, lo, hi)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var revision int64
		var at string
		if err = rows.Scan(&revision, &at); err != nil {
			break
		}
		if err = appendAt(InsightAnnotation{ID: "developer:" + strconv.FormatInt(revision, 10), Kind: "developer", Label: "Developer settings revised"}, at); err != nil {
			break
		}
	}
	if err = errors.Join(err, rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	rows, err = s.db.QueryContext(ctx, `SELECT e.id,e.at,e.kind,s.data FROM pipeline_events e JOIN sources s ON s.id=e.source_id WHERE e.kind IN ('source_saved','connection_saved') AND e.at>=? AND e.at<?`, lo, hi)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		var at, kind string
		var raw []byte
		if err = rows.Scan(&id, &at, &kind, &raw); err != nil {
			break
		}
		var source domain.Source
		if err = json.Unmarshal(raw, &source); err != nil {
			break
		}
		if !domain.SourceVisible(source, actor) {
			continue
		}
		label := source.Name + " source saved"
		if kind == "connection_saved" {
			label = source.Name + " connection saved"
		}
		if err = appendAt(InsightAnnotation{ID: "sources:" + strconv.FormatInt(id, 10), Kind: "sources", Label: label}, at); err != nil {
			break
		}
	}
	if err = errors.Join(err, rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	sort.Slice(values, func(i, j int) bool {
		if !values[i].At.Equal(values[j].At) {
			return values[i].At.Before(values[j].At)
		}
		return values[i].ID < values[j].ID
	})
	return values, nil
}
