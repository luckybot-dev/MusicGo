package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	"github.com/luckybot-dev/MusicGo/server/internal/server"
	"github.com/luckybot-dev/MusicGo/server/internal/source"
	fakesrc "github.com/luckybot-dev/MusicGo/server/internal/source/fake"
	youtubesrc "github.com/luckybot-dev/MusicGo/server/internal/source/youtube"
	"github.com/luckybot-dev/MusicGo/server/internal/store"
)

// ---- 测试环境 ----

type testEnv struct {
	t      *testing.T
	srv    *httptest.Server
	st     *store.Store
	rt     *server.Runtime
	dbPath string
	reg    *source.Registry
	tokens map[string]string // name → token
	users  map[string]*store.User
}

func newEnv(t *testing.T) *testEnv {
	t.Helper()
	return newEnvAt(t, filepath.Join(t.TempDir(), "e2e.db"), 2000, 512)
}

func newEnvAt(t *testing.T, dbPath string, eventKeep, pruneEvery int, sourceURL ...string) *testEnv {
	t.Helper()
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	reg := source.NewRegistry()
	reg.Register(fakesrc.New())
	reg.Register(youtubesrc.New("", "", nil, st)) // 测试强制空 key：无密钥路径不依赖环境变量、不访问外网
	logger := newTestLogger(t)
	srcURL := ""
	if len(sourceURL) > 0 {
		srcURL = sourceURL[0]
	}
	rt, err := server.New(server.Config{DBPath: dbPath, EventKeep: eventKeep, PruneEvery: pruneEvery, SourceURL: srcURL}, st, domain.RealClock{}, reg, logger)
	if err != nil {
		t.Fatal(err)
	}
	app := New(rt, st, reg, domain.RealClock{}, logger, 10, nil)
	srv := httptest.NewServer(app.Routes())
	t.Cleanup(srv.Close)
	env := &testEnv{t: t, srv: srv, st: st, rt: rt, dbPath: dbPath, reg: reg, tokens: map[string]string{}, users: map[string]*store.User{}}
	t.Cleanup(func() { env.rt.Close(); env.srv.Close() })
	return env
}

// restart 模拟服务重启：关闭运行时，用同一个数据库重建。
func (e *testEnv) restart() {
	e.rt.Close()
	st, err := store.Open(e.dbPath)
	if err != nil {
		e.t.Fatal(err)
	}
	reg := source.NewRegistry()
	reg.Register(fakesrc.New())
	reg.Register(youtubesrc.New("", "", nil, st))
	logger := newTestLogger(e.t)
	rt, err := server.New(server.Config{DBPath: e.dbPath, EventKeep: 2000}, st, domain.RealClock{}, reg, logger)
	if err != nil {
		e.t.Fatal(err)
	}
	e.srv.Close()
	e.st = st
	e.rt = rt
	app := New(rt, st, reg, domain.RealClock{}, logger, 10, nil)
	e.srv = httptest.NewServer(app.Routes())
}

func (e *testEnv) newUser(name, kind string) string {
	e.t.Helper()
	u := store.User{ID: domain.NewID("u_"), Kind: kind, Name: name, CreatedAt: time.Now().UTC()}
	if err := e.st.CreateUser(context.Background(), u); err != nil {
		e.t.Fatal(err)
	}
	tok := domain.NewToken()
	if err := e.st.CreateToken(context.Background(), store.Token{ID: domain.NewID("tk_"), UserID: u.ID, Hash: domain.HashToken(tok), Name: "test", CreatedAt: time.Now().UTC()}); err != nil {
		e.t.Fatal(err)
	}
	e.tokens[name] = tok
	e.users[name] = &u
	return tok
}

// api 极薄客户端。
type testClient struct {
	t     *testing.T
	env   *testEnv
	token string
}

func (c *testClient) base() string { return c.env.srv.URL }

func (e *testEnv) client(name string) *testClient {
	return &testClient{t: e.t, env: e, token: e.tokens[name]}
}

func (c *testClient) do(method, path string, body any) (int, map[string]any, string) {
	c.t.Helper()
	var rd *strings.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = strings.NewReader(string(b))
	} else {
		rd = strings.NewReader("")
	}
	req, _ := httpNewRequest(method, c.base()+"/v1"+path, rd)
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := httpDefaultClient().Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw := readAllString(resp.Body)
	var out map[string]any
	json.Unmarshal([]byte(raw), &out)
	return resp.StatusCode, out, raw
}

