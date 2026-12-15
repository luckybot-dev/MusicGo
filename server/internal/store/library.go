package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	"github.com/luckybot-dev/MusicGo/server/internal/lyrics"
)

const (
	PlaylistKindFavorites = "favorites"
	PlaylistKindCustom    = "custom"

	DefaultFavoritesName = "我喜欢的歌"

	MaxCustomPlaylistsPerUser = 50
	MaxPlaylistItems          = 2000
	MaxFavoritesItems         = 5000
	PlaylistPositionStep      = 1024
)

var (
	ErrPlaylistNotFound           = errors.New("playlist not found")
	ErrPlaylistLimitExceeded      = errors.New("custom playlist limit exceeded")
	ErrPlaylistItemsLimitExceeded = errors.New("playlist items limit exceeded")
	ErrFavoritesImmutable         = errors.New("favorites playlist cannot be modified or deleted")
)

const librarySchema = `
CREATE TABLE IF NOT EXISTS playlists (
  id          TEXT PRIMARY KEY,
  user_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name        TEXT NOT NULL,
  kind        TEXT NOT NULL CHECK (kind IN ('favorites', 'custom')),
  description TEXT NOT NULL DEFAULT '',
  created_at  INTEGER NOT NULL,
  updated_at  INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS playlists_user_updated
  ON playlists(user_id, updated_at DESC);
CREATE UNIQUE INDEX IF NOT EXISTS playlists_user_favorites_uniq
  ON playlists(user_id) WHERE kind = 'favorites';

CREATE TABLE IF NOT EXISTS playlist_items (
  id                TEXT PRIMARY KEY,
  playlist_id       TEXT NOT NULL REFERENCES playlists(id) ON DELETE CASCADE,
  position          INTEGER NOT NULL,
  source            TEXT NOT NULL,
  source_id         TEXT NOT NULL,
  title             TEXT NOT NULL,
  artist            TEXT NOT NULL DEFAULT '',
  duration_sec      REAL,
  cover_url         TEXT NOT NULL DEFAULT '',
  url               TEXT NOT NULL DEFAULT '',
  clean_query       TEXT NOT NULL DEFAULT '',
  room_id           TEXT NOT NULL DEFAULT '',
  room_name         TEXT NOT NULL DEFAULT '',
  requested_by_name TEXT NOT NULL DEFAULT '',
  added_at          INTEGER NOT NULL,
  UNIQUE(playlist_id, source, source_id)
);
CREATE INDEX IF NOT EXISTS playlist_items_order
  ON playlist_items(playlist_id, position DESC, added_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS playlist_items_lookup
  ON playlist_items(playlist_id, source, source_id);
`

func init() { registerExtraSchema(librarySchema) }

