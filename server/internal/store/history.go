package store

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
)

const MaxRoomPlayHistory = 5000

const historySchema = `
CREATE TABLE IF NOT EXISTS room_play_history (
  id                INTEGER PRIMARY KEY AUTOINCREMENT,
  room_id           TEXT NOT NULL,
  entry_id          TEXT NOT NULL,
  set_id            TEXT NOT NULL DEFAULT '',
  source            TEXT NOT NULL,
  source_id         TEXT NOT NULL,
  title             TEXT NOT NULL,
  artist            TEXT NOT NULL DEFAULT '',
  duration_sec      REAL,
  cover_url         TEXT NOT NULL DEFAULT '',
  url               TEXT NOT NULL DEFAULT '',
  requested_by      TEXT NOT NULL DEFAULT '',
  requested_by_name TEXT NOT NULL DEFAULT '',
  on_behalf_of      TEXT NOT NULL DEFAULT '',
  end_reason        TEXT NOT NULL DEFAULT '',
  started_at        INTEGER NOT NULL,
  ended_at          INTEGER NOT NULL,
  UNIQUE(room_id, entry_id)
);
CREATE INDEX IF NOT EXISTS room_play_history_room_time
  ON room_play_history(room_id, ended_at DESC, id DESC);
`

func init() { registerExtraSchema(historySchema) }

// PlayHistoryRecord represents a persisted track playback record in room_play_history.
type PlayHistoryRecord struct {
	ID              int64     `json:"id"`
	RoomID          string    `json:"room_id"`
	EntryID         string    `json:"entry_id"`
	SetID           string    `json:"set_id,omitempty"`
	Source          string    `json:"source"`
	SourceID        string    `json:"source_id"`
	Title           string    `json:"title"`
	Artist          string    `json:"artist"`
	DurationSec     *float64  `json:"duration_sec"`
	CoverURL        string    `json:"cover_url"`
	URL             string    `json:"url"`
	RequestedBy     string    `json:"requested_by"`
	RequestedByName string    `json:"requested_by_name"`
	OnBehalfOf      string    `json:"on_behalf_of,omitempty"`
	EndReason       string    `json:"end_reason,omitempty"`
	StartedAt       time.Time `json:"started_at"`
	EndedAt         time.Time `json:"ended_at"`
}

func (h PlayHistoryRecord) Track() domain.Track {
	return domain.Track{
		Source:      h.Source,
		SourceID:    h.SourceID,
		Title:       h.Title,
		Artist:      h.Artist,
		DurationSec: h.DurationSec,
		CoverURL:    h.CoverURL,
		URL:         h.URL,
	}
}