func (c *testClient) createRoom(name string) (string, string) {
	c.t.Helper()
	code, out, _ := c.do("POST", "/rooms", map[string]any{"name": name})
	if code != 201 {
		c.t.Fatalf("create room: %d %s", code, out)
	}
	room := out["room"].(map[string]any)
	return room["id"].(string), room["invite_code"].(string)
}

func (c *testClient) join(roomID, code string) int {
	c.t.Helper()
	code_, _, _ := c.do("POST", "/rooms/"+roomID+"/join", map[string]any{"invite_code": code})
	return code_
}

func (c *testClient) enqueue(roomID, url string, extra map[string]any) (int, map[string]any, string) {
	c.t.Helper()
	body := map[string]any{"url": url}
	for k, v := range extra {
		body[k] = v
	}
	return c.do("POST", "/rooms/"+roomID+"/queue", body)
}

func (c *testClient) playback(roomID string) map[string]any {
	c.t.Helper()
	_, out, _ := c.do("GET", "/rooms/"+roomID+"/playback", nil)
	return out["playback"].(map[string]any)
}

func (c *testClient) snapshot(roomID string) map[string]any {
	c.t.Helper()
	_, out, _ := c.do("GET", "/rooms/"+roomID, nil)
	return out["room"].(map[string]any)
}

// wsClient 测试用 WebSocket 客户端。
type wsClient struct {
	t    *testing.T
	conn *websocket.Conn
	msgs chan map[string]any
	rev  int64
}

func (e *testEnv) ws(name, roomID string, lastRevision int64) *wsClient {
	e.t.Helper()
	wsURL := strings.Replace(e.srv.URL, "http://", "ws://", 1) +
		"/v1/rooms/" + roomID + "/ws?token=" + e.tokens[name]
	if lastRevision >= 0 {
		wsURL += "&last_revision=" + fmt.Sprint(lastRevision)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		e.t.Fatalf("ws dial: %v", err)
	}
	c := &wsClient{t: e.t, conn: conn, msgs: make(chan map[string]any, 128)}
	go func() {
		defer close(c.msgs)
		for {
			_, data, err := conn.Read(context.Background())
			if err != nil {
				return
			}
			var m map[string]any
			if json.Unmarshal(data, &m) == nil {
				c.msgs <- m
			}
		}
	}()
	return c
}

// wait 等待满足条件的第一条消息。
func (c *wsClient) wait(timeout time.Duration, match func(map[string]any) bool) map[string]any {
	c.t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case m, ok := <-c.msgs:
			if !ok {
				c.t.Fatal("ws 连接已关闭")
			}
			if match == nil || match(m) {
				if r, ok := m["revision"].(float64); ok {
					c.rev = int64(r)
				}
				return m
			}
			if r, ok := m["revision"].(float64); ok {
				c.rev = int64(r)
			}
		case <-deadline:
			c.t.Fatal("等待 WS 消息超时")
		}
	}
}

func (c *wsClient) close() { c.conn.CloseNow() }

func firstEventOfType(m map[string]any, typ string) bool {
	if m["type"] != "event" {
		return false
	}
	p, _ := m["payload"].(map[string]any)
	return p != nil && p["type"] == typ
}

// ---- 端到端：基本流程 + 两个 WS 客户端一致的 revision 与播放状态 ----

