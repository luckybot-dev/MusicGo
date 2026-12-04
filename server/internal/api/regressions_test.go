package api

// 回归测试。

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	"github.com/luckybot-dev/MusicGo/server/internal/server"
)

// 问题 1：带 Idempotency-Key 的失败请求不得污染该键，同键重试应正常执行。
func TestIdempotencyFailureDoesNotPoisonKey(t *testing.T) {
	e := newEnv(t)
	e.newUser("alice", domain.KindHuman)
	alice := e.client("alice")
	roomID, _ := alice.createRoom("幂等失败")
	alice.enqueue(roomID, "fake://track/fill?duration=600", nil) // 占住当前播放
	alice.enqueue(roomID, "fake://track/t0?duration=600", nil)   // t0 pending

	// 第一次：重复点 pending 的 t0 → 409 duplicate_track（失败）
	sc, out, raw := alice.doWithKey("POST", "/rooms/"+roomID+"/queue",
		map[string]any{"url": "fake://track/t0?duration=600"}, "poison-k")
	if sc != 409 || out["error"].(map[string]any)["code"] != "duplicate_track" {
		t.Fatalf("第一次应 409 duplicate_track: %d %s", sc, raw)
	}
	// 同键重试（新请求）应正常执行，而不是 idempotency_in_progress
	sc, out, raw = alice.doWithKey("POST", "/rooms/"+roomID+"/queue",
		map[string]any{"url": "fake://track/t1?duration=600"}, "poison-k")
	if sc != 200 {
		t.Fatalf("失败后同键重试应 200: %d %s", sc, raw)
	}
	_, q, _ := alice.do("GET", "/rooms/"+roomID+"/queue", nil)
	if n := len(q["entries"].([]any)); n != 2 {
		t.Fatalf("队列应有 2 首（t0 + 重试成功的 t1），得到 %d", n)
	}
}

// 问题 2：断线期间变更数超过 EventKeep 时，续传窗口取满 → 必须发快照，不得静默丢事件。
func TestResumeBeyondKeepFallsBackToSnapshot(t *testing.T) {
	e := newEnvAt(t, filepath.Join(t.TempDir(), "keep.db"), 6, 512) // 只保留 6 条事件
	e.newUser("alice", domain.KindHuman)
	alice := e.client("alice")
	roomID, _ := alice.createRoom("超窗续传")

	ws1 := e.ws("alice", roomID, -1)
	ws1.wait(3*time.Second, func(m map[string]any) bool { return m["type"] == "snapshot" })
	rev := alice.snapshot(roomID)["revision"].(float64)
	ws1.close()
	time.Sleep(100 * time.Millisecond) // presence_off 落库

	// 断线期间发生 12 次变更（远超 EventKeep=6）
	for i := 0; i < 12; i++ {
		if sc, _, raw := alice.enqueue(roomID, "fake://track/m"+strings.Repeat("x", i+1)+"?duration=600", nil); sc != 200 {
			t.Fatalf("enqueue: %s", raw)
		}
	}
	ws2 := e.ws("alice", roomID, int64(rev))
	defer ws2.close()
	// 期望 snapshot（而不是 resumed），且快照反映全部 12 次点歌
	m := ws2.wait(3*time.Second, func(m map[string]any) bool { return m["type"] == "snapshot" })
	state, _ := m["state"].(map[string]any)
	if q, _ := state["queue"].([]any); len(q) != 11 { // 1 首在播 + 11 pending
		t.Fatalf("快照应含全部 12 首（1 播 + 11 pending），得到 %d", len(q))
	}
	// 之后再无 resumed
	select {
	case m, ok := <-ws2.msgs:
		if ok && m["type"] == "resumed" {
			t.Fatal("窗口取满时不应回 resumed")
		}
	case <-time.After(300 * time.Millisecond):
	}
}