type Playlist struct {
	ID          string    `json:"id"`
	UserID      string    `json:"-"`
	Name        string    `json:"name"`
	Kind        string    `json:"kind"`
	Description string    `json:"description"`
	ItemCount   int       `json:"item_count"`
	CoverURLs   []string  `json:"cover_urls"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type PlaylistItem struct {
	ID              string    `json:"id"`
	PlaylistID      string    `json:"-"`
	Position        int64     `json:"-"`
	Source          string    `json:"source"`
	SourceID        string    `json:"source_id"`
	Title           string    `json:"title"`
	Artist          string    `json:"artist"`
	DurationSec     *float64  `json:"duration_sec"`
	CoverURL        string    `json:"cover_url"`
	URL             string    `json:"url"`
	CleanQuery      string    `json:"clean_query"`
	RoomID          string    `json:"room_id"`
	RoomName        string    `json:"room_name"`
	RequestedByName string    `json:"requested_by_name"`
	AddedAt         time.Time `json:"added_at"`
}

func (it PlaylistItem) Track() domain.Track {
	return domain.Track{
		Source:      it.Source,
		SourceID:    it.SourceID,
		Title:       it.Title,
		Artist:      it.Artist,
		DurationSec: it.DurationSec,
		CoverURL:    it.CoverURL,
		URL:         it.URL,
	}
}

type PlaylistItemInput struct {
	Track           domain.Track
	CleanQuery      string
	RoomID          string
	RoomName        string
	RequestedByName string
}

type AddPlaylistItemsResult struct {
	Added   int
	Skipped int
	Items   []PlaylistItem
}

func ensureFavoritesTx(ctx context.Context, tx *sql.Tx, userID string, now time.Time) (*Playlist, error) {
	pl, err := getFavoritesTx(ctx, tx, userID)
	if err != nil {
		return nil, err
	}
	if pl != nil {
		return pl, nil
	}
	nowNs := now.UTC().UnixNano()
	id := domain.NewID("pl_")
	_, err = tx.ExecContext(ctx, `
		INSERT INTO playlists(id, user_id, name, kind, description, created_at, updated_at)
		VALUES(?,?,?,?,?,?,?)
		ON CONFLICT(user_id) WHERE kind = 'favorites' DO NOTHING`,
		id, userID, DefaultFavoritesName, PlaylistKindFavorites, "", nowNs, nowNs)
	if err != nil {
		return nil, err
	}
	return getFavoritesTx(ctx, tx, userID)
}

func getFavoritesTx(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, userID string) (*Playlist, error) {
	row := q.QueryRowContext(ctx, `
		SELECT p.id, p.user_id, p.name, p.kind, p.description, p.created_at, p.updated_at,
		       COALESCE((SELECT COUNT(*) FROM playlist_items pi WHERE pi.playlist_id = p.id), 0)
		FROM playlists p
		WHERE p.user_id=? AND p.kind='favorites'`, userID)
	var pl Playlist
	var createdNs, updatedNs int64
	if err := row.Scan(&pl.ID, &pl.UserID, &pl.Name, &pl.Kind, &pl.Description, &createdNs, &updatedNs, &pl.ItemCount); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	pl.CreatedAt = time.Unix(0, createdNs).UTC()
	pl.UpdatedAt = time.Unix(0, updatedNs).UTC()
	pl.CoverURLs = []string{}
	return &pl, nil
}

// EnsureFavoritesPlaylist lazily creates and returns the user's default favorites playlist.
func (s *Store) EnsureFavoritesPlaylist(ctx context.Context, userID string, now time.Time) (*Playlist, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	pl, err := ensureFavoritesTx(ctx, tx, userID, now)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return pl, nil
}

// GetFavoritesPlaylist returns the user's favorites playlist, or nil if not created yet.
func (s *Store) GetFavoritesPlaylist(ctx context.Context, userID string) (*Playlist, error) {
	return getFavoritesTx(ctx, s.db, userID)
}

func (s *Store) playlistCovers(ctx context.Context, playlistID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT cover_url FROM playlist_items
		WHERE playlist_id=? AND cover_url != ''
		ORDER BY position DESC, added_at DESC, id DESC
		LIMIT 4`, playlistID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	covers := make([]string, 0, 4)
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			return nil, err
		}
		covers = append(covers, u)
	}
	return covers, rows.Err()
}