func TestE2E_BasicFlowAndConsistentRevisions(t *testing.T) {
	e := newEnv(t)
	e.newUser("alice", domain.KindHuman)
	e.newUser("bob", domain.KindHuman)

	alice := e.client("alice")
	roomID, code := alice.createRoom("测试房")

	// 未加入者不可见快照
	if sc, _, _ := e.client("bob").do("GET", "/rooms/"+roomID, nil); sc != 403 {
		t.Fatalf("非成员应 403，得到 %d", sc)
	}
	if e.client("bob").join(roomID, code) != 200 {
		t.Fatal("bob 应能加入")
	}

	// 两个 WebSocket 客户端
	wsA := e.ws("alice", roomID, -1)
	defer wsA.close()
	wsB := e.ws("bob", roomID, -1)
	defer wsB.close()
	wsA.wait(3*time.Second, func(m map[string]any) bool { return m["type"] == "snapshot" })
	wsB.wait(3*time.Second, func(m map[string]any) bool { return m["type"] == "snapshot" })

	// bob 点歌 → 立即开播
	sc, out, _ := e.client("bob").enqueue(roomID, "fake://track/t1?duration=120", nil)
	if sc != 200 {
		t.Fatalf("点歌失败: %d %v", sc, out)
	}
	entry := out["entry"].(map[string]any)
	entryID, _ := entry["id"].(string)

	// 两个客户端都收到 track_enqueued + playback_started，revision 一致
	revA := wsA.wait(3*time.Second, func(m map[string]any) bool { return firstEventOfType(m, "track_enqueued") })["revision"].(float64)
	revB := wsB.wait(3*time.Second, func(m map[string]any) bool { return firstEventOfType(m, "track_enqueued") })["revision"].(float64)
	if revA != revB {
		t.Fatalf("两个客户端 revision 不一致: %v vs %v", revA, revB)
	}
	startA := wsA.wait(3*time.Second, func(m map[string]any) bool { return firstEventOfType(m, "playback_started") })
	startB := wsB.wait(3*time.Second, func(m map[string]any) bool { return firstEventOfType(m, "playback_started") })
	if startA["revision"] != startB["revision"] || startA["payload"].(map[string]any)["entry_id"] != entryID {
		t.Fatalf("播放状态事件不一致: %v vs %v", startA, startB)
	}

	// 快照里的播放状态一致，且 playback.entry 携带完整条目（曲目 + 点歌人）
	pbA := alice.playback(roomID)
	if pbA["entry_id"] != entryID || pbA["status"] != "playing" {
		t.Fatalf("播放状态错误: %v", pbA)
	}
	cur, _ := pbA["entry"].(map[string]any)
	if cur == nil || cur["requested_by"] != e.users["bob"].ID {
		t.Fatalf("playback.entry 应携带完整条目: %v", cur)
	}
	curTrack, _ := cur["track"].(map[string]any)
	if curTrack == nil || curTrack["source_id"] != "t1" {
		t.Fatalf("playback.entry.track 缺失: %v", curTrack)
	}
	// 进度在增长
	p1 := pbA["position_sec"].(float64)
	time.Sleep(120 * time.Millisecond)
	p2 := alice.playback(roomID)["position_sec"].(float64)
	if p2 <= p1 {
		t.Fatal("播放进度应增长")
	}
	// track 能力随条目返回（fake 支持 background_playback）
	track := entry["track"].(map[string]any)
	caps, _ := track["capabilities"].(map[string]any)
	if caps == nil || caps["background_playback"] != true {
		t.Fatalf("能力未随曲目返回: %v", track)
	}
}

// ---- 并发切歌只切一首 ----

func TestE2E_ConcurrentSkipOnlyOneAdvance(t *testing.T) {
	e := newEnv(t)
	e.newUser("alice", domain.KindHuman)
	e.newUser("bob", domain.KindHuman)
	alice := e.client("alice")
	roomID, code := alice.createRoom("并发测试")
	e.client("bob").join(roomID, code)

	sc, out, _ := alice.enqueue(roomID, "fake://track/s1?duration=600", nil)
	if sc != 200 {
		t.Fatal(sc)
	}
	cur1 := out["entry"].(map[string]any)["id"].(string)
	alice.enqueue(roomID, "fake://track/s2?duration=600", nil)

	// 8 个并发切歌请求（同一 entry_id，各自不同的幂等键）
	var wg sync.WaitGroup
	skipped := make(chan int, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c := e.client("alice")
			sc, _, _ := c.do("POST", "/rooms/"+roomID+"/playback/skip", map[string]any{"entry_id": cur1})
			skipped <- sc
		}()
	}
	wg.Wait()
	close(skipped)
	okCount := 0
	for sc := range skipped {
		if sc == 200 {
			okCount++
		} else if sc != 409 {
			t.Fatalf("并发切歌应返回 200 或 409，得到 %d", sc)
		}
	}
	if okCount != 1 {
		t.Fatalf("只应有一个切歌成功，得到 %d", okCount)
	}
	pb := alice.playback(roomID)
	if pb["entry_id"] == cur1 || pb["entry_id"] == "" {
		t.Fatalf("应切到下一首: %v", pb)
	}
	_, hist, _ := alice.do("GET", "/rooms/"+roomID+"/history", nil)
	items := hist["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("历史应只有 1 条（没有连切），得到 %d", len(items))
	}
}

// ---- 幂等重试 ----

