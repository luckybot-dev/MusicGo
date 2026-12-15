// Package store 提供 SQLite 持久化。使用 modernc.org/sqlite（纯 Go，无 cgo）。
// 房间状态与事件在同一个事务里写入，保证二者永不脱节。
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	_ "modernc.org/sqlite"
)

type Store struct {
	db *sql.DB
}

type User struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
}

type Token struct {
	ID        string    `json:"id"`
	UserID    string    `json:"user_id"`
	Hash      string    `json:"hash"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
}

type Identity struct {
	Provider   string `json:"provider"`
	ExternalID string `json:"external_id"`
}

const schema = `
CREATE TABLE IF NOT EXISTS users(
  id TEXT PRIMARY KEY, kind TEXT NOT NULL, name TEXT NOT NULL,
  created_at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS tokens(
  id TEXT PRIMARY KEY, user_id TEXT NOT NULL, hash TEXT NOT NULL UNIQUE,
  name TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL, revoked_at INTEGER);
CREATE TABLE IF NOT EXISTS identities(
  provider TEXT NOT NULL, external_id TEXT NOT NULL, user_id TEXT NOT NULL,
  PRIMARY KEY(provider, external_id));
CREATE TABLE IF NOT EXISTS rooms(
  id TEXT PRIMARY KEY, state TEXT NOT NULL, revision INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS events(
  room_id TEXT NOT NULL, revision INTEGER NOT NULL, type TEXT NOT NULL,
  payload TEXT NOT NULL, created_at INTEGER NOT NULL,
  PRIMARY KEY(room_id, revision));
CREATE TABLE IF NOT EXISTS idempotency(
  user_id TEXT NOT NULL, room_id TEXT NOT NULL, key TEXT NOT NULL,
  method TEXT NOT NULL, path TEXT NOT NULL,
  status INTEGER, response TEXT, created_at INTEGER NOT NULL,
  PRIMARY KEY(user_id, room_id, key));
CREATE TABLE IF NOT EXISTS api_cache(
  k TEXT PRIMARY KEY, v TEXT NOT NULL, expires_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS events_room ON events(room_id, revision);
`

// extraSchemas 允许子包注册附加建表语句（如飞书表），在 Open 时一并执行。
var extraSchemas []string

func registerExtraSchema(sql string) { extraSchemas = append(extraSchemas, sql) }

func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // SQLite 单写者；串行化避免 SQLITE_BUSY
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("init schema: %w", err)
	}
	for _, extra := range extraSchemas {
		if _, err := db.Exec(extra); err != nil {
			db.Close()
			return nil, fmt.Errorf("init extra schema: %w", err)
		}
	}
	st := &Store{db: db}
	st.migrateLarkChatsRev() // 存量库幂等补列（新库重复执行报错被忽略）
	return st, nil
}

func (s *Store) Close() error { return s.db.Close() }

// ---- 用户与令牌 ----

func (s *Store) CreateUser(ctx context.Context, u User) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO users(id,kind,name,created_at) VALUES(?,?,?,?)`,
		u.ID, u.Kind, u.Name, u.CreatedAt.UnixNano())
	return err
}

// UpdateUserName 更新用户显示名（机器人在取得真实名字后刷新兜底名）。
func (s *Store) UpdateUserName(ctx context.Context, id, name string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE users SET name=? WHERE id=?`, name, id)
	return err
}

// CorrectToHuman 把误建成 agent 的用户更正为 human；name 非空时一并改名（同一条语句，不会只改一半）。
// 持有过令牌的 agent 是管理员特意创建的 AI 账号（真人可用绑定码把飞书身份挂上去），不更正。
// 返回是否真的改了。
func (s *Store) CorrectToHuman(ctx context.Context, id, name string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE users SET kind=?, name=CASE WHEN ?='' THEN name ELSE ? END
		WHERE id=? AND kind=? AND NOT EXISTS (SELECT 1 FROM tokens WHERE tokens.user_id=users.id)`,
		domain.KindHuman, name, name, id, domain.KindAgent)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// DeleteUser 删除用户（并发建用户冲突时清理孤儿行用）。
func (s *Store) DeleteUser(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM users WHERE id=?`, id)
	return err
}

func (s *Store) GetUser(ctx context.Context, id string) (*User, error) {
	row := s.db.QueryRowContext(ctx, `SELECT id,kind,name,created_at FROM users WHERE id=?`, id)
	var u User
	var ns int64
	if err := row.Scan(&u.ID, &u.Kind, &u.Name, &ns); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	u.CreatedAt = time.Unix(0, ns).UTC()
	return &u, nil
}

func (s *Store) CreateToken(ctx context.Context, t Token) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO tokens(id,user_id,hash,name,created_at) VALUES(?,?,?,?,?)`,
		t.ID, t.UserID, t.Hash, t.Name, t.CreatedAt.UnixNano())
	return err
}

// UserByToken 按令牌原文哈希查用户；无效或已吊销返回 nil。
func (s *Store) UserByToken(ctx context.Context, token string) (*User, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT u.id,u.kind,u.name,u.created_at
		FROM tokens t JOIN users u ON u.id=t.user_id
		WHERE t.hash=? AND t.revoked_at IS NULL`,
		domain.HashToken(token))
	var u User
	var ns int64
	err := row.Scan(&u.ID, &u.Kind, &u.Name, &ns)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	u.CreatedAt = time.Unix(0, ns).UTC()
	return &u, nil
}

func (s *Store) RevokeToken(ctx context.Context, token string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE tokens SET revoked_at=? WHERE hash=? AND revoked_at IS NULL`,
		time.Now().UnixNano(), domain.HashToken(token))
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// ---- 外部身份 ----

func (s *Store) AddIdentity(ctx context.Context, userID, provider, externalID string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO identities(provider,external_id,user_id) VALUES(?,?,?)`,
		provider, externalID, userID)
	return err
}

func (s *Store) RemoveIdentity(ctx context.Context, userID, provider, externalID string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM identities WHERE provider=? AND external_id=? AND user_id=?`,
		provider, externalID, userID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (s *Store) ListIdentities(ctx context.Context, userID string) ([]Identity, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT provider,external_id FROM identities WHERE user_id=? ORDER BY provider,external_id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Identity
	for rows.Next() {
		var i Identity
		if err := rows.Scan(&i.Provider, &i.ExternalID); err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

// UserByIdentity 按外部身份反查用户（供以后的飞书接入使用）。
func (s *Store) UserByIdentity(ctx context.Context, provider, externalID string) (*User, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT u.id,u.kind,u.name,u.created_at
		FROM identities i JOIN users u ON u.id=i.user_id
		WHERE i.provider=? AND i.external_id=?`, provider, externalID)
	var u User
	var ns int64
	err := row.Scan(&u.ID, &u.Kind, &u.Name, &ns)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	u.CreatedAt = time.Unix(0, ns).UTC()
	return &u, nil
}

// ---- 房间与事件 ----

// SaveRoom 在一个事务里写房间状态与事件。
func (s *Store) SaveRoom(ctx context.Context, r *domain.Room, events []domain.Event) error {
	if len(events) == 0 {
		return nil
	}
	state, err := json.Marshal(r)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE rooms SET state=?, revision=? WHERE id=?`, state, r.Revision, r.ID); err != nil {
		return err
	}
	for _, ev := range events {
		payload, err := json.Marshal(ev.Payload)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO events(room_id,revision,type,payload,created_at) VALUES(?,?,?,?,?)`,
			r.ID, ev.Revision, ev.Type, payload, ev.At.UnixNano()); err != nil {
			return err
		}
	}
	if endReason, ended := endedTrackEventReason(events); ended && len(r.History) > 0 {
		item := r.History[0]
		if err := insertPlayHistoryTx(ctx, tx, r.ID, item, resolveHistoryRequesterName(r, item.RequestedBy), endReason); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) CreateRoom(ctx context.Context, r *domain.Room, ev domain.Event) error {
	state, err := json.Marshal(r)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(ev.Payload)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO rooms(id,state,revision) VALUES(?,?,?)`, r.ID, state, r.Revision); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO events(room_id,revision,type,payload,created_at) VALUES(?,?,?,?,?)`,
		r.ID, ev.Revision, ev.Type, payload, ev.At.UnixNano()); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) LoadRoom(ctx context.Context, id string) (*domain.Room, error) {
	var state string
	err := s.db.QueryRowContext(ctx, `SELECT state FROM rooms WHERE id=?`, id).Scan(&state)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var r domain.Room
	if err := json.Unmarshal([]byte(state), &r); err != nil {
		return nil, err
	}
	return &r, nil
}

func (s *Store) AllRooms(ctx context.Context) ([]*domain.Room, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT state FROM rooms ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*domain.Room
	for rows.Next() {
		var state string
		if err := rows.Scan(&state); err != nil {
			return nil, err
		}
		var r domain.Room
		if err := json.Unmarshal([]byte(state), &r); err != nil {
			return nil, err
		}
		out = append(out, &r)
	}
	return out, rows.Err()
}

func (s *Store) RoomExists(ctx context.Context, id string) (bool, error) {
	var one int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM rooms WHERE id=?`, id).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return err == nil, err
}

// SaveRoomState 仅持久化房间状态（不写事件）——用于重启时以 users 表对齐成员名。
func (s *Store) SaveRoomState(ctx context.Context, r *domain.Room) error {
	state, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE rooms SET state=?, revision=? WHERE id=?`, state, r.Revision, r.ID)
	return err
}

// SaveRoomStateAndPurgeEvents 在同一事务内持久化启动清洗后的房间状态，并删除 <= purgeUpToRev 的历史事件。
// 配合递增后的 r.Revision（不写事件行，保留连续性断口），使携带旧 last_revision 重连的 WebSocket
// 客户端强制回退完整快照且无法重放被清理的历史违规事件，同时不向飞书补发通知。
func (s *Store) SaveRoomStateAndPurgeEvents(ctx context.Context, r *domain.Room, purgeUpToRev int64) error {
	state, err := json.Marshal(r)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE rooms SET state=?, revision=? WHERE id=?`, state, r.Revision, r.ID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM events WHERE room_id=? AND revision<=?`, r.ID, purgeUpToRev); err != nil {
		return err
	}
	return tx.Commit()
}

// AllUserNames 返回 userID→name 全表（重启时对齐房间成员名用）。
func (s *Store) AllUserNames(ctx context.Context) (map[string]string, error) {
	rows, err := s.db.Query(`SELECT id, name FROM users`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		out[id] = name
	}
	return out, rows.Err()
}

// AllUserKinds 返回 userID→kind 全表（重启时对齐房间成员身份用）。
func (s *Store) AllUserKinds(ctx context.Context) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, kind FROM users`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, kind string
		if err := rows.Scan(&id, &kind); err != nil {
			return nil, err
		}
		out[id] = kind
	}
	return out, rows.Err()
}

// EventsAfter 取 revision > after 的事件（升序，最多 limit 条）。
func (s *Store) EventsAfter(ctx context.Context, roomID string, after int64, limit int) ([]domain.Event, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT revision,type,payload,created_at FROM events WHERE room_id=? AND revision>? ORDER BY revision LIMIT ?`,
		roomID, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Event
	for rows.Next() {
		var ev domain.Event
		var payload string
		var ns int64
		if err := rows.Scan(&ev.Revision, &ev.Type, &payload, &ns); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(payload), &ev.Payload); err != nil {
			return nil, err
		}
		ev.At = time.Unix(0, ns).UTC()
		out = append(out, ev)
	}
	return out, rows.Err()
}

// Get/Put 让 *Store 直接实现 source.Cache（结构化接口，供音源缓存 API 响应）。
func (s *Store) Get(ctx context.Context, key string, into any) (bool, error) {
	return s.GetCache(ctx, key, into)
}

func (s *Store) Put(ctx context.Context, key string, val any, ttl time.Duration) error {
	return s.PutCache(ctx, key, val, ttl)
}

// OldestEventRev 返回该房间保留的最老事件 revision；没有事件时返回 false。
func (s *Store) OldestEventRev(ctx context.Context, roomID string) (int64, bool, error) {
	var rev int64
	err := s.db.QueryRowContext(ctx, `SELECT MIN(revision) FROM events WHERE room_id=?`, roomID).Scan(&rev)
	if err != nil {
		return 0, false, err
	}
	if rev == 0 {
		return 0, false, nil
	}
	return rev, true, nil
}

// PruneEvents 只保留每个房间最近 keep 条事件（避免无限增长）。
func (s *Store) PruneEvents(ctx context.Context, keep int) error {
	if keep <= 0 {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `
		DELETE FROM events WHERE rowid IN (
		  SELECT e.rowid FROM events e JOIN rooms r ON r.id=e.room_id
		  WHERE e.revision <= r.revision - ?)`, int64(keep))
	return err
}

// ---- 幂等 ----

// IdempotencyClaim 尝试抢占幂等键。返回：
//
//	claimed=true  抢占成功，调用方处理请求后用 SaveIdempotencyResponse 写回响应；
//	replay        键已有完成响应，直接重放；
//	inProgress    键被并发请求占用。
type IdemStatus int

const (
	IdemClaimed IdemStatus = iota
	IdemReplay
	IdemInProgress
)

type IdemRecord struct {
	Status   int
	Response []byte
}

func (s *Store) IdempotencyClaim(ctx context.Context, userID, roomID, key, method, path string, now time.Time) (IdemStatus, *IdemRecord, error) {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO idempotency(user_id,room_id,key,method,path,created_at)
		 VALUES(?,?,?,?,?,?)`,
		userID, roomID, key, method, path, now.UnixNano())
	if err == nil {
		n, _ := res.RowsAffected()
		if n > 0 {
			return IdemClaimed, nil, nil
		}
	}
	// 唯一约束冲突或未插入成功：读取已有记录
	row := s.db.QueryRowContext(ctx, `SELECT status,response FROM idempotency WHERE user_id=? AND room_id=? AND key=?`,
		userID, roomID, key)
	var status sql.NullInt64
	var resp sql.NullString
	if err := row.Scan(&status, &resp); err != nil {
		return 0, nil, err
	}
	if !status.Valid || !resp.Valid {
		return IdemInProgress, nil, nil
	}
	return IdemReplay, &IdemRecord{Status: int(status.Int64), Response: []byte(resp.String)}, nil
}

