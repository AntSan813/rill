package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
)

const DefaultFullerEvidencePermissionNote = "Publicly available article linked from the publisher's own feed, fetched once per item to summarize and cite it for a small invited beta; not republished in full."

type FullerEvidenceSettings struct {
	Revision       int64     `json:"revision"`
	PermissionNote string    `json:"permission_note"`
	UpdatedAt      time.Time `json:"updated_at,omitzero"`
}

type FullerEvidenceSettingsRevision struct {
	FullerEvidenceSettings
	ActorID string    `json:"actor_id"`
	Action  string    `json:"action"`
	At      time.Time `json:"at"`
	Result  string    `json:"result"`
}

func (s *Store) ensureFullerEvidenceSettingsSchema(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS fuller_evidence_settings(
id INTEGER PRIMARY KEY CHECK(id=1), revision INTEGER NOT NULL CHECK(revision>=2),
permission_note TEXT NOT NULL, updated_at TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS fuller_evidence_settings_revisions(
id INTEGER NOT NULL REFERENCES fuller_evidence_settings(id), revision INTEGER NOT NULL CHECK(revision>=2),
permission_note TEXT NOT NULL, actor_id TEXT NOT NULL, action TEXT NOT NULL, at TEXT NOT NULL, result TEXT NOT NULL,
PRIMARY KEY(id,revision));`)
	return err
}

func fullerEvidenceSettings(ctx context.Context, q querier) (FullerEvidenceSettings, error) {
	var value FullerEvidenceSettings
	var updated string
	err := q.QueryRowContext(ctx, "SELECT revision,permission_note,updated_at FROM fuller_evidence_settings WHERE id=1").Scan(&value.Revision, &value.PermissionNote, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		// A virtual default keeps startup and ordinary reads free of data writes.
		return FullerEvidenceSettings{Revision: 1, PermissionNote: DefaultFullerEvidencePermissionNote}, nil
	}
	if err == nil {
		value.UpdatedAt, err = time.Parse(sqlTimeLayout, updated)
	}
	return value, err
}

func (s *Store) FullerEvidenceSettings(ctx context.Context) (FullerEvidenceSettings, error) {
	return fullerEvidenceSettings(ctx, s.db)
}

func (s *Store) SaveFullerEvidenceSettings(ctx context.Context, note string, expected int64, actorAccountID string, trustedLocal bool, at time.Time) (FullerEvidenceSettings, error) {
	note = strings.TrimSpace(note)
	if note == "" || utf8.RuneCountInString(note) > 500 || !utf8.ValidString(note) || at.IsZero() {
		return FullerEvidenceSettings{}, auth.ErrInvalidInput
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return FullerEvidenceSettings{}, err
	}
	defer tx.Rollback()
	actor := actorAccountID
	if actor != "" {
		if err := checkAccountAdmin(ctx, tx, actor); err != nil {
			return FullerEvidenceSettings{}, err
		}
	} else if actor == "" && trustedLocal {
		actor = "local-admin"
	} else if actor == "" {
		return FullerEvidenceSettings{}, auth.ErrUnauthorized
	}
	current, err := fullerEvidenceSettings(ctx, tx)
	if err != nil {
		return FullerEvidenceSettings{}, err
	}
	if expected < 1 || expected != current.Revision {
		return current, ErrConflict
	}
	if note == current.PermissionNote {
		return current, nil
	}
	next := FullerEvidenceSettings{Revision: expected + 1, PermissionNote: note, UpdatedAt: at.UTC()}
	if current.Revision == 1 {
		_, err = tx.ExecContext(ctx, "INSERT INTO fuller_evidence_settings(id,revision,permission_note,updated_at) VALUES(1,?,?,?)", next.Revision, next.PermissionNote, next.UpdatedAt.Format(sqlTimeLayout))
	} else {
		_, err = tx.ExecContext(ctx, "UPDATE fuller_evidence_settings SET revision=?,permission_note=?,updated_at=? WHERE id=1 AND revision=?", next.Revision, next.PermissionNote, next.UpdatedAt.Format(sqlTimeLayout), expected)
	}
	if err != nil {
		return FullerEvidenceSettings{}, err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO fuller_evidence_settings_revisions(id,revision,permission_note,actor_id,action,at,result) VALUES(1,?,?,?,?,?,?)", next.Revision, next.PermissionNote, actor, "update", next.UpdatedAt.Format(sqlTimeLayout), "success")
	if err != nil {
		return FullerEvidenceSettings{}, err
	}
	return next, tx.Commit()
}

func (s *Store) FullerEvidenceSettingsRevisions(ctx context.Context) ([]FullerEvidenceSettingsRevision, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT revision,permission_note,actor_id,action,at,result FROM fuller_evidence_settings_revisions WHERE id=1 ORDER BY revision DESC LIMIT 50")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := []FullerEvidenceSettingsRevision{}
	for rows.Next() {
		var value FullerEvidenceSettingsRevision
		var at string
		if err = rows.Scan(&value.Revision, &value.PermissionNote, &value.ActorID, &value.Action, &at, &value.Result); err != nil {
			return nil, err
		}
		value.At, err = time.Parse(sqlTimeLayout, at)
		if err != nil {
			return nil, err
		}
		value.UpdatedAt = value.At
		values = append(values, value)
	}
	return values, rows.Err()
}

func (s *Store) RecentSourceCaptureURLs(ctx context.Context, sourceID, ownerID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT articles.data FROM articles
JOIN source_reports ON source_reports.report_id=articles.id
WHERE source_reports.source_id=? AND articles.acquisition_scope=?
ORDER BY json_extract(articles.data,'$.published_at') DESC, articles.id LIMIT 20`, sourceID, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := []string{}
	for rows.Next() {
		var raw []byte
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		var report domain.Article
		if err = json.Unmarshal(raw, &report); err != nil {
			return nil, err
		}
		if captureURL := report.CaptureURL(); captureURL != "" {
			values = append(values, captureURL)
		}
	}
	return values, rows.Err()
}