func TestE2E_IdempotencyRetry(t *testing.T) {
	e := newEnv(t)
	e.newUser("alice", domain.KindHuman)
	alice := e.client("alice")
	roomID, _ := alice.createRoom("幂等测试")

	// 先占住当前播放，让幂等键对应的歌留在 pending 队列
	alice.enqueue(roomID, "fake://track/i0?duration=600", nil)
	// 带 Idempotency-Key 点歌，重试同一键 → 原样重放
	body := map[string]any{"url": "fake://track/i1?duration=600"}
	sc1, out1, raw1 := alice.doWithKey("POST", "/rooms/"+roomID+"/queue", body, "k-1")
	if sc1 != 200 {
		t.Fatalf("第一次: %d %v", sc1, raw1)
	}
	sc2, out2, raw2 := alice.doWithKey("POST", "/rooms/"+roomID+"/queue", body, "k-1")
	if sc2 != 200 {
		t.Fatalf("重试应 200: %d %v", sc2, raw2)
	}
	if !sameJSON(out1, out2) {
		t.Fatalf("重放响应应与原响应一致:\n%v\n%v", out1, out2)
	}
	// 队列里只有一首
	_, q, _ := alice.do("GET", "/rooms/"+roomID+"/queue", nil)
	if n := len(q["entries"].([]any)); n != 1 {
		t.Fatalf("重试不应重复点歌，队列 %d 条", n)
	}

	// 切歌幂等：第一次切掉，重试同一键重放同一响应（不会再切）
	pb := alice.playback(roomID)
	sc1, out1, _ = alice.doWithKey("POST", "/rooms/"+roomID+"/playback/skip", map[string]any{"entry_id": pb["entry_id"]}, "k-2")
	if sc1 != 200 || out1["skipped"] != true {
		t.Fatalf("切歌失败: %d %v", sc1, out1)
	}
	_, out2, _ = alice.doWithKey("POST", "/rooms/"+roomID+"/playback/skip", map[string]any{"entry_id": pb["entry_id"]}, "k-2")
	if out2["skipped"] != true {
		t.Fatalf("重放应返回原响应: %v", out2)
	}
	_, hist, _ := alice.do("GET", "/rooms/"+roomID+"/history", nil)
	if n := len(hist["items"].([]any)); n != 1 {
		t.Fatalf("重试切歌不应连切两首，历史 %d 条", n)
	}
}

// ---- 投票门槛（含 agent 票不计入）----

func TestE2E_VoteThreshold(t *testing.T) {
	e := newEnv(t)
	e.newUser("alice", domain.KindHuman)
	e.newUser("bob", domain.KindHuman)
	e.newUser("carol", domain.KindHuman)
	e.newUser("bot", domain.KindAgent)
	alice := e.client("alice")
	roomID, code := alice.createRoom("投票测试")
	for _, n := range []string{"bob", "carol", "bot"} {
		e.client(n).join(roomID, code)
	}
	sc, out, _ := alice.enqueue(roomID, "fake://track/v1?duration=600", nil)
	cur := out["entry"].(map[string]any)["id"].(string)
	alice.enqueue(roomID, "fake://track/v2?duration=600", nil)
	_ = sc

	// 3 个 human 在线 → 门槛 ceil(1.5)=2
	wsA := e.ws("alice", roomID, -1)
	defer wsA.close()
	wsB := e.ws("bob", roomID, -1)
	defer wsB.close()
	wsC := e.ws("carol", roomID, -1)
	defer wsC.close()
	for _, w := range []*wsClient{wsA, wsB, wsC} {
		w.wait(3*time.Second, func(m map[string]any) bool { return m["type"] == "snapshot" })
	}

	// bot（agent）投票：接受但不计
	sc, out, _ = e.client("bot").do("POST", "/rooms/"+roomID+"/playback/vote-skip", map[string]any{"entry_id": cur})
	if sc != 200 || out["counted"] != false {
		t.Fatalf("agent 票应不计: %d %v", sc, out)
	}
	// carol 投票：1/2 未达门槛
	sc, out, _ = e.client("carol").do("POST", "/rooms/"+roomID+"/playback/vote-skip", map[string]any{"entry_id": cur})
	if sc != 200 || out["skipped"] != false || out["count"] != float64(1) || out["threshold"] != float64(2) {
		t.Fatalf("第一票不应切歌: %d %v", sc, out)
	}
	// bob 投票：2/2 → 切歌
	sc, out, _ = e.client("bob").do("POST", "/rooms/"+roomID+"/playback/vote-skip", map[string]any{"entry_id": cur})
	if sc != 200 || out["skipped"] != true {
		t.Fatalf("第二票应切歌: %d %v", sc, out)
	}
	pb := alice.playback(roomID)
	if pb["entry_id"] == cur {
		t.Fatal("应已切到下一首")
	}
}