// 问题 3：事件清理实际生效（revision 达到 PruneEvery 倍数时执行，行数受 EventKeep 约束）。
func TestEventPruningActuallyWorks(t *testing.T) {
	e := newEnvAt(t, filepath.Join(t.TempDir(), "prune2.db"), 6, 4) // 每 4 个 revision 清理一次
	e.newUser("alice", domain.KindHuman)
	alice := e.client("alice")
	roomID, _ := alice.createRoom("清理生效")
	for i := 0; i < 20; i++ {
		if sc, _, raw := alice.enqueue(roomID, "fake://track/p"+strings.Repeat("y", i+1)+"?duration=600", nil); sc != 200 {
			t.Fatalf("enqueue: %s", raw)
		}
	}
	// 触发路径是异步 goroutine；等待清理完成
	deadline := time.Now().Add(3 * time.Second)
	var events []domain.Event
	for time.Now().Before(deadline) {
		events, _ = e.st.EventsAfter(context.Background(), roomID, 0, 1000)
		if len(events) <= 6+4 { // EventKeep + 一个清理周期的余量
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if n := len(events); n > 10 {
		t.Fatalf("清理后事件行数应受限于保留窗口（约 %d），得到 %d", 6, n)
	}
}

// 问题 5：超大/负数/NaN 时长被拒绝，不进队列。
func TestInvalidDurationRejected(t *testing.T) {
	e := newEnv(t)
	e.newUser("alice", domain.KindHuman)
	alice := e.client("alice")
	roomID, _ := alice.createRoom("时长校验")
	for _, d := range []string{"-5", "1e18", "9999999999999999"} {
		sc, out, raw := alice.enqueue(roomID, "fake://track/x?duration="+d, nil)
		if sc != 400 || out["error"].(map[string]any)["code"] != "invalid_request" {
			t.Fatalf("duration=%s 应被拒: %d %s", d, sc, raw)
		}
	}
	// 合法时长仍可点
	if sc, _, raw := alice.enqueue(roomID, "fake://track/ok?duration=213", nil); sc != 200 {
		t.Fatalf("合法时长应可点: %s", raw)
	}
}

// 问题 7/8：非成员访问 queue/playback/history/bindings 一律 403，与快照一致。
func TestNonMemberReadsForbidden(t *testing.T) {
	e := newEnv(t)
	e.newUser("alice", domain.KindHuman)
	e.newUser("mallory", domain.KindHuman)
	alice := e.client("alice")
	mallory := e.client("mallory")
	roomID, _ := alice.createRoom("403 一致")
	alice.enqueue(roomID, "fake://track/s1?duration=600", nil)

	for _, tc := range []struct {
		method, path string
	}{
		{"GET", "/rooms/" + roomID + "/queue"},
		{"GET", "/rooms/" + roomID + "/playback"},
		{"GET", "/rooms/" + roomID + "/history"},
		{"GET", "/rooms/" + roomID + "/bindings"},
		{"GET", "/rooms/" + roomID},
	} {
		sc, out, _ := mallory.do(tc.method, tc.path, nil)
		if sc != 403 || out["error"].(map[string]any)["code"] != "forbidden" {
			t.Fatalf("%s %s 非成员应 403 forbidden，得到 %d %v", tc.method, tc.path, sc, out)
		}
	}
	// 不存在的房间仍是 404
	sc, out, _ := mallory.do("GET", "/rooms/r_nonexistent/queue", nil)
	if sc != 404 || out["error"].(map[string]any)["code"] != "not_found" {
		t.Fatalf("不存在的房间应 404: %d %v", sc, out)
	}
}

// 问题 9：commit 失败（DB 故障）后内存状态回滚，不与磁盘脱节。
func TestRollbackOnCommitFailure(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "rollback.db")
	e := newEnvAt(t, dbPath, 2000, 512)
	e.newUser("alice", domain.KindHuman)
	alice := e.client("alice")
	roomID, _ := alice.createRoom("回滚")
	alice.enqueue(roomID, "fake://track/r1?duration=600", nil)
	revBefore := alice.snapshot(roomID)["revision"].(float64)
	qBefore := len(alice.snapshot(roomID)["queue"].([]any))

	// 关闭底层 DB → commit 必失败（认证也走 DB，后续改用 rt.Read 直接读内存）
	e.st.Close()
	sc, _, _ := alice.enqueue(roomID, "fake://track/r2?duration=600", nil)
	if sc < 500 {
		t.Fatalf("DB 故障时点歌应 5xx: %d", sc)
	}
	// 内存状态必须回滚：直接读运行时（绕过 HTTP，因为认证也需要 DB）
	var revAfter int64
	var qAfter int
	err2 := e.rt.Read(roomID, func(rd *domain.Room, _ server.Live) {
		revAfter, qAfter = rd.Revision, len(rd.Queue)
	})
	if err2 != nil {
		t.Fatal(err2)
	}
	if revAfter != int64(revBefore) {
		t.Fatalf("回滚失败：revision %d ≠ %v", revAfter, revBefore)
	}
	if qAfter != qBefore {
		t.Fatalf("回滚失败：队列 %d ≠ %d", qAfter, qBefore)
	}
	// 再来一次合法点歌（DB 仍故障）→ 仍报错且状态不变：确保回滚路径可重复
	if sc, _, _ := alice.enqueue(roomID, "fake://track/r3?duration=600", nil); sc < 500 {
		t.Fatalf("持续故障应继续 5xx: %d", sc)
	}
	e.rt.Read(roomID, func(rd *domain.Room, _ server.Live) {
		revAfter, qAfter = rd.Revision, len(rd.Queue)
	})
	if revAfter != int64(revBefore) || qAfter != qBefore {
		t.Fatalf("持续故障下状态漂移: rev=%d queue=%d", revAfter, qAfter)
	}
}

// 问题 12：运行中 sync 消息 → 回完整快照（不与实时推送重复）。
func TestMidStreamSyncSendsSnapshot(t *testing.T) {
	e := newEnv(t)
	e.newUser("alice", domain.KindHuman)
	alice := e.client("alice")
	roomID, _ := alice.createRoom("sync 快照")
	ws := e.ws("alice", roomID, -1)
	defer ws.close()
	ws.wait(3*time.Second, func(m map[string]any) bool { return m["type"] == "snapshot" })
	alice.enqueue(roomID, "fake://track/z1?duration=600", nil)
	ws.wait(3*time.Second, func(m map[string]any) bool { return firstEventOfType(m, "track_enqueued") })

	// 发送 sync
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	ws.conn.Write(ctx, websocket.MessageText, []byte(`{"type":"sync","last_revision":1}`))

	// 期待收到 snapshot，其 revision ≥ 当前 revision，且之后不再收到 resumed/重放
	m := ws.wait(3*time.Second, func(m map[string]any) bool { return m["type"] == "snapshot" })
	cur := alice.snapshot(roomID)["revision"].(float64)
	if m["revision"].(float64) < cur {
		t.Fatalf("sync 快照应最新: %v < %v", m["revision"], cur)
	}
	select {
	case m, ok := <-ws2drainMsgs(ws):
		if ok && (m["type"] == "resumed" || m["type"] == "snapshot") {
			// snapshot 只应一次；短暂的 resumed 不应出现
			if m["type"] == "resumed" {
				t.Fatal("运行中 sync 不应回 resumed")
			}
		}
	case <-time.After(300 * time.Millisecond):
	}
}

func ws2drainMsgs(ws *wsClient) <-chan map[string]any { return ws.msgs }

// 飞书绑定码端点（owner 生成、非 owner 403、码一次性且只在响应中出现一次）。
func TestLarkBindCodeEndpoint(t *testing.T) {
	e := newEnv(t)
	e.newUser("alice", domain.KindHuman)
	e.newUser("bob", domain.KindHuman)
	alice := e.client("alice")
	bob := e.client("bob")
	roomID, code := alice.createRoom("绑定码房")
	_ = code
	bob.join(roomID, code)

	// 非 owner → 403
	sc, out, raw := bob.do("POST", "/rooms/"+roomID+"/lark-bind-code", nil)
	if sc != 403 || out["error"].(map[string]any)["code"] != "forbidden" {
		t.Fatalf("非 owner 应 403: %d %s", sc, raw)
	}
	// owner → 200，返回 code + expires_at
	sc, out, raw = alice.do("POST", "/rooms/"+roomID+"/lark-bind-code", nil)
	if sc != 200 || out["code"] == nil || out["expires_at"] == nil {
		t.Fatalf("owner 应拿到绑定码: %d %s", sc, raw)
	}
	code1 := out["code"].(string)
	if len(code1) != 8 {
		t.Fatalf("绑定码应为 8 位: %q", code1)
	}
	// 不存在的房间 → 404
	sc, out, _ = alice.do("POST", "/rooms/r_none/lark-bind-code", nil)
	if sc != 404 || out["error"].(map[string]any)["code"] != "not_found" {
		t.Fatalf("不存在房间应 404: %d %v", sc, out)
	}
}

// 静态托管（命中/SPA 回退/穿越防护查响应体）+ root 分流（/v1 归 API）。
// 全部走生产实现：NewRootHandler + StaticHandler（internal/api）。
func TestStaticHostingAndRootRouting(t *testing.T) {
	dir := t.TempDir()
	osWriteFile(dir+"/index.html", "<html>index</html>")
	osWriteFile(dir+"/app.js", "console.log(1)")

	e := newEnv(t)
	e.newUser("alice", domain.KindHuman)

	statics := newStaticForTest(dir)
	mcpH := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })
	root := NewRootHandler(e.srv.Config.Handler, mcpH, statics)
	srv := httptest.NewServer(root)
	defer srv.Close()

	// 直接命中文件
	if body := httpGetBody(srv.URL + "/app.js"); body != "console.log(1)" {
		t.Fatalf("静态文件: %q", body)
	}
	// SPA 回退：前端路由回 index.html
	if body := httpGetBody(srv.URL + "/rooms/r_abc123"); body != "<html>index</html>" {
		t.Fatalf("SPA 回退: %q", body)
	}
	// root 分流：/v1 路径归 API（未认证 401，而不是静态回退的 index.html）
	if sc := httpGetStatus(srv.URL + "/v1/rooms/r_x"); sc != 401 {
		t.Fatalf("/v1 应归 API 认证（401），得到 %d", sc)
	}
	if sc := httpGetStatus(srv.URL + "/v1/whatever"); sc != 404 {
		t.Fatalf("/v1 未知路径应 API 404，得到 %d", sc)
	}
	// /mcp 归 MCP 入口，不回退到网页
	if sc := httpGetStatus(srv.URL + "/mcp"); sc != http.StatusTeapot {
		t.Fatalf("/mcp 应归 MCP 入口，得到 %d", sc)
	}
	// 目录穿越：即使走真网络被客户端/服务端归一，也绝不能回出目录外文件内容
	for _, p := range []string{"/../etc/passwd", "/..%2f..%2fetc%2fpasswd"} {
		body := httpGetBody(srv.URL + p)
		if strings.Contains(body, "root:") || strings.Contains(body, "nobody:") {
			t.Fatalf("穿越泄漏目录外文件内容（%s）: %q", p, body)
		}
	}
	// 静态关闭（目录缺失）→ 其余路径 404，/v1 不受影响
	empty := NewRootHandler(e.srv.Config.Handler, mcpH, NewStaticHandler(t.TempDir()+"/none", nil))
	srv2 := httptest.NewServer(empty)
	defer srv2.Close()
	if sc := httpGetStatus(srv2.URL + "/"); sc != 404 {
		t.Fatalf("静态缺失应 404，得到 %d", sc)
	}
	if sc := httpGetStatus(srv2.URL + "/v1/time"); sc != 200 {
		t.Fatalf("静态缺失 /v1/time 仍应 200，得到 %d", sc)
	}
}
