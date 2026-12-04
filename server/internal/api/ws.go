package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/luckybot-dev/MusicGo/server/internal/server"
	"github.com/luckybot-dev/MusicGo/server/internal/store"
)

// wsMsg 是服务端发出的事件信封。
type wsMsg struct {
	Revision int64          `json:"revision"`
	Type     string         `json:"type"`
	Payload  map[string]any `json:"payload"`
}

func marshalEvent(rev int64, typ string, payload map[string]any) []byte {
	p := map[string]any{"type": typ}
	for k, v := range payload {
		p[k] = v
	}
	b, _ := json.Marshal(map[string]any{"type": "event", "revision": rev, "payload": p})
	return b
}

// wsWriter 线程安全地写 WS 消息。lastSent 与写入同锁串行化，
// 消除"检查水位→写→存水位"非原子导致的重复/乱序窗口（R5）。
type wsWriter struct {
	mu       sync.Mutex
	c        *websocket.Conn
	lastSent int64
}

func (w *wsWriter) write(b []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.writeLocked(b)
}

func (w *wsWriter) writeLocked(b []byte) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return w.c.Write(ctx, websocket.MessageText, b)
}

func (w *wsWriter) sendRaw(msg []byte, rev int64) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if rev <= w.lastSent {
		return nil // 已重放（或更早）的事件跳过，保证单调不重复
	}
	if err := w.writeLocked(msg); err != nil {
		return err
	}
	w.lastSent = rev
	return nil
}

// handleWS 处理 /v1/rooms/{room_id}/ws：
// 连接 → hello → snapshot 或续传事件 → 实时事件；连接本身即“在线收听”。
func (a *App) handleWS(w http.ResponseWriter, r *http.Request, u *store.User) {
	roomID := roomID(r)
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		// 本服务默认只监听 127.0.0.1；同机客户端来源不一，不校验 Origin
		InsecureSkipVerify: true,
	})
	if err != nil {
		return
	}
	defer c.CloseNow()

	att, err := a.rt.Attach(roomID, u.ID)
	if err != nil {
		c.Write(context.Background(), websocket.MessageText, mustJSON(map[string]any{
			"type": "error", "error": errObj(err),
		}))
		return
	}
	defer a.rt.Detach(roomID, att.Sub)

	writer := &wsWriter{c: c}
	// 初始去重水位：续传时从 lastRev 起步，否则从 attach 时刻起步
	lastRev := parseLastRevision(r)
	if lastRev >= 0 && lastRev <= att.Revision {
		writer.lastSent = lastRev
	} else {
		writer.lastSent = att.Revision
	}

	if err := writer.write(mustJSON(map[string]any{
		"type": "hello", "user_id": u.ID, "room_id": roomID, "revision": att.Revision,
	})); err != nil {
		return
	}

	// 初始同步：有 last_revision 则续传，否则发快照
	if err := a.replayOrSnapshot(writer, att, roomID, u, lastRev); err != nil {
		return
	}

	// 读循环（ping / sync）
	go a.wsReadLoop(writer, att, roomID, u)

	// 写循环：订阅事件 → 推给客户端；通道被 hub 关闭（慢客户端）时退出并断开
	for msg := range att.Sub.Events() {
		var m wsMsg
		if json.Unmarshal(msg, &m) != nil || m.Type != "event" {
			continue
		}
		if err := writer.sendRaw(msg, m.Revision); err != nil {
			return
		}
	}
}

func (a *App) wsReadLoop(w *wsWriter, att *server.Attachment, roomID string, u *store.User) {
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		_, data, err := w.c.Read(ctx)
		cancel()
		if err != nil {
			return
		}
		var m struct {
			Type         string `json:"type"`
			LastRevision int64  `json:"last_revision"`
		}
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		switch m.Type {
		case "ping":
			w.write(mustJSON(map[string]any{"type": "pong"}))
		case "sync":
			// 运行中 sync 与实时推送并发，重放会与推送重复；统一回完整快照
			a.sendSnapshot(w, roomID, u)
		}
	}
}

// replayOrSnapshot 从 lastRev 续传事件；续不上（事件被清理/revision 超前/窗口取满）发完整快照。
func (a *App) replayOrSnapshot(w *wsWriter, att *server.Attachment, roomID string, u *store.User, lastRev int64) error {
	if lastRev >= 0 && lastRev <= att.Revision {
		events, err := a.rt.Store().EventsAfter(context.Background(), roomID, lastRev, a.rt.EventKeep())
		if err != nil {
			return err
		}
		// 连续性检查：必须从 lastRev+1 开始且无缺口；取满 limit 说明可能还有更多事件未取到，
		// 静默丢弃会导致客户端状态分叉——一律回退快照
		contiguous := len(events) > 0 && len(events) < a.rt.EventKeep()
		want := lastRev + 1
		for _, ev := range events {
			if ev.Revision != want {
				contiguous = false
				break
			}
			want++
		}
		if contiguous {
			for _, ev := range events {
				if err := w.sendRaw(marshalEvent(ev.Revision, ev.Type, ev.Payload), ev.Revision); err != nil {
					return err
				}
			}
			to := lastRev
			if len(events) > 0 {
				to = events[len(events)-1].Revision
			}
			return w.write(mustJSON(map[string]any{
				"type": "resumed", "from_revision": lastRev, "to_revision": to,
			}))
		}
	}
	// 发完整快照
	return a.sendSnapshot(w, roomID, u)
}

func (a *App) sendSnapshot(w *wsWriter, roomID string, u *store.User) error {
	snap, err := a.roomSnapshot(u, roomID)
	if err != nil {
		return w.write(mustJSON(map[string]any{"type": "error", "error": errObj(err)}))
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.writeLocked(mustJSON(map[string]any{
		"type": "snapshot", "revision": snap.Revision, "state": snap,
	})); err != nil {
		return err
	}
	w.lastSent = snap.Revision
	return nil
}

func parseLastRevision(r *http.Request) int64 {
	s := r.URL.Query().Get("last_revision")
	if s == "" {
		return -1
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return -1
	}
	return n
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}