// ListUserPlaylists returns all playlists owned by userID, with favorites first.
func (s *Store) ListUserPlaylists(ctx context.Context, userID string) ([]Playlist, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT p.id, p.user_id, p.name, p.kind, p.description, p.created_at, p.updated_at,
		       COALESCE((SELECT COUNT(*) FROM playlist_items pi WHERE pi.playlist_id = p.id), 0)
		FROM playlists p
		WHERE p.user_id=?
		ORDER BY (p.kind = 'favorites') DESC, p.updated_at DESC, p.created_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	var out []Playlist
	for rows.Next() {
		var pl Playlist
		var createdNs, updatedNs int64
		if err := rows.Scan(&pl.ID, &pl.UserID, &pl.Name, &pl.Kind, &pl.Description, &createdNs, &updatedNs, &pl.ItemCount); err != nil {
			rows.Close()
			return nil, err
		}
		pl.CreatedAt = time.Unix(0, createdNs).UTC()
		pl.UpdatedAt = time.Unix(0, updatedNs).UTC()
		pl.CoverURLs = []string{}
		out = append(out, pl)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	for i := range out {
		if out[i].ItemCount > 0 {
			covers, err := s.playlistCovers(ctx, out[i].ID)
			if err != nil {
				return nil, err
			}
			out[i].CoverURLs = covers
		}
	}
	return out, nil
}

// GetUserPlaylist returns a playlist owned by userID, or ErrPlaylistNotFound.
func (s *Store) GetUserPlaylist(ctx context.Context, userID, playlistID string) (*Playlist, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT p.id, p.user_id, p.name, p.kind, p.description, p.created_at, p.updated_at,
		       COALESCE((SELECT COUNT(*) FROM playlist_items pi WHERE pi.playlist_id = p.id), 0)
		FROM playlists p
		WHERE p.id=? AND p.user_id=?`, playlistID, userID)
	var pl Playlist
	var createdNs, updatedNs int64
	if err := row.Scan(&pl.ID, &pl.UserID, &pl.Name, &pl.Kind, &pl.Description, &createdNs, &updatedNs, &pl.ItemCount); err != nil {
		if err == sql.ErrNoRows {
			return nil, ErrPlaylistNotFound
		}
		return nil, err
	}
	pl.CreatedAt = time.Unix(0, createdNs).UTC()
	pl.UpdatedAt = time.Unix(0, updatedNs).UTC()
	pl.CoverURLs = []string{}
	if pl.ItemCount > 0 {
		covers, err := s.playlistCovers(ctx, pl.ID)
		if err != nil {
			return nil, err
		}
		pl.CoverURLs = covers
	}
	return &pl, nil
}

// CreateCustomPlaylist creates a new custom playlist for userID and optionally seeds it with items.
func (s *Store) CreateCustomPlaylist(ctx context.Context, userID, name, description string, items []PlaylistItemInput, now time.Time) (*Playlist, AddPlaylistItemsResult, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, AddPlaylistItemsResult{}, err
	}
	defer tx.Rollback()

	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM playlists WHERE user_id=? AND kind='custom'`, userID).Scan(&count); err != nil {
		return nil, AddPlaylistItemsResult{}, err
	}
	if count >= MaxCustomPlaylistsPerUser {
		return nil, AddPlaylistItemsResult{}, ErrPlaylistLimitExceeded
	}

	nowNs := now.UTC().UnixNano()
	pl := &Playlist{
		ID:          domain.NewID("pl_"),
		UserID:      userID,
		Name:        name,
		Kind:        PlaylistKindCustom,
		Description: description,
		CoverURLs:   []string{},
		CreatedAt:   time.Unix(0, nowNs).UTC(),
		UpdatedAt:   time.Unix(0, nowNs).UTC(),
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO playlists(id, user_id, name, kind, description, created_at, updated_at) VALUES(?,?,?,?,?,?,?)`,
		pl.ID, pl.UserID, pl.Name, pl.Kind, pl.Description, nowNs, nowNs); err != nil {
		return nil, AddPlaylistItemsResult{}, err
	}

	var addRes AddPlaylistItemsResult
	if len(items) > 0 {
		addRes, err = addPlaylistItemsTx(ctx, tx, pl.ID, MaxPlaylistItems, items, now)
		if err != nil {
			return nil, AddPlaylistItemsResult{}, err
		}
		pl.ItemCount = addRes.Added
	}

	if err := tx.Commit(); err != nil {
		return nil, AddPlaylistItemsResult{}, err
	}
	if pl.ItemCount > 0 {
		covers, err := s.playlistCovers(ctx, pl.ID)
		if err != nil {
			return nil, AddPlaylistItemsResult{}, err
		}
		pl.CoverURLs = covers
	}
	return pl, addRes, nil
}

// UpdateCustomPlaylist updates a custom playlist's name and/or description.
func (s *Store) UpdateCustomPlaylist(ctx context.Context, userID, playlistID string, name, description *string, now time.Time) (*Playlist, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var kind, curName, curDesc string
	err = tx.QueryRowContext(ctx, `SELECT kind, name, description FROM playlists WHERE id=? AND user_id=?`, playlistID, userID).Scan(&kind, &curName, &curDesc)
	if err == sql.ErrNoRows {
		return nil, ErrPlaylistNotFound
	}
	if err != nil {
		return nil, err
	}
	if kind == PlaylistKindFavorites {
		return nil, ErrFavoritesImmutable
	}
	newName := curName
	if name != nil {
		newName = *name
	}
	newDesc := curDesc
	if description != nil {
		newDesc = *description
	}
	if _, err := tx.ExecContext(ctx, `UPDATE playlists SET name=?, description=?, updated_at=? WHERE id=?`,
		newName, newDesc, now.UTC().UnixNano(), playlistID); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetUserPlaylist(ctx, userID, playlistID)
}

// DeleteCustomPlaylist deletes a custom playlist owned by userID.
func (s *Store) DeleteCustomPlaylist(ctx context.Context, userID, playlistID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var kind string
	err = tx.QueryRowContext(ctx, `SELECT kind FROM playlists WHERE id=? AND user_id=?`, playlistID, userID).Scan(&kind)
	if err == sql.ErrNoRows {
		return ErrPlaylistNotFound
	}
	if err != nil {
		return err
	}
	if kind == PlaylistKindFavorites {
		return ErrFavoritesImmutable
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM playlists WHERE id=? AND user_id=?`, playlistID, userID); err != nil {
		return err
	}
	return tx.Commit()
}