func insertPlayHistoryTx(ctx context.Context, tx *sql.Tx, roomID string, item domain.HistoryItem, requestedByName, endReason string) error {
	var dur any
	if item.Track.DurationSec != nil {
		dur = *item.Track.DurationSec
	}
	_, err := tx.ExecContext(ctx, `
		INSERT OR IGNORE INTO room_play_history(
			room_id, entry_id, set_id, source, source_id, title, artist,
			duration_sec, cover_url, url, requested_by, requested_by_name,
			on_behalf_of, end_reason, started_at, ended_at
		) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		roomID, item.EntryID, item.SetID, item.Track.Source, item.Track.SourceID,
		item.Track.Title, item.Track.Artist, dur, item.Track.CoverURL, item.Track.URL,
		item.RequestedBy, requestedByName, item.OnBehalfOf, endReason,
		item.StartedAt.UnixNano(), item.EndedAt.UnixNano(),
	)
	return err
}

func resolveHistoryRequesterName(r *domain.Room, userID string) string {
	if r != nil {
		if m := r.Member(userID); m != nil && m.Name != "" {
			return m.Name
		}
	}
	return userID
}

func endedTrackEventReason(events []domain.Event) (string, bool) {
	for _, ev := range events {
		switch ev.Type {
		case "playback_completed":
			return "completed", true
		case "playback_advanced", "playback_skipped":
			if reason, ok := ev.Payload["reason"].(string); ok && reason != "" {
				return reason, true
			}
			return ev.Type, true
		}
	}
	return "", false
}

// BackfillRoomHistory idempotently backfills existing r.History entries into room_play_history.
func (s *Store) BackfillRoomHistory(ctx context.Context, r *domain.Room) error {
	if r == nil || len(r.History) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, item := range r.History {
		if err := insertPlayHistoryTx(ctx, tx, r.ID, item, resolveHistoryRequesterName(r, item.RequestedBy), ""); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// PruneRoomPlayHistory keeps only the latest `keep` rows for roomID.
func (s *Store) PruneRoomPlayHistory(ctx context.Context, roomID string, keep int) error {
	if keep <= 0 {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `
		DELETE FROM room_play_history
		WHERE room_id=? AND id NOT IN (
			SELECT id FROM room_play_history WHERE room_id=? ORDER BY ended_at DESC, id DESC LIMIT ?
		)`, roomID, roomID, keep)
	return err
}

func scanPlayHistoryRows(rows *sql.Rows) ([]PlayHistoryRecord, error) {
	var out []PlayHistoryRecord
	for rows.Next() {
		var rec PlayHistoryRecord
		var dur sql.NullFloat64
		var startedNs, endedNs int64
		if err := rows.Scan(
			&rec.ID, &rec.RoomID, &rec.EntryID, &rec.SetID, &rec.Source, &rec.SourceID,
			&rec.Title, &rec.Artist, &dur, &rec.CoverURL, &rec.URL,
			&rec.RequestedBy, &rec.RequestedByName, &rec.OnBehalfOf, &rec.EndReason,
			&startedNs, &endedNs,
		); err != nil {
			return nil, err
		}
		if dur.Valid {
			v := dur.Float64
			rec.DurationSec = &v
		}
		rec.StartedAt = time.Unix(0, startedNs).UTC()
		rec.EndedAt = time.Unix(0, endedNs).UTC()
		out = append(out, rec)
	}
	return out, rows.Err()
}

const playHistorySelectCols = `id, room_id, entry_id, set_id, source, source_id, title, artist, duration_sec, cover_url, url, requested_by, requested_by_name, on_behalf_of, end_reason, started_at, ended_at`

// ListRoomPlayHistory returns up to `limit` records ordered newest-first (ended_at DESC, id DESC).
func (s *Store) ListRoomPlayHistory(ctx context.Context, roomID string, beforeEndedAt *time.Time, limit int) ([]PlayHistoryRecord, error) {
	if limit <= 0 {
		limit = 200
	}
	var rows *sql.Rows
	var err error
	if beforeEndedAt != nil {
		rows, err = s.db.QueryContext(ctx,
			`SELECT `+playHistorySelectCols+` FROM room_play_history WHERE room_id=? AND ended_at < ? ORDER BY ended_at DESC, id DESC LIMIT ?`,
			roomID, beforeEndedAt.UnixNano(), limit)
	} else {
		rows, err = s.db.QueryContext(ctx,
			`SELECT `+playHistorySelectCols+` FROM room_play_history WHERE room_id=? ORDER BY ended_at DESC, id DESC LIMIT ?`,
			roomID, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanPlayHistoryRows(rows)
}

// ListRoomPlayHistoryByEntryIDs fetches matching records in chronological (oldest-first) order.
func (s *Store) ListRoomPlayHistoryByEntryIDs(ctx context.Context, roomID string, entryIDs []string) ([]PlayHistoryRecord, error) {
	if len(entryIDs) == 0 {
		return nil, nil
	}
	placeholders := make([]string, len(entryIDs))
	args := make([]any, 0, len(entryIDs)+1)
	args = append(args, roomID)
	for i, id := range entryIDs {
		placeholders[i] = "?"
		args = append(args, id)
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+playHistorySelectCols+` FROM room_play_history WHERE room_id=? AND entry_id IN (`+strings.Join(placeholders, ",")+`) ORDER BY started_at ASC, id ASC`,
		args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanPlayHistoryRows(rows)
}

// ListRoomPlayHistoryRange fetches records within optional [from, to] time bounds, ordered newest-first.
func (s *Store) ListRoomPlayHistoryRange(ctx context.Context, roomID string, from, to *time.Time, limit int) ([]PlayHistoryRecord, error) {
	if limit <= 0 {
		limit = 500
	}
	var where []string
	args := []any{roomID}
	where = append(where, "room_id=?")
	if from != nil {
		where = append(where, "ended_at >= ?")
		args = append(args, from.UnixNano())
	}
	if to != nil {
		where = append(where, "ended_at <= ?")
		args = append(args, to.UnixNano())
	}
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+playHistorySelectCols+` FROM room_play_history WHERE `+strings.Join(where, " AND ")+` ORDER BY ended_at DESC, id DESC LIMIT ?`,
		args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanPlayHistoryRows(rows)
}

// GetRoomPlayHistoryByEntryID returns a single play history record by room_id and entry_id.
func (s *Store) GetRoomPlayHistoryByEntryID(ctx context.Context, roomID, entryID string) (*PlayHistoryRecord, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+playHistorySelectCols+` FROM room_play_history WHERE room_id=? AND entry_id=? LIMIT 1`,
		roomID, entryID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	recs, err := scanPlayHistoryRows(rows)
	if err != nil || len(recs) == 0 {
		return nil, err
	}
	return &recs[0], nil
}