func (s *Store) SaveIdempotencyResponse(ctx context.Context, userID, roomID, key string, status int, response []byte) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE idempotency SET status=?, response=? WHERE user_id=? AND room_id=? AND key=?`,
		status, response, userID, roomID, key)
	return err
}

// DeleteIdempotencyClaim 释放一个尚在处理中/未写回的幂等占位（失败请求不缓存，允许同键重试）。
func (s *Store) DeleteIdempotencyClaim(ctx context.Context, userID, roomID, key string) error {
	_, err := s.db.ExecContext(ctx,
		`DELETE FROM idempotency WHERE user_id=? AND room_id=? AND key=?`,
		userID, roomID, key)
	return err
}

// PruneIdempotency 清理 24 小时前的幂等记录。
func (s *Store) PruneIdempotency(ctx context.Context, ttl time.Duration) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM idempotency WHERE created_at < ?`, time.Now().Add(-ttl).UnixNano())
	return err
}

// ---- 音源 API 缓存（不超过 30 天）----

func (s *Store) GetCache(ctx context.Context, key string, into any) (bool, error) {
	var v string
	var exp int64
	err := s.db.QueryRowContext(ctx, `SELECT v,expires_at FROM api_cache WHERE k=?`, key).Scan(&v, &exp)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if time.Now().UnixNano() >= exp {
		return false, nil // 过期
	}
	if err := json.Unmarshal([]byte(v), into); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Store) PutCache(ctx context.Context, key string, val any, ttl time.Duration) error {
	v, err := json.Marshal(val)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO api_cache(k,v,expires_at) VALUES(?,?,?)
		 ON CONFLICT(k) DO UPDATE SET v=excluded.v, expires_at=excluded.expires_at`,
		key, v, time.Now().Add(ttl).UnixNano())
	return err
}