func scanPlaylistItem(s interface{ Scan(...any) error }) (PlaylistItem, error) {
	var it PlaylistItem
	var dur sql.NullFloat64
	var addedNs int64
	if err := s.Scan(
		&it.ID, &it.PlaylistID, &it.Position, &it.Source, &it.SourceID,
		&it.Title, &it.Artist, &dur, &it.CoverURL, &it.URL, &it.CleanQuery,
		&it.RoomID, &it.RoomName, &it.RequestedByName, &addedNs,
	); err != nil {
		return PlaylistItem{}, err
	}
	if dur.Valid {
		v := dur.Float64
		it.DurationSec = &v
	}
	it.AddedAt = time.Unix(0, addedNs).UTC()
	return it, nil
}

const playlistItemSelectCols = `id, playlist_id, position, source, source_id, title, artist, duration_sec, cover_url, url, clean_query, room_id, room_name, requested_by_name, added_at`

func addPlaylistItemsTx(ctx context.Context, tx *sql.Tx, playlistID string, maxItems int, inputs []PlaylistItemInput, now time.Time) (AddPlaylistItemsResult, error) {
	var currentCount int
	var maxPos int64
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*), COALESCE(MAX(position), 0) FROM playlist_items WHERE playlist_id=?`, playlistID,
	).Scan(&currentCount, &maxPos); err != nil {
		return AddPlaylistItemsResult{}, err
	}

	res := AddPlaylistItemsResult{
		Items: make([]PlaylistItem, 0, len(inputs)),
	}
	baseNs := now.UTC().UnixNano()
	nextPos := maxPos

	for i, in := range inputs {
		existing, err := scanPlaylistItem(tx.QueryRowContext(ctx,
			`SELECT `+playlistItemSelectCols+` FROM playlist_items WHERE playlist_id=? AND source=? AND source_id=?`,
			playlistID, in.Track.Source, in.Track.SourceID))
		if err == nil {
			res.Skipped++
			res.Items = append(res.Items, existing)
			continue
		}
		if err != sql.ErrNoRows {
			return AddPlaylistItemsResult{}, err
		}

		if currentCount >= maxItems {
			return AddPlaylistItemsResult{}, ErrPlaylistItemsLimitExceeded
		}

		nextPos += PlaylistPositionStep
		cq := strings.TrimSpace(in.CleanQuery)
		if cq == "" {
			cq = lyrics.BuildCleanQuery(in.Track.Title, in.Track.Artist)
		}
		addedNs := baseNs + int64(i)
		it := PlaylistItem{
			ID:              domain.NewID("pli_"),
			PlaylistID:      playlistID,
			Position:        nextPos,
			Source:          in.Track.Source,
			SourceID:        in.Track.SourceID,
			Title:           in.Track.Title,
			Artist:          in.Track.Artist,
			DurationSec:     in.Track.DurationSec,
			CoverURL:        in.Track.CoverURL,
			URL:             in.Track.URL,
			CleanQuery:      cq,
			RoomID:          in.RoomID,
			RoomName:        in.RoomName,
			RequestedByName: in.RequestedByName,
			AddedAt:         time.Unix(0, addedNs).UTC(),
		}
		var dur any
		if it.DurationSec != nil {
			dur = *it.DurationSec
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO playlist_items(
				id, playlist_id, position, source, source_id, title, artist,
				duration_sec, cover_url, url, clean_query, room_id, room_name,
				requested_by_name, added_at
			) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			it.ID, it.PlaylistID, it.Position, it.Source, it.SourceID,
			it.Title, it.Artist, dur, it.CoverURL, it.URL, it.CleanQuery,
			it.RoomID, it.RoomName, it.RequestedByName, addedNs,
		); err != nil {
			return AddPlaylistItemsResult{}, err
		}
		currentCount++
		res.Added++
		res.Items = append(res.Items, it)
	}

	if res.Added > 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE playlists SET updated_at=? WHERE id=?`, now.UTC().UnixNano(), playlistID); err != nil {
			return AddPlaylistItemsResult{}, err
		}
	}
	return res, nil
}