// ---- 无法播放 = 一张切歌票 ----

func TestE2E_UnplayableAsVote(t *testing.T) {
	e := newEnv(t)
	e.newUser("alice", domain.KindHuman)
	e.newUser("bob", domain.KindHuman)
	alice := e.client("alice")
	roomID, code := alice.createRoom("unplayable")
	e.client("bob").join(roomID, code)
	_, out, _ := alice.enqueue(roomID, "fake://track/u1?duration=600", nil)
	cur := out["entry"].(map[string]any)["id"].(string)

	wsA := e.ws("alice", roomID, -1)
	defer wsA.close()
	wsB := e.ws("bob", roomID, -1)
	defer wsB.close()
	wsA.wait(2*time.Second, func(m map[string]any) bool { return m["type"] == "snapshot" })
	wsB.wait(2*time.Second, func(m map[string]any) bool { return m["type"] == "snapshot" })
	// 在线 2 human → 门槛 1
	sc, out, _ := e.client("bob").do("POST", "/rooms/"+roomID+"/playback/unplayable", map[string]any{"entry_id": cur})
	if sc != 200 || out["skipped"] != true {
		t.Fatalf("unplayable 应按票切歌: %d %v", sc, out)
	}
	// 同人同条目重复上报 → 幂等（条目已切走 → stale_entry，但绝不连切）
	sc, _, _ = e.client("bob").do("POST", "/rooms/"+roomID+"/playback/unplayable", map[string]any{"entry_id": cur})
	if sc != 409 {
		t.Fatalf("重复上报应 409 stale_entry，得到 %d", sc)
	}
	_, hist, _ := alice.do("GET", "/rooms/"+roomID+"/history", nil)
	if n := len(hist["items"].([]any)); n != 1 {
		t.Fatalf("不应连切，历史 %d 条", n)
	}
}

// ---- 到点自动切歌 ----

func TestE2E_AutoAdvance(t *testing.T) {
	e := newEnv(t)
	e.newUser("alice", domain.KindHuman)
	alice := e.client("alice")
	roomID, _ := alice.createRoom("自动切歌")

	// 宽限设为 0，时长 1 秒
	zero := 0
	if sc, _, _ := alice.do("PATCH", "/rooms/"+roomID+"/settings", map[string]any{"auto_advance_grace_seconds": zero}); sc != 200 {
		t.Fatal("改设置失败")
	}
	alice.enqueue(roomID, "fake://track/a1?duration=1", nil)
	alice.enqueue(roomID, "fake://track/a2?duration=1", nil)
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		pb := alice.playback(roomID)
		if pb["entry_id"] != "" && pb["duration_sec"] == float64(1) && pb["position_sec"].(float64) > 1.0 {
			// a1 已到点
		}
		_, hist, _ := alice.do("GET", "/rooms/"+roomID+"/history", nil)
		if items, ok := hist["items"].([]any); ok && len(items) >= 1 {
			if pb2 := alice.playback(roomID); pb2["entry_id"] != "" {
				return // a2 已开播
			}
		}
		time.Sleep(150 * time.Millisecond)
	}
	t.Fatal("到点没有自动切歌")
}

// ---- 未知时长：completed 上报幂等 ----

func TestE2E_CompletedIdempotent(t *testing.T) {
	e := newEnv(t)
	e.newUser("alice", domain.KindHuman)
	e.newUser("bob", domain.KindHuman)
	alice := e.client("alice")
	roomID, code := alice.createRoom("completed")
	e.client("bob").join(roomID, code)
	alice.enqueue(roomID, "fake://track/c1", nil) // 无 duration
	alice.enqueue(roomID, "fake://track/c2", nil)
	cur := alice.playback(roomID)["entry_id"].(string)

	// 不带 Idempotency-Key 的重复上报：第一次切歌，第二次 stale_entry，绝不连切
	sc, _, _ := e.client("bob").do("POST", "/rooms/"+roomID+"/playback/completed", map[string]any{"entry_id": cur})
	if sc != 200 {
		t.Fatalf("上报播完应成功: %d", sc)
	}
	cur2 := alice.playback(roomID)["entry_id"].(string)
	sc, _, _ = e.client("bob").do("POST", "/rooms/"+roomID+"/playback/completed", map[string]any{"entry_id": cur})
	if sc != 409 {
		t.Fatalf("重复上报应 409 stale_entry: %d", sc)
	}
	if alice.playback(roomID)["entry_id"] != cur2 {
		t.Fatal("重复上报不得再切一首")
	}
	// 带 Idempotency-Key 的重试则原样重放
	sc, out1, _ := alice.doWithKey("POST", "/rooms/"+roomID+"/playback/completed", map[string]any{"entry_id": cur2}, "ck-1")
	if sc != 200 {
		t.Fatalf("带键上报: %d", sc)
	}
	sc, out2, _ := alice.doWithKey("POST", "/rooms/"+roomID+"/playback/completed", map[string]any{"entry_id": cur2}, "ck-1")
	if sc != 200 || !sameJSON(out1, out2) {
		t.Fatalf("带键重试应重放: %d %v %v", sc, out1, out2)
	}
	// 带键上报切掉了第二首 → 历史 2 条；重放不应再切第三首
	if n := len(alice.snapshot(roomID)["history"].([]any)); n != 2 {
		t.Fatalf("历史应 2 条（两次真实上报各切一首），得到 %d", n)
	}
	if pb := alice.playback(roomID); pb["entry_id"] != "" {
		t.Fatalf("队列已空，应 idle: %v", pb)
	}
}

