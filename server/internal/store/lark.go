package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// ---- 飞书接入表（幂等迁移，不影响已有数据）----

const larkSchema = `
CREATE TABLE IF NOT EXISTS lark_bind_codes(
  code_hash TEXT PRIMARY KEY,
  room_id TEXT NOT NULL,
  created_by TEXT NOT NULL,
  expires_at INTEGER NOT NULL,
  used_at INTEGER);
CREATE TABLE IF NOT EXISTS lark_chats(
  chat_id TEXT PRIMARY KEY,
  room_id TEXT NOT NULL,
  card_message_id TEXT NOT NULL DEFAULT '',
  last_notified_rev INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS lark_chats_room ON lark_chats(room_id);
CREATE TABLE IF NOT EXISTS lark_events(
  event_key TEXT PRIMARY KEY,
  created_at INTEGER NOT NULL);
`

func init() { registerExtraSchema(larkSchema) }

// LarkChat 是群与房间的活跃绑定（含正在播放卡片 message_id）。
type LarkChat struct {
	ChatID          string    `json:"chat_id"`
	RoomID          string    `json:"room_id"`
	CardMessageID   string    `json:"card_message_id"`
	LastNotifiedRev int64     `json:"last_notified_rev"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// migrateLarkChatsRev 对存量库幂等补列（SQLite 的 CREATE IF NOT EXISTS 不会给旧表加列）。
func (s *Store) migrateLarkChatsRev() {
	s.db.Exec(`ALTER TABLE lark_chats ADD COLUMN last_notified_rev INTEGER NOT NULL DEFAULT 0`)
}

// ---- 一次性绑定码 ----

// CreateBindCode 存绑定码哈希（10 分钟有效，一次性消费）。
func (s *Store) CreateBindCode(ctx context.Context, codeHash, roomID, createdBy string, expiresAt time.Time) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO lark_bind_codes(code_hash, room_id, created_by, expires_at) VALUES(?,?,?,?)`,
		codeHash, roomID, createdBy, expiresAt.UnixNano())
	return err
}

// ConsumeBindCode 原子消费绑定码：未过期且未使用才算成功。
func (s *Store) ConsumeBindCode(ctx context.Context, codeHash string, now time.Time) (roomID, createdBy string, ok bool, err error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE lark_bind_codes SET used_at=? WHERE code_hash=? AND used_at IS NULL AND expires_at>?`,
		now.UnixNano(), codeHash, now.UnixNano())
	if err != nil {
		return "", "", false, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return "", "", false, nil
	}
	var room, owner string
	var exp int64
	err = s.db.QueryRowContext(ctx,
		`SELECT room_id, created_by, expires_at FROM lark_bind_codes WHERE code_hash=?`, codeHash).
		Scan(&room, &owner, &exp)
	if err != nil {
		return "", "", false, err
	}
	return room, owner, true, nil
}

// ---- 群-房间绑定与活跃卡片 ----

func (s *Store) SetLarkChat(ctx context.Context, chatID, roomID, cardMessageID string) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO lark_chats(chat_id, room_id, card_message_id, updated_at) VALUES(?,?,?,?)
		ON CONFLICT(chat_id) DO UPDATE SET room_id=excluded.room_id,
		  card_message_id=CASE WHEN excluded.card_message_id='' THEN lark_chats.card_message_id ELSE excluded.card_message_id END,
		  updated_at=excluded.updated_at`,
		chatID, roomID, cardMessageID, time.Now().UnixNano())
	return err
}

func (s *Store) GetLarkChat(ctx context.Context, chatID string) (*LarkChat, error) {
	var c LarkChat
	var ns int64
	err := s.db.QueryRowContext(ctx,
		`SELECT chat_id, room_id, card_message_id, IFNULL(last_notified_rev,0), updated_at FROM lark_chats WHERE chat_id=?`, chatID).
		Scan(&c.ChatID, &c.RoomID, &c.CardMessageID, &c.LastNotifiedRev, &ns)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	c.UpdatedAt = time.Unix(0, ns).UTC()
	return &c, nil
}

func (s *Store) ListLarkChatsForRoom(ctx context.Context, roomID string) ([]LarkChat, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT chat_id, room_id, card_message_id, IFNULL(last_notified_rev,0), updated_at FROM lark_chats WHERE room_id=?`, roomID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LarkChat
	for rows.Next() {
		var c LarkChat
		var ns int64
		if err := rows.Scan(&c.ChatID, &c.RoomID, &c.CardMessageID, &c.LastNotifiedRev, &ns); err != nil {
			return nil, err
		}
		c.UpdatedAt = time.Unix(0, ns).UTC()
		out = append(out, c)
	}
	return out, rows.Err()
}

// ListLarkChatRoomIDs 返回所有已绑定群对应的房间 ID（去重，用于重启恢复同步器）。
func (s *Store) ListLarkChatRoomIDs(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT room_id FROM lark_chats`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// UpdateLarkCardMessage 记录（或清空）某群的活跃卡片 message_id。
func (s *Store) UpdateLarkCardMessage(ctx context.Context, chatID, messageID string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE lark_chats SET card_message_id=?, updated_at=? WHERE chat_id=?`,
		messageID, time.Now().UnixNano(), chatID)
	return err
}

// UpdateLarkNotifiedRev 前移某群的通知游标（发送成功/绑定初始化/重启恢复时）。
func (s *Store) UpdateLarkNotifiedRev(ctx context.Context, chatID string, rev int64) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE lark_chats SET last_notified_rev=MAX(IFNULL(last_notified_rev,0),?), updated_at=? WHERE chat_id=?`,
		rev, time.Now().UnixNano(), chatID)
	return err
}

// DeleteLarkChat 解绑群。
func (s *Store) DeleteLarkChat(ctx context.Context, chatID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM lark_chats WHERE chat_id=?`, chatID)
	return err
}

// ---- 事件去重 ----

// ClaimLarkEvent 原子占位：首次见到该事件键返回 true，重复返回 false。
func (s *Store) ClaimLarkEvent(ctx context.Context, eventKey string, now time.Time) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO lark_events(event_key, created_at) VALUES(?,?)`, eventKey, now.UnixNano())
	if err != nil {
		// 主键冲突 = 重复投递
		if strings.Contains(err.Error(), "UNIQUE") || strings.Contains(err.Error(), "constraint") {
			return false, nil
		}
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// PruneLarkEvents 清理过期去重记录（默认保留 24h）。
func (s *Store) PruneLarkEvents(ctx context.Context, ttl time.Duration) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM lark_events WHERE created_at < ?`,
		time.Now().Add(-ttl).UnixNano())
	return err
}

// DeleteStaleIdempotencyClaims 清理卡死的幂等占位：
// status 仍为 NULL 且 created_at 超过 inFlightTTL 的行必为进程崩溃残留（R2）。
func (s *Store) DeleteStaleIdempotencyClaims(ctx context.Context, inFlightTTL time.Duration) error {
	_, err := s.db.ExecContext(ctx,
		`DELETE FROM idempotency WHERE status IS NULL AND created_at < ?`,
		time.Now().Add(-inFlightTTL).UnixNano())
	return err
}

var _ = errors.New
var _ = json.Marshal