// AddPlaylistItems adds items to a playlist owned by userID, skipping duplicates idempotently.
func (s *Store) AddPlaylistItems(ctx context.Context, userID, playlistID string, inputs []PlaylistItemInput, now time.Time) (AddPlaylistItemsResult, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return AddPlaylistItemsResult{}, err
	}
	defer tx.Rollback()

	var kind string
	err = tx.QueryRowContext(ctx, `SELECT kind FROM playlists WHERE id=? AND user_id=?`, playlistID, userID).Scan(&kind)
	if err == sql.ErrNoRows {
		return AddPlaylistItemsResult{}, ErrPlaylistNotFound
	}
	if err != nil {
		return AddPlaylistItemsResult{}, err
	}
	maxItems := MaxPlaylistItems
	if kind == PlaylistKindFavorites {
		maxItems = MaxFavoritesItems
	}
	res, err := addPlaylistItemsTx(ctx, tx, playlistID, maxItems, inputs, now)
	if err != nil {
		return AddPlaylistItemsResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return AddPlaylistItemsResult{}, err
	}
	return res, nil
}

// AddFavorite adds a track to the user's favorites playlist (creating it lazily if needed).
func (s *Store) AddFavorite(ctx context.Context, userID string, in PlaylistItemInput, now time.Time) (bool, PlaylistItem, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, PlaylistItem{}, err
	}
	defer tx.Rollback()

	pl, err := ensureFavoritesTx(ctx, tx, userID, now)
	if err != nil {
		return false, PlaylistItem{}, err
	}
	res, err := addPlaylistItemsTx(ctx, tx, pl.ID, MaxFavoritesItems, []PlaylistItemInput{in}, now)
	if err != nil {
		return false, PlaylistItem{}, err
	}
	if err := tx.Commit(); err != nil {
		return false, PlaylistItem{}, err
	}
	return res.Added > 0, res.Items[0], nil
}