// ---- 断线续传 ----

func TestE2E_ResumeFromRevision(t *testing.T) {
	e := newEnv(t)
	e.newUser("alice", domain.KindHuman)
	alice := e.client("alice")
	roomID, _ := alice.createRoom("续传")

	ws1 := e.ws("alice", roomID, -1)
	ws1.wait(3*time.Second, func(m map[string]any) bool { return m["type"] == "snapshot" })
	// 记录当时 revision
	rev := alice.snapshot(roomID)["revision"].(float64)

	// 断线后发生 3 次变更
	ws1.close()
	time.Sleep(100 * time.Millisecond) // 让 presence 事件落库
	alice.enqueue(roomID, "fake://track/r1?duration=600", nil)
	alice.enqueue(roomID, "fake://track/r2?duration=600", nil)
	alice.enqueue(roomID, "fake://track/r3?duration=600", nil)

	// 重连并从 rev 续传：应收到 rev 之后的全部事件（无 snapshot）
	ws2 := e.ws("alice", roomID, int64(rev))
	defer ws2.close()
	lastRev := int64(rev)
	resumed := false
	for !resumed {
		m := ws2.wait(3*time.Second, nil)
		if m["type"] == "snapshot" {
			t.Fatal("事件仍在保留范围内，不应发快照")
		}
		if m["type"] == "event" {
			r := int64(m["revision"].(float64))
			if r <= lastRev {
				t.Fatalf("收到重复 revision: %d ≤ %d", r, lastRev)
			}
			lastRev = r
		}
		if m["type"] == "resumed" {
			resumed = true
		}
	}
	if lastRev <= int64(rev) {
		t.Fatal("应重放到比 rev 新的事件")
	}

	// 之后实时事件继续
	alice.enqueue(roomID, "fake://track/r4?duration=600", nil)
	ev := ws2.wait(3*time.Second, func(m map[string]any) bool { return m["type"] == "event" })
	if int64(ev["revision"].(float64)) <= lastRev {
		t.Fatal("实时事件 revision 应继续递增")
	}
}

// 事件被清理后续不上 → 发快照。
func TestE2E_ResumeTooOldFallsBackToSnapshot(t *testing.T) {
	e := newEnvAt(t, filepath.Join(t.TempDir(), "prune.db"), 4, 512) // 只保留 4 条事件
	e.newUser("alice", domain.KindHuman)
	alice := e.client("alice")
	roomID, _ := alice.createRoom("清理")
	for i := 0; i < 12; i++ {
		alice.enqueue(roomID, "fake://track/p"+fmt.Sprint(i)+"?duration=600", nil)
	}
	// 手动触发清理
	if err := e.st.PruneEvents(context.Background(), 4); err != nil {
		t.Fatal(err)
	}
	ws := e.ws("alice", roomID, 1) // 从 revision 1 续传 → 事件已被清理
	defer ws.close()
	m := ws.wait(3*time.Second, func(m map[string]any) bool { return m["type"] == "snapshot" || m["type"] == "resumed" })
	if m["type"] != "snapshot" {
		t.Fatalf("事件被清理后应发快照，得到 %v", m["type"])
	}
}

// ---- 重启恢复 ----

func TestE2E_RestartRecovery(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "restart.db")
	e := newEnvAt(t, dbPath, 2000, 512)
	e.newUser("alice", domain.KindHuman)
	e.newUser("bob", domain.KindHuman)
	alice := e.client("alice")
	roomID, code := alice.createRoom("重启")
	e.client("bob").join(roomID, code)

	alice.enqueue(roomID, "fake://track/re1?duration=30", nil)
	alice.enqueue(roomID, "fake://track/re2?duration=30", nil)
	revBefore := alice.snapshot(roomID)["revision"].(float64)
	curBefore := alice.playback(roomID)["entry_id"].(string)

	time.Sleep(300 * time.Millisecond)
	e.restart()

	// 重启后：revision 一致、当前条目不变、进度继续增长
	snap := alice.snapshot(roomID)
	if snap["revision"] != revBefore {
		t.Fatalf("重启后 revision 应保持: %v vs %v", snap["revision"], revBefore)
	}
	pb := alice.playback(roomID)
	if pb["entry_id"] != curBefore {
		t.Fatalf("重启后当前条目应不变: %v vs %v", pb["entry_id"], curBefore)
	}
	p1 := pb["position_sec"].(float64)
	time.Sleep(200 * time.Millisecond)
	p2 := alice.playback(roomID)["position_sec"].(float64)
	if p2 <= p1 || p1 <= 0 {
		t.Fatalf("重启后进度应继续增长: %v → %v", p1, p2)
	}

	// 重启后自动切歌仍然工作（时长 30s：seek 到末尾附近，宽限 0 → 立即切）
	if sc, _, _ := alice.do("PATCH", "/rooms/"+roomID+"/settings", map[string]any{"auto_advance_grace_seconds": 0}); sc != 200 {
		t.Fatal("改设置失败")
	}
	alice.do("POST", "/rooms/"+roomID+"/playback/seek", map[string]any{"entry_id": curBefore, "position_sec": 29.5})
	deadline := time.Now().Add(3 * time.Second)
	advanced := false
	for time.Now().Before(deadline) {
		if alice.playback(roomID)["entry_id"] != curBefore {
			advanced = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !advanced {
		t.Fatal("重启后到点应自动切歌")
	}

	// 重启后 WebSocket 也能正常接入并续传
	ws := e.ws("bob", roomID, -1)
	defer ws.close()
	ws.wait(3*time.Second, func(m map[string]any) bool { return m["type"] == "snapshot" })
}

// ---- 音源：无密钥错误 + fake 搜索 ----

func TestE2E_YouTubeMissingKeyAndFakeSearch(t *testing.T) {
	e := newEnv(t) // 未设置 YOUTUBE_API_KEY
	e.newUser("alice", domain.KindHuman)
	alice := e.client("alice")

	// youtube 无密钥：明确错误，其余功能照常
	sc, out, _ := alice.do("POST", "/tracks/resolve", map[string]any{"url": "https://www.youtube.com/watch?v=dQw4w9WgXcQ"})
	if sc != 503 {
		t.Fatalf("无密钥应 503，得到 %d %v", sc, out)
	}
	eobj := out["error"].(map[string]any)
	if eobj["code"] != "youtube_api_key_missing" {
		t.Fatalf("错误码应为 youtube_api_key_missing: %v", eobj)
	}
	sc, out, _ = alice.do("GET", "/tracks/search?source=youtube&q=x", nil)
	if sc != 503 {
		t.Fatalf("搜索无密钥应 503，得到 %d", sc)
	}

	// fake 搜索照常
	sc, out, _ = alice.do("GET", "/tracks/search?source=fake&q=hello", nil)
	if sc != 200 {
		t.Fatalf("fake 搜索: %d %v", sc, out)
	}
	if tracks := out["tracks"].([]any); len(tracks) != 10 {
		t.Fatalf("fake 搜索应返回 10 条，得到 %d", len(tracks))
	}
}

// ---- 队列限制与重复点歌（HTTP 层）----

func TestE2E_QueueLimitsAndDuplicate(t *testing.T) {
	e := newEnv(t)
	e.newUser("alice", domain.KindHuman)
	e.newUser("bot", domain.KindAgent)
	alice := e.client("alice")
	bot := e.client("bot")
	roomID, code := alice.createRoom("限制")
	bot.join(roomID, code)

	// agent 上限 2（先用 alice 占住当前播放，不计入 pending）
	alice.enqueue(roomID, "fake://track/b0", nil)
	bot.enqueue(roomID, "fake://track/b1", nil)
	bot.enqueue(roomID, "fake://track/b2", nil)
	sc, out, _ := bot.enqueue(roomID, "fake://track/b3", nil)
	if sc != 422 || out["error"].(map[string]any)["code"] != "queue_limit_exceeded" {
		t.Fatalf("agent 第 3 首应被拒: %d %v", sc, out)
	}

	// 重复点歌返回已有条目
	sc, out, _ = bot.enqueue(roomID, "fake://track/b1", nil)
	if sc != 409 {
		t.Fatalf("重复点歌应 409: %d", sc)
	}
	errObj := out["error"].(map[string]any)
	if errObj["code"] != "duplicate_track" {
		t.Fatalf("错误码错误: %v", errObj)
	}
	details := errObj["details"].(map[string]any)
	if details["existing_entry"] == nil {
		t.Fatal("应返回已有条目")
	}

	// human owner 不受限
	for i := 0; i < 8; i++ {
		if sc, _, _ := alice.enqueue(roomID, "fake://track/h"+fmt.Sprint(i), nil); sc != 200 {
			t.Fatalf("owner 点歌被拒: %d", sc)
		}
	}
}

// agent 的 on_behalf_of 全链路：入队 → 快照/事件 → 历史（仅展示，不带来权限）。
func TestE2E_OnBehalfOfAndHistoryFields(t *testing.T) {
	e := newEnv(t)
	e.newUser("alice", domain.KindHuman)
	e.newUser("bot", domain.KindAgent)
	alice := e.client("alice")
	bot := e.client("bot")
	roomID, code := alice.createRoom("代点")
	bot.join(roomID, code)

	sc, out, _ := bot.enqueue(roomID, "fake://track/o1?duration=1", map[string]any{"on_behalf_of": e.users["alice"].ID})
	if sc != 200 {
		t.Fatalf("agent 点歌失败: %d %v", sc, out)
	}
	if entry := out["entry"].(map[string]any); entry["on_behalf_of"] != e.users["alice"].ID {
		t.Fatalf("on_behalf_of 应原样返回: %v", entry)
	}
	// 权限不受 on_behalf_of 影响：bot 仍是 member，不能撤回别人的歌；上面这首歌是 bot 自己的，
	// 这里验证 agent 上限与权限矩阵在 E2E 成立即可（详细矩阵在 domain 表格测试）。
	// 等自动切歌后看历史
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if n := len(alice.snapshot(roomID)["history"].([]any)); n >= 1 {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	_, hist, _ := alice.do("GET", "/rooms/"+roomID+"/history", nil)
	item := hist["items"].([]any)[0].(map[string]any)
	if item["on_behalf_of"] != e.users["alice"].ID {
		t.Fatalf("历史条目应带 on_behalf_of: %v", item)
	}
	if item["requested_by"] != e.users["bot"].ID {
		t.Fatalf("requested_by 应是 agent 自己: %v", item)
	}
}

// AGPL 13 —— /v1/about 与房间快照暴露源码地址（MUSICGO_URL；未配置为空）。
func TestSourceURLExposure(t *testing.T) {
	e := newEnvAt(t, filepath.Join(t.TempDir(), "src.db"), 2000, 512, "https://github.com/luckybot-dev/MusicGo/server")
	e.newUser("alice", domain.KindHuman)
	alice := e.client("alice")
	roomID, _ := alice.createRoom("src-room")

	// /v1/about
	code, out, _ := alice.do("GET", "/about", nil)
	if code != 200 {
		t.Fatalf("/about status %d", code)
	}
	if out["source_url"] != "https://github.com/luckybot-dev/MusicGo/server" || out["license"] != "AGPL-3.0" {
		t.Fatalf("about: %v", out)
	}

	// 快照带 source_url
	snap := alice.snapshot(roomID)
	if snap["source_url"] != "https://github.com/luckybot-dev/MusicGo/server" {
		t.Fatalf("snapshot source_url: %v", snap["source_url"])
	}

	// 未配置时为空（omitempty → 字段不出现）
	e2 := newEnv(t)
	e2.newUser("b", domain.KindHuman)
	b := e2.client("b")
	rid, _ := b.createRoom("nourl")
	snap2 := b.snapshot(rid)
	if _, present := snap2["source_url"]; present {
		t.Fatalf("未配置时 source_url 不应出现: %v", snap2["source_url"])
	}
	_, about2, _ := b.do("GET", "/about", nil)
	if about2["source_url"] != "" {
		t.Fatalf("about source_url 未配置应为空: %v", about2["source_url"])
	}
}