// RemovePlaylistItemByID removes an item from a playlist owned by userID.
func (s *Store) RemovePlaylistItemByID(ctx context.Context, userID, playlistID, itemID string, now time.Time) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	var ownerCheck int
	err = tx.QueryRowContext(ctx, `SELECT 1 FROM playlists WHERE id=? AND user_id=?`, playlistID, userID).Scan(&ownerCheck)
	if err == sql.ErrNoRows {
		return false, ErrPlaylistNotFound
	}
	if err != nil {
		return false, err
	}

	res, err := tx.ExecContext(ctx, `DELETE FROM playlist_items WHERE id=? AND playlist_id=?`, itemID, playlistID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE playlists SET updated_at=? WHERE id=?`, now.UTC().UnixNano(), playlistID); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return n > 0, nil
}

// RemoveFavoriteByTrack idempotently removes a track from the user's favorites playlist.
func (s *Store) RemoveFavoriteByTrack(ctx context.Context, userID, source, sourceID string, now time.Time) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	pl, err := getFavoritesTx(ctx, tx, userID)
	if err != nil {
		return false, err
	}
	if pl == nil {
		return false, nil
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM playlist_items WHERE playlist_id=? AND source=? AND source_id=?`,
		pl.ID, source, sourceID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE playlists SET updated_at=? WHERE id=?`, now.UTC().UnixNano(), pl.ID); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return n > 0, nil
}

func EncodePlaylistCursor(it PlaylistItem) string {
	return fmt.Sprintf("%d:%d:%s", it.Position, it.AddedAt.UnixNano(), it.ID)
}

func decodePlaylistCursor(cursor string) (pos int64, addedNs int64, id string, ok bool) {
	if cursor == "" {
		return 0, 0, "", false
	}
	parts := strings.SplitN(cursor, ":", 3)
	if len(parts) != 3 {
		return 0, 0, "", false
	}
	p, err1 := strconv.ParseInt(parts[0], 10, 64)
	a, err2 := strconv.ParseInt(parts[1], 10, 64)
	if err1 != nil || err2 != nil || parts[2] == "" {
		return 0, 0, "", false
	}
	return p, a, parts[2], true
}

func escapeLike(q string) string {
	q = strings.ReplaceAll(q, `\`, `\\`)
	q = strings.ReplaceAll(q, `%`, `\%`)
	q = strings.ReplaceAll(q, `_`, `\_`)
	return q
}

// ListPlaylistItems returns items ordered newest-added first with optional search query and keyset cursor.
func (s *Store) ListPlaylistItems(ctx context.Context, playlistID, query, cursor string, limit int) ([]PlaylistItem, string, error) {
	if limit <= 0 {
		limit = 50
	}
	where := []string{"playlist_id=?"}
	args := []any{playlistID}

	if q := strings.TrimSpace(query); q != "" {
		pat := "%" + escapeLike(strings.ToLower(q)) + "%"
		where = append(where, `(LOWER(title) LIKE ? ESCAPE '\' OR LOWER(artist) LIKE ? ESCAPE '\' OR LOWER(room_name) LIKE ? ESCAPE '\')`)
		args = append(args, pat, pat, pat)
	}
	if pos, addedNs, id, ok := decodePlaylistCursor(cursor); ok {
		where = append(where, `(position < ? OR (position = ? AND added_at < ?) OR (position = ? AND added_at = ? AND id < ?))`)
		args = append(args, pos, pos, addedNs, pos, addedNs, id)
	}
	args = append(args, limit+1)

	rows, err := s.db.QueryContext(ctx,
		`SELECT `+playlistItemSelectCols+` FROM playlist_items WHERE `+strings.Join(where, " AND ")+` ORDER BY position DESC, added_at DESC, id DESC LIMIT ?`,
		args...)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()

	items := make([]PlaylistItem, 0, limit)
	for rows.Next() {
		it, err := scanPlaylistItem(rows)
		if err != nil {
			return nil, "", err
		}
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}

	var nextCursor string
	if len(items) > limit {
		items = items[:limit]
		nextCursor = EncodePlaylistCursor(items[len(items)-1])
	}
	return items, nextCursor, nil
}

// TrackRef identifies a track by source and source_id.
type TrackRef struct {
	Source   string `json:"source"`
	SourceID string `json:"source_id"`
}

// CheckFavoritedTracks returns keys ("source:source_id") that are currently in userID's favorites.
func (s *Store) CheckFavoritedTracks(ctx context.Context, userID string, refs []TrackRef) ([]string, error) {
	if len(refs) == 0 {
		return []string{}, nil
	}
	pl, err := getFavoritesTx(ctx, s.db, userID)
	if err != nil || pl == nil {
		return []string{}, err
	}

	found := make(map[string]struct{})
	const chunkSize = 100
	for start := 0; start < len(refs); start += chunkSize {
		end := start + chunkSize
		if end > len(refs) {
			end = len(refs)
		}
		chunk := refs[start:end]
		conds := make([]string, 0, len(chunk))
		args := make([]any, 0, 1+len(chunk)*2)
		args = append(args, pl.ID)
		for _, ref := range chunk {
			if ref.Source == "" || ref.SourceID == "" {
				continue
			}
			conds = append(conds, "(source=? AND source_id=?)")
			args = append(args, ref.Source, ref.SourceID)
		}
		if len(conds) == 0 {
			continue
		}
		rows, err := s.db.QueryContext(ctx,
			`SELECT source, source_id FROM playlist_items WHERE playlist_id=? AND (`+strings.Join(conds, " OR ")+`)`,
			args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var src, srcID string
			if err := rows.Scan(&src, &srcID); err != nil {
				rows.Close()
				return nil, err
			}
			found[src+":"+srcID] = struct{}{}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}

	out := make([]string, 0, len(found))
	for _, ref := range refs {
		key := ref.Source + ":" + ref.SourceID
		if _, ok := found[key]; ok {
			out = append(out, key)
			delete(found, key)
		}
	}
	return out, nil
}
