package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	"github.com/luckybot-dev/MusicGo/server/internal/filter"
	"github.com/luckybot-dev/MusicGo/server/internal/lyrics"
	"github.com/luckybot-dev/MusicGo/server/internal/server"
	"github.com/luckybot-dev/MusicGo/server/internal/source"
	fakesrc "github.com/luckybot-dev/MusicGo/server/internal/source/fake"
	youtubesrc "github.com/luckybot-dev/MusicGo/server/internal/source/youtube"
	"github.com/luckybot-dev/MusicGo/server/internal/store"
)

func TestAPIContentFilter_AllEntries(t *testing.T) {
	ctx := context.Background()

	// 临时目录生成占位词表与放行表
	wordDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(wordDir, "placeholder.txt"), []byte("测试禁词甲\nblockedword1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	allowFile := filepath.Join(t.TempDir(), "allow.txt")
	if err := os.WriteFile(allowFile, []byte("测试禁词甲安全合集\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	chk, err := filter.LoadFromDir(wordDir, allowFile, newTestLogger(t))
	if err != nil {
		t.Fatalf("LoadFromDir: %v", err)
	}

	// 假 YouTube 上游，统计请求次数以验证搜索词命中时不发 YouTube 请求
	var ytSearchHits atomic.Int64
	ytSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search":
			ytSearchHits.Add(1)
			json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{
					{"id": map[string]any{"videoId": "yt_ok_1"}},
					{"id": map[string]any{"videoId": "yt_bad_1"}},
					{"id": map[string]any{"videoId": "yt_ok_2"}},
				},
			})
		case "/videos":
			ids := strings.Split(r.URL.Query().Get("id"), ",")
			items := make([]map[string]any, 0, len(ids))
			for _, id := range ids {
				title := "安全歌曲 " + id
				artist := "正常频道"
				if id == "yt_bad_1" {
					title = "現場版 測試禁詞甲 Live"
				}
				if id == "yt_allow_1" {
					title = "测试禁词甲安全合集"
				}
				items = append(items, map[string]any{
					"id": id,
					"snippet": map[string]any{
						"title":        title,
						"channelTitle": artist,
					},
					"contentDetails": map[string]any{"duration": "PT3M20S"},
					"status":         map[string]any{"embeddable": true},
				})
			}
			json.NewEncoder(w).Encode(map[string]any{"items": items})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ytSrv.Close()

	st, err := store.Open(filepath.Join(t.TempDir(), "filter.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	reg := source.NewRegistry()
	reg.SetFilter(chk)
	reg.Register(fakesrc.New())
	reg.Register(youtubesrc.New("dummy-test-key", ytSrv.URL, ytSrv.Client(), st))

	rt, err := server.New(server.Config{Filter: chk}, st, domain.RealClock{}, reg, newTestLogger(t))
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()

	app := New(rt, st, reg, domain.RealClock{}, newTestLogger(t), 100, nil)
	httpSrv := httptest.NewServer(app.Routes())
	defer httpSrv.Close()

	mkUser := func(kind, name string) (string, string) {
		u := store.User{ID: domain.NewID("u_"), Kind: kind, Name: name, CreatedAt: time.Now().UTC()}
		if err := st.CreateUser(ctx, u); err != nil {
			t.Fatal(err)
		}
		tok := domain.NewToken()
		if err := st.CreateToken(ctx, store.Token{
			ID: domain.NewID("tk_"), UserID: u.ID, Hash: domain.HashToken(tok), Name: "t", CreatedAt: time.Now().UTC(),
		}); err != nil {
			t.Fatal(err)
		}
		return u.ID, tok
	}

	_, ownerTok := mkUser(domain.KindHuman, "房主正常")
	_, agentTok := mkUser(domain.KindAgent, "点歌助手")
	badUserID, badUserTok := mkUser(domain.KindHuman, "测试禁词甲昵称")

	doJSON := func(tok, method, path string, body any) (int, map[string]any, string) {
		var buf *strings.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			buf = strings.NewReader(string(b))
		} else {
			buf = strings.NewReader("")
		}
		req, err := http.NewRequest(method, httpSrv.URL+path, buf)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := httpDefaultClient().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw := readAllString(resp.Body)
		var out map[string]any
		_ = json.Unmarshal([]byte(raw), &out)
		return resp.StatusCode, out, raw
	}

	assertBlocked := func(name string, status int, out map[string]any, raw string, forbiddenEcho ...string) {
		t.Helper()
		if status != http.StatusUnprocessableEntity {
			t.Fatalf("[%s] status=%d want 422; raw=%s", name, status, raw)
		}
		errMap, _ := out["error"].(map[string]any)
		if errMap["code"] != filter.CodeContentBlocked {
			t.Fatalf("[%s] code=%v want %s; raw=%s", name, errMap["code"], filter.CodeContentBlocked, raw)
		}
		if errMap["message"] != filter.BlockedMessage {
			t.Fatalf("[%s] message=%v want %q", name, errMap["message"], filter.BlockedMessage)
		}
		for _, bad := range forbiddenEcho {
			if strings.Contains(raw, bad) {
				t.Fatalf("[%s] response echoed blocked text %q: %s", name, bad, raw)
			}
		}
	}

	// 1. 房间名创建拦截（含繁体与夹符号）
	stCode, out, raw := doJSON(ownerTok, "POST", "/v1/rooms", map[string]any{"name": "测·试 禁-词 甲房间"})
	assertBlocked("create_room_blocked", stCode, out, raw, "测试禁词甲", "测·试")

	// 创建正常房间并让 agent 加入
	stCode, out, raw = doJSON(ownerTok, "POST", "/v1/rooms", map[string]any{"name": "正常点歌房"})
	if stCode != http.StatusCreated {
		t.Fatalf("create room: %d %s", stCode, raw)
	}
	roomObj := out["room"].(map[string]any)
	roomID := roomObj["id"].(string)
	inviteCode := roomObj["invite_code"].(string)

	stCode, _, raw = doJSON(agentTok, "POST", "/v1/rooms/"+roomID+"/join", map[string]any{"invite_code": inviteCode})
	if stCode != http.StatusOK {
		t.Fatalf("agent join: %d %s", stCode, raw)
	}

	// 2. 房间改名拦截（PATCH settings）
	stCode, out, raw = doJSON(ownerTok, "PATCH", "/v1/rooms/"+roomID+"/settings", map[string]any{"name": "測試禁詞甲"})
	assertBlocked("rename_room_blocked", stCode, out, raw, "測試禁詞甲")

	// 3. 用户名拦截（坏用户名加入房间）
	stCode, out, raw = doJSON(badUserTok, "POST", "/v1/rooms/"+roomID+"/join", map[string]any{"invite_code": inviteCode})
	assertBlocked("join_bad_username", stCode, out, raw, "测试禁词甲")

	// 4. 搜索词拦截（命中绝不请求 YouTube 上游）
	stCode, out, raw = doJSON(ownerTok, "GET", "/v1/tracks/search?source=youtube&q="+url.QueryEscape("BLOCKEDWORD1"), nil)
	assertBlocked("search_query_blocked", stCode, out, raw, "BLOCKEDWORD1", "blockedword1")
	if ytSearchHits.Load() != 0 {
		t.Fatalf("YouTube /search must not be called when query is blocked, got %d", ytSearchHits.Load())
	}

	// 5. 搜索结果过滤（去掉命中条，剩余连续）
	stCode, out, raw = doJSON(ownerTok, "GET", "/v1/tracks/search?source=youtube&q=goodquery", nil)
	if stCode != http.StatusOK {
		t.Fatalf("safe search: %d %s", stCode, raw)
	}
	tracks := out["tracks"].([]any)
	if len(tracks) != 2 {
		t.Fatalf("expected 2 filtered tracks, got %d: %s", len(tracks), raw)
	}
	if tracks[0].(map[string]any)["source_id"] != "yt_ok_1" || tracks[1].(map[string]any)["source_id"] != "yt_ok_2" {
		t.Fatalf("unexpected filtered tracks: %s", raw)
	}

	// 6. 链接解析 & 链接点歌拦截（命中不入队、不通知）
	stCode, out, raw = doJSON(ownerTok, "POST", "/v1/tracks/resolve", map[string]any{
		"url": "https://www.youtube.com/watch?v=yt_bad_1",
	})
	assertBlocked("resolve_url_blocked", stCode, out, raw, "測試禁詞甲")

	stCode, out, raw = doJSON(ownerTok, "POST", "/v1/rooms/"+roomID+"/queue", map[string]any{
		"url": "https://www.youtube.com/watch?v=yt_bad_1",
	})
	assertBlocked("enqueue_url_blocked", stCode, out, raw, "測試禁詞甲")

	// 7. ID 点歌拦截
	stCode, out, raw = doJSON(ownerTok, "POST", "/v1/rooms/"+roomID+"/queue", map[string]any{
		"source": "youtube", "track_id": "yt_bad_1",
	})
	assertBlocked("enqueue_id_blocked", stCode, out, raw, "測試禁詞甲")

	// 8. 代点人拦截（含直接字符串与目标用户 ID 的用户名）
	stCode, out, raw = doJSON(agentTok, "POST", "/v1/rooms/"+roomID+"/queue", map[string]any{
		"url": "fake://track/ok?title=SafeSong&artist=Band&duration=180", "on_behalf_of": "测试禁词甲",
	})
	assertBlocked("enqueue_on_behalf_raw", stCode, out, raw, "测试禁词甲")

	stCode, out, raw = doJSON(agentTok, "POST", "/v1/rooms/"+roomID+"/queue", map[string]any{
		"url": "fake://track/ok?title=SafeSong&artist=Band&duration=180", "on_behalf_of": badUserID,
	})
	assertBlocked("enqueue_on_behalf_user", stCode, out, raw, "测试禁词甲")

	// 确认房间仍是 idle 且队列为空（未入队、未发播放事件）
	var gotStatus string
	var gotCur *domain.Entry
	var gotQueueLen int
	_ = rt.Read(roomID, func(r *domain.Room, _ server.Live) {
		gotStatus, gotCur, gotQueueLen = r.Status, r.Current, len(r.Queue)
	})
	if gotStatus != domain.StatusIdle || gotCur != nil || gotQueueLen != 0 {
		t.Fatalf("blocked requests must not enqueue: status=%s cur=%v queue=%d", gotStatus, gotCur, gotQueueLen)
	}

	// 9. 放行短语可正常入队
	stCode, _, raw = doJSON(ownerTok, "POST", "/v1/rooms/"+roomID+"/queue", map[string]any{
		"source": "youtube", "track_id": "yt_allow_1",
	})
	if stCode != http.StatusOK {
		t.Fatalf("allowed phrase should enqueue: %d %s", stCode, raw)
	}
}

// 重启开启拦截或更新词表后，启动加载时静默清理旧房间名、旧用户名、旧当前曲目、旧队列与旧历史，
// 当前曲目命中时自动推进到下一首合规曲目（不写历史、不涨 revision、不发事件/不补发飞书通知）。
func TestAPIContentFilter_StartupCleanupSilent(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "startup_cleanup.db")
	logger := newTestLogger(t)

	// 阶段一：未开启拦截，写入各种后续会命中词表的存量数据
	st1, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	reg1 := source.NewRegistry()
	reg1.Register(fakesrc.New())
	rt1, err := server.New(server.Config{}, st1, domain.RealClock{}, reg1, logger)
	if err != nil {
		t.Fatal(err)
	}

	ownerID := domain.NewID("u_")
	if err := st1.CreateUser(ctx, store.User{ID: ownerID, Name: "房主甲", Kind: domain.KindHuman, CreatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	ownerTok := domain.NewToken()
	if err := st1.CreateToken(ctx, store.Token{
		ID: domain.NewID("tk_"), UserID: ownerID, Hash: domain.HashToken(ownerTok), Name: "owner", CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	badMemID := domain.NewID("u_")
	if err := st1.CreateUser(ctx, store.User{ID: badMemID, Name: "普通旧名", Kind: domain.KindHuman, CreatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	room1, err := rt1.CreateRoom(domain.Actor{UserID: ownerID, Name: "房主甲", Kind: domain.KindHuman}, "旧测试禁词甲房间")
	if err != nil {
		t.Fatal(err)
	}
	room2, err := rt1.CreateRoom(domain.Actor{UserID: ownerID, Name: "房主甲", Kind: domain.KindHuman}, "全坏曲目房")
	if err != nil {
		t.Fatal(err)
	}
	// room3：曾用坏名创建后改名为干净名（房间状态 JSON 已干净，仅 events 表残留旧 room_created）
	room3, err := rt1.CreateRoom(domain.Actor{UserID: ownerID, Name: "房主甲", Kind: domain.KindHuman}, "曾用测试禁词甲房")
	if err != nil {
		t.Fatal(err)
	}
	cleanName := "已改名合规房"
	if err := rt1.Mutate(room3.ID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
		return r.UpdateSettings(r.Actor(ownerID), domain.SettingsPatch{Name: &cleanName}, time.Now().UTC())
	}); err != nil {
		t.Fatal(err)
	}

	dur := 300.0
	// room1：坏成员加入、坏历史、好历史（含坏代点人）、坏当前、坏队列、好队列、坏代点队列
	if err := rt1.Mutate(room1.ID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
		_, ev1, err := r.Join(domain.Actor{UserID: badMemID, Name: "普通旧名", Kind: domain.KindHuman}, r.InviteCode, time.Now().UTC())
		if err != nil {
			return nil, err
		}
		a := r.Actor(ownerID)
		_, ev2, err := r.Enqueue(a, domain.Track{Source: "fake", SourceID: "hist_bad", Title: "历史测试禁词甲", Artist: "歌手", DurationSec: &dur}, "", time.Now().UTC())
		if err != nil {
			return nil, err
		}
		ev3, err := r.Skip(a, r.Current.ID, time.Now().UTC())
		if err != nil {
			return nil, err
		}
		_, ev4, err := r.Enqueue(a, domain.Track{Source: "fake", SourceID: "hist_ok_behalf_bad", Title: "合规历史歌", Artist: "歌手", DurationSec: &dur}, "测试禁词甲代点", time.Now().UTC())
		if err != nil {
			return nil, err
		}
		ev5, err := r.Skip(a, r.Current.ID, time.Now().UTC())
		if err != nil {
			return nil, err
		}
		// 当前播：命中词表
		_, ev6, err := r.Enqueue(a, domain.Track{Source: "fake", SourceID: "cur_bad", Title: "正在播测试禁词甲", Artist: "歌手", DurationSec: &dur}, "", time.Now().UTC())
		if err != nil {
			return nil, err
		}
		// 队头：命中词表
		_, ev7, err := r.Enqueue(a, domain.Track{Source: "fake", SourceID: "q_bad", Title: "排队测试禁词甲", Artist: "歌手", DurationSec: &dur}, "", time.Now().UTC())
		if err != nil {
			return nil, err
		}
		// 队中：合规曲目（重启后应被推进为当前播放）
		_, ev8, err := r.Enqueue(a, domain.Track{Source: "fake", SourceID: "q_ok", Title: "合规推进曲", Artist: "合规乐队", DurationSec: &dur}, "", time.Now().UTC())
		if err != nil {
			return nil, err
		}
		// 队尾：坏代点人（应被清理）
		_, ev9, err := r.Enqueue(a, domain.Track{Source: "fake", SourceID: "q_behalf_bad", Title: "合规但坏代点", Artist: "乐队", DurationSec: &dur}, "测试禁词甲代点", time.Now().UTC())
		if err != nil {
			return nil, err
		}
		var all []domain.Event
		for _, s := range [][]domain.Event{ev1, ev2, ev3, ev4, ev5, ev6, ev7, ev8, ev9} {
			all = append(all, s...)
		}
		return all, nil
	}); err != nil {
		t.Fatal(err)
	}
	// users 表里改成了坏名字（模拟对齐时的旧违规名）
	if err := st1.UpdateUserName(ctx, badMemID, "测试禁词甲用户名"); err != nil {
		t.Fatal(err)
	}

	// room2：只有一首坏当前曲目、无合规待播 → 重启后应变为 idle
	if err := rt1.Mutate(room2.ID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
		_, evs, err := r.Enqueue(r.Actor(ownerID), domain.Track{Source: "fake", SourceID: "only_bad", Title: "唯一测试禁词甲", Artist: "歌手", DurationSec: &dur}, "", time.Now().UTC())
		return evs, err
	}); err != nil {
		t.Fatal(err)
	}

	var rev1Before, rev2Before, rev3Before int64
	_ = rt1.Read(room1.ID, func(r *domain.Room, _ server.Live) { rev1Before = r.Revision })
	_ = rt1.Read(room2.ID, func(r *domain.Room, _ server.Live) { rev2Before = r.Revision })
	_ = rt1.Read(room3.ID, func(r *domain.Room, _ server.Live) { rev3Before = r.Revision })
	rt1.Close()
	st1.Close()

	// 阶段二：开启拦截重启加载同一数据库
	chk, err := filter.NewWordlistChecker([]string{"测试禁词甲"}, nil, logger)
	if err != nil {
		t.Fatal(err)
	}
	st2, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	reg2 := source.NewRegistry()
	reg2.Register(fakesrc.New())
	rt2, err := server.New(server.Config{Filter: chk}, st2, domain.RealClock{}, reg2, logger)
	if err != nil {
		t.Fatal(err)
	}
	defer rt2.Close()

	// 验证 room1 全部字段已被静默清理、revision +1 形成连续性断口且旧事件已清空（不向飞书补发通知）
	var r1Snap domain.Room
	var r1BadMem *domain.Member
	_ = rt2.Read(room1.ID, func(r *domain.Room, _ server.Live) {
		r1Snap = *r
		r1Snap.Queue = append([]*domain.Entry(nil), r.Queue...)
		r1Snap.History = append([]domain.HistoryItem(nil), r.History...)
		if m := r.Member(badMemID); m != nil {
			cp := *m
			r1BadMem = &cp
		}
	})
	if r1Snap.Name != filter.Placeholder || r1Snap.Settings.Name != filter.Placeholder {
		t.Fatalf("room name not sanitized: %q / %q", r1Snap.Name, r1Snap.Settings.Name)
	}
	if r1BadMem == nil || r1BadMem.Name != filter.Placeholder {
		t.Fatalf("member name from users table not sanitized: %+v", r1BadMem)
	}
	if r1Snap.Current == nil || r1Snap.Current.Track.SourceID != "q_ok" || r1Snap.Status != domain.StatusPlaying {
		t.Fatalf("expected clean q_ok promoted to current playing, got status=%s cur=%+v", r1Snap.Status, r1Snap.Current)
	}
	if len(r1Snap.Queue) != 0 {
		t.Fatalf("expected all blocked queue entries removed, remaining=%d", len(r1Snap.Queue))
	}
	if len(r1Snap.History) != 1 || r1Snap.History[0].Track.SourceID != "hist_ok_behalf_bad" || r1Snap.History[0].OnBehalfOf != filter.Placeholder {
		t.Fatalf("unexpected cleaned history: %+v", r1Snap.History)
	}
	if r1Snap.Revision != rev1Before+1 {
		t.Fatalf("startup cleanup must advance revision by 1 gap without writing events: rev %d -> %d", rev1Before, r1Snap.Revision)
	}
	if evsAll, err := st2.EventsAfter(ctx, room1.ID, 0, 100); err != nil || len(evsAll) != 0 {
		t.Fatalf("startup cleanup must purge old events and emit no new events: err=%v evs=%d", err, len(evsAll))
	}

	// 验证 room2 变为 idle 且无历史与旧事件残留
	var r2Snap domain.Room
	_ = rt2.Read(room2.ID, func(r *domain.Room, _ server.Live) {
		r2Snap = *r
		r2Snap.Queue = append([]*domain.Entry(nil), r.Queue...)
		r2Snap.History = append([]domain.HistoryItem(nil), r.History...)
	})
	if r2Snap.Status != domain.StatusIdle || r2Snap.Current != nil || len(r2Snap.Queue) != 0 || len(r2Snap.History) != 0 {
		t.Fatalf("expected room2 idle with clean history, got status=%s cur=%v q=%d hist=%d",
			r2Snap.Status, r2Snap.Current, len(r2Snap.Queue), len(r2Snap.History))
	}
	if r2Snap.Revision != rev2Before+1 {
		t.Fatalf("room2 startup cleanup must advance revision by 1 gap: %d -> %d", rev2Before, r2Snap.Revision)
	}
	if evsAll, err := st2.EventsAfter(ctx, room2.ID, 0, 100); err != nil || len(evsAll) != 0 {
		t.Fatalf("room2 old events must be purged: err=%v evs=%d", err, len(evsAll))
	}

	// 验证 room3（仅 events 表残留旧坏事件）同样清空旧事件并制造断口
	var rev3After int64
	_ = rt2.Read(room3.ID, func(r *domain.Room, _ server.Live) { rev3After = r.Revision })
	if rev3After != rev3Before+1 {
		t.Fatalf("room3 stored blocked events must trigger revision gap: %d -> %d", rev3Before, rev3After)
	}
	if evsAll, err := st2.EventsAfter(ctx, room3.ID, 0, 100); err != nil || len(evsAll) != 0 {
		t.Fatalf("room3 old events must be purged: err=%v evs=%d", err, len(evsAll))
	}

	// 真实 WebSocket 携旧 last_revision 与 last_revision=0 重连，必须强制收到清洗后的 snapshot，
	// 不得返回 resumed 状态分叉，也不得重放任何历史违规事件。
	app2 := New(rt2, st2, reg2, domain.RealClock{}, logger, 60, nil)
	httpSrv2 := httptest.NewServer(app2.Routes())
	defer httpSrv2.Close()

	dialAndVerifySnapshot := func(label, rID string, lastRev int64, wantCurSourceID string) {
		t.Helper()
		wsURL := "ws" + strings.TrimPrefix(httpSrv2.URL, "http") +
			fmt.Sprintf("/v1/rooms/%s/ws?token=%s&last_revision=%d", rID, url.QueryEscape(ownerTok), lastRev)
		dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		conn, _, err := websocket.Dial(dctx, wsURL, nil)
		if err != nil {
			t.Fatalf("[%s] ws dial: %v", label, err)
		}
		defer conn.Close(websocket.StatusNormalClosure, "")

		// 第 1 帧 hello
		_, b1, err := conn.Read(dctx)
		if err != nil {
			t.Fatalf("[%s] read hello: %v", label, err)
		}
		var m1 map[string]any
		_ = json.Unmarshal(b1, &m1)
		if m1["type"] != "hello" {
			t.Fatalf("[%s] frame 1 = %v, want hello", label, m1["type"])
		}

		// 第 2 帧必须是 snapshot（绝不能是 event 重放或 resumed）
		_, b2, err := conn.Read(dctx)
		if err != nil {
			t.Fatalf("[%s] read frame 2: %v", label, err)
		}
		raw2 := string(b2)
		if strings.Contains(raw2, "测试禁词甲") {
			t.Fatalf("[%s] ws leaked blocked term: %s", label, raw2)
		}
		var m2 map[string]any
		_ = json.Unmarshal(b2, &m2)
		if m2["type"] != "snapshot" {
			t.Fatalf("[%s] frame 2 type = %v, want snapshot (got: %s)", label, m2["type"], raw2)
		}
		if wantCurSourceID != "" {
			state := m2["state"].(map[string]any)
			pb := state["playback"].(map[string]any)
			entry := pb["entry"].(map[string]any)
			track := entry["track"].(map[string]any)
			if track["source_id"] != wantCurSourceID {
				t.Fatalf("[%s] snapshot current source_id = %v, want %q", label, track["source_id"], wantCurSourceID)
			}
		}
	}

	dialAndVerifySnapshot("reconnect_at_old_rev", room1.ID, rev1Before, "q_ok")
	dialAndVerifySnapshot("reconnect_from_zero", room1.ID, 0, "q_ok")
	dialAndVerifySnapshot("room3_from_zero", room3.ID, 0, "")
}

// 回归测试（每条在未修复前均必然失败）：
// - #1: 历史记录仅 OnBehalfOf 命中、无曲目被删时，脱敏结果必须写回 r.History 与数据库；
// - #2: 房间事件数超过 EventKeep 时，位于尾部（> EventKeep）的历史违规事件也必须被扫出并清空，WS 不重放泄露；
// - #3: 成员在 users 表保留违规名时，首次重启清洗后，二次使用同一词表重启不应重复递增 revision 或清空正常事件。
func TestAPIContentFilterRegressions(t *testing.T) {
	ctx := context.Background()
	logger := newTestLogger(t)
	dur := 300.0

	t.Run("history_on_behalf_only", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "f3_hist.db")
		st1, err := store.Open(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		reg1 := source.NewRegistry()
		reg1.Register(fakesrc.New())
		rt1, err := server.New(server.Config{}, st1, domain.RealClock{}, reg1, logger)
		if err != nil {
			t.Fatal(err)
		}
		ownerID := domain.NewID("u_")
		if err := st1.CreateUser(ctx, store.User{ID: ownerID, Name: "房主", Kind: domain.KindHuman, CreatedAt: time.Now().UTC()}); err != nil {
			t.Fatal(err)
		}
		rm, err := rt1.CreateRoom(domain.Actor{UserID: ownerID, Name: "房主", Kind: domain.KindHuman}, "合规房间")
		if err != nil {
			t.Fatal(err)
		}
		// 仅有一条历史记录：标题/歌手均合规，仅 OnBehalfOf 命中词表（无曲目被删，len(cleanHist)==len(r.History)）
		if err := rt1.Mutate(rm.ID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
			a := r.Actor(ownerID)
			_, ev1, err := r.Enqueue(a, domain.Track{Source: "fake", SourceID: "clean_song", Title: "晴天电台", Artist: "海风乐队", DurationSec: &dur}, "测试禁词甲代点", time.Now().UTC())
			if err != nil {
				return nil, err
			}
			ev2, err := r.Skip(a, r.Current.ID, time.Now().UTC())
			if err != nil {
				return nil, err
			}
			return append(ev1, ev2...), nil
		}); err != nil {
			t.Fatal(err)
		}
		rt1.Close()
		st1.Close()

		chk, err := filter.NewWordlistChecker([]string{"测试禁词甲"}, nil, logger)
		if err != nil {
			t.Fatal(err)
		}
		st2, err := store.Open(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		defer st2.Close()
		reg2 := source.NewRegistry()
		reg2.Register(fakesrc.New())
		rt2, err := server.New(server.Config{Filter: chk}, st2, domain.RealClock{}, reg2, logger)
		if err != nil {
			t.Fatal(err)
		}
		defer rt2.Close()

		var histCopy []domain.HistoryItem
		_ = rt2.Read(rm.ID, func(r *domain.Room, _ server.Live) {
			histCopy = append([]domain.HistoryItem(nil), r.History...)
		})
		if len(histCopy) != 1 {
			t.Fatalf("expected 1 history item, got %d", len(histCopy))
		}
		if histCopy[0].OnBehalfOf != filter.Placeholder {
			t.Fatalf("history OnBehalfOf not persisted/sanitized: got %q, want %q", histCopy[0].OnBehalfOf, filter.Placeholder)
		}
		// 验证磁盘 JSON 也已写回
		loaded, err := st2.LoadRoom(ctx, rm.ID)
		if err != nil || loaded == nil || len(loaded.History) != 1 || loaded.History[0].OnBehalfOf != filter.Placeholder {
			t.Fatalf("persisted room history OnBehalfOf not sanitized: %+v err=%v", loaded, err)
		}
	})

	t.Run("tail_events_beyond_event_keep", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "f3_tail.db")
		// EventKeep=5, PruneEvery=100：模拟 Prune 窗口之间积攒超过 EventKeep 条事件，违规事件落在尾部（rev > 5）
		cfgBase := server.Config{EventKeep: 5, PruneEvery: 100}
		st1, err := store.Open(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		reg1 := source.NewRegistry()
		reg1.Register(fakesrc.New())
		rt1, err := server.New(cfgBase, st1, domain.RealClock{}, reg1, logger)
		if err != nil {
			t.Fatal(err)
		}
		ownerID := domain.NewID("u_")
		if err := st1.CreateUser(ctx, store.User{ID: ownerID, Name: "房主", Kind: domain.KindHuman, CreatedAt: time.Now().UTC()}); err != nil {
			t.Fatal(err)
		}
		ownerTok := domain.NewToken()
		if err := st1.CreateToken(ctx, store.Token{
			ID: domain.NewID("tk_"), UserID: ownerID, Hash: domain.HashToken(ownerTok), Name: "owner", CreatedAt: time.Now().UTC(),
		}); err != nil {
			t.Fatal(err)
		}
		rm, err := rt1.CreateRoom(domain.Actor{UserID: ownerID, Name: "房主", Kind: domain.KindHuman}, "初始合规房")
		if err != nil {
			t.Fatal(err)
		}
		// 先产生 6 条合规事件（rev 2..7），超过 EventKeep=5
		for i := 0; i < 6; i++ {
			name := fmt.Sprintf("合规房名%d", i)
			if err := rt1.Mutate(rm.ID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
				return r.UpdateSettings(r.Actor(ownerID), domain.SettingsPatch{Name: &name}, time.Now().UTC())
			}); err != nil {
				t.Fatal(err)
			}
		}
		var revBeforeBad int64
		_ = rt1.Read(rm.ID, func(r *domain.Room, _ server.Live) { revBeforeBad = r.Revision })

		// 在尾部（rev 8..9，> EventKeep=5）先改成坏房名再立刻改回合规房名：房间状态 JSON 干净，仅尾部事件含坏名
		badName := "尾部测试禁词甲房名"
		backClean := "最终合规房名"
		if err := rt1.Mutate(rm.ID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
			ev1, err := r.UpdateSettings(r.Actor(ownerID), domain.SettingsPatch{Name: &badName}, time.Now().UTC())
			if err != nil {
				return nil, err
			}
			ev2, err := r.UpdateSettings(r.Actor(ownerID), domain.SettingsPatch{Name: &backClean}, time.Now().UTC())
			if err != nil {
				return nil, err
			}
			return append(ev1, ev2...), nil
		}); err != nil {
			t.Fatal(err)
		}
		var revBeforeRestart int64
		_ = rt1.Read(rm.ID, func(r *domain.Room, _ server.Live) { revBeforeRestart = r.Revision })
		rt1.Close()
		st1.Close()

		chk, err := filter.NewWordlistChecker([]string{"测试禁词甲"}, nil, logger)
		if err != nil {
			t.Fatal(err)
		}
		st2, err := store.Open(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		defer st2.Close()
		reg2 := source.NewRegistry()
		reg2.Register(fakesrc.New())
		cfg2 := cfgBase
		cfg2.Filter = chk
		rt2, err := server.New(cfg2, st2, domain.RealClock{}, reg2, logger)
		if err != nil {
			t.Fatal(err)
		}
		defer rt2.Close()

		var revAfterRestart int64
		_ = rt2.Read(rm.ID, func(r *domain.Room, _ server.Live) { revAfterRestart = r.Revision })
		if revAfterRestart != revBeforeRestart+1 {
			t.Fatalf("tail blocked event beyond EventKeep was missed: rev %d -> %d (want %d)",
				revBeforeRestart, revAfterRestart, revBeforeRestart+1)
		}
		if evs, err := st2.EventsAfter(ctx, rm.ID, 0, 100); err != nil || len(evs) != 0 {
			t.Fatalf("tail blocked events must be purged: err=%v count=%d", err, len(evs))
		}

		// 真实 WebSocket 携 revBeforeBad 重连，必须回退 snapshot 且绝不重放尾部违规事件
		app2 := New(rt2, st2, reg2, domain.RealClock{}, logger, 60, nil)
		srv := httptest.NewServer(app2.Routes())
		defer srv.Close()
		wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") +
			fmt.Sprintf("/v1/rooms/%s/ws?token=%s&last_revision=%d", rm.ID, url.QueryEscape(ownerTok), revBeforeBad)
		dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		conn, _, err := websocket.Dial(dctx, wsURL, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close(websocket.StatusNormalClosure, "")
		_, _, err = conn.Read(dctx) // hello
		if err != nil {
			t.Fatal(err)
		}
		_, b2, err := conn.Read(dctx)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b2), "测试禁词甲") {
			t.Fatalf("WS replayed tail blocked event: %s", string(b2))
		}
		var m2 map[string]any
		_ = json.Unmarshal(b2, &m2)
		if m2["type"] != "snapshot" {
			t.Fatalf("expected snapshot after tail purge, got %v: %s", m2["type"], string(b2))
		}
	})

	t.Run("idempotent_second_restart_with_bad_user_table", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "f3_idempotent.db")
		// 阶段 1：无拦截建房，成员在 users 表中带违规名
		st1, err := store.Open(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		reg1 := source.NewRegistry()
		reg1.Register(fakesrc.New())
		rt1, err := server.New(server.Config{}, st1, domain.RealClock{}, reg1, logger)
		if err != nil {
			t.Fatal(err)
		}
		ownerID := domain.NewID("u_")
		if err := st1.CreateUser(ctx, store.User{ID: ownerID, Name: "测试禁词甲房主", Kind: domain.KindHuman, CreatedAt: time.Now().UTC()}); err != nil {
			t.Fatal(err)
		}
		rm, err := rt1.CreateRoom(domain.Actor{UserID: ownerID, Name: "测试禁词甲房主", Kind: domain.KindHuman}, "合规房间")
		if err != nil {
			t.Fatal(err)
		}
		rt1.Close()
		st1.Close()

		chk, err := filter.NewWordlistChecker([]string{"测试禁词甲"}, nil, logger)
		if err != nil {
			t.Fatal(err)
		}

		// 阶段 2：第 1 次带词表重启 → 清洗成员名为占位符并清旧事件；随后写入一条合规事件
		st2, err := store.Open(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		reg2 := source.NewRegistry()
		reg2.Register(fakesrc.New())
		rt2, err := server.New(server.Config{Filter: chk}, st2, domain.RealClock{}, reg2, logger)
		if err != nil {
			t.Fatal(err)
		}
		if err := rt2.Mutate(rm.ID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
			_, evs, err := r.Enqueue(r.Actor(ownerID), domain.Track{Source: "fake", SourceID: "clean_after_1", Title: "海风电台", Artist: "乐队", DurationSec: &dur}, "", time.Now().UTC())
			return evs, err
		}); err != nil {
			t.Fatal(err)
		}
		var revAfterClean int64
		_ = rt2.Read(rm.ID, func(r *domain.Room, _ server.Live) { revAfterClean = r.Revision })
		evsBeforeSecondRestart, err := st2.EventsAfter(ctx, rm.ID, 0, 100)
		if err != nil || len(evsBeforeSecondRestart) == 0 {
			t.Fatalf("expected clean post-restart events before 2nd restart: err=%v count=%d", err, len(evsBeforeSecondRestart))
		}
		rt2.Close()
		st2.Close()

		// 阶段 3：第 2 次使用同一词表重启（users 表仍保留原违规名）→ 不应重复递增 revision 或清空合规事件
		st3, err := store.Open(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		defer st3.Close()
		reg3 := source.NewRegistry()
		reg3.Register(fakesrc.New())
		rt3, err := server.New(server.Config{Filter: chk}, st3, domain.RealClock{}, reg3, logger)
		if err != nil {
			t.Fatal(err)
		}
		defer rt3.Close()

		var revAfterSecond int64
		var ownerMem *domain.Member
		_ = rt3.Read(rm.ID, func(r *domain.Room, _ server.Live) {
			revAfterSecond = r.Revision
			if m := r.Member(ownerID); m != nil {
				cp := *m
				ownerMem = &cp
			}
		})
		if ownerMem == nil || ownerMem.Name != filter.Placeholder {
			t.Fatalf("member name should remain placeholder on 2nd restart: %+v", ownerMem)
		}
		if revAfterSecond != revAfterClean {
			t.Fatalf("2nd restart with same wordlist must not bump revision again: %d -> %d", revAfterClean, revAfterSecond)
		}
		evsAfterSecond, err := st3.EventsAfter(ctx, rm.ID, 0, 100)
		if err != nil || len(evsAfterSecond) != len(evsBeforeSecondRestart) {
			t.Fatalf("2nd restart must not purge clean events: err=%v before=%d after=%d",
				err, len(evsBeforeSecondRestart), len(evsAfterSecond))
		}
	})
}

type apiTestPluginSource struct {
	searchCalls int
	tracks      map[string]domain.Track
	audioURL    string
	lyricsMap   map[string]*source.Lyrics
}

func (p *apiTestPluginSource) Name() string { return "demo_plugin" }
func (p *apiTestPluginSource) Capabilities() domain.Capabilities {
	return domain.Capabilities{BackgroundPlayback: true, AudioStream: true}
}
func (p *apiTestPluginSource) MatchURL(raw string) bool {
	return strings.HasPrefix(raw, "https://plugin.example/")
}
func (p *apiTestPluginSource) Resolve(_ context.Context, raw string) (domain.Track, error) {
	id := strings.TrimPrefix(raw, "https://plugin.example/song/")
	if t, ok := p.tracks[id]; ok {
		return t, nil
	}
	return domain.Track{}, source.Err(source.CodeNotFound, "not found")
}
func (p *apiTestPluginSource) ResolveID(_ context.Context, id string) (domain.Track, error) {
	if t, ok := p.tracks[id]; ok {
		return t, nil
	}
	return domain.Track{}, source.Err(source.CodeNotFound, "not found")
}
func (p *apiTestPluginSource) Search(_ context.Context, _ string, _ int) ([]domain.Track, error) {
	p.searchCalls++
	return []domain.Track{p.tracks["ok_clean_lyr"], p.tracks["bad_track"]}, nil
}
func (p *apiTestPluginSource) Audio(_ context.Context, _ string) (source.Audio, error) {
	return source.Audio{URL: p.audioURL, Type: "mp3", AllowPrivate: true}, nil
}
func (p *apiTestPluginSource) Lyrics(_ context.Context, id string) (*source.Lyrics, error) {
	return p.lyricsMap[id], nil
}

type apiStubExtLyrics struct {
	found map[string]lyrics.Found
}

func (s *apiStubExtLyrics) Name() string { return "stub_ext" }
func (s *apiStubExtLyrics) Find(_ context.Context, q lyrics.Query) (lyrics.Found, error) {
	return s.found[q.ID], nil
}

// 端到端 HTTP API 测试：插件音源搜索/链接解析/入队/音频流/自带歌词过滤 + 外部歌词（含磁盘缓存命中）过滤。
func TestAPIContentFilter_PluginSourceAndLyrics(t *testing.T) {
	ctx := context.Background()
	chk, err := filter.NewWordlistChecker([]string{"测试禁词甲", "blockedword1"}, nil, newTestLogger(t))
	if err != nil {
		t.Fatal(err)
	}

	audioSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write([]byte("ID3_FAKE_AUDIO_BYTES"))
	}))
	defer audioSrv.Close()

	dur := 180.0
	plugin := &apiTestPluginSource{
		audioURL: audioSrv.URL + "/song.mp3",
		tracks: map[string]domain.Track{
			"ok_clean_lyr": {Source: "demo_plugin", SourceID: "ok_clean_lyr", Title: "海风电台", Artist: "蓝鲸乐队", DurationSec: &dur, Capabilities: domain.Capabilities{BackgroundPlayback: true, AudioStream: true}},
			"ok_bad_plyr":  {Source: "demo_plugin", SourceID: "ok_bad_plyr", Title: "山谷回声", Artist: "蓝鲸乐队", DurationSec: &dur, Capabilities: domain.Capabilities{BackgroundPlayback: true, AudioStream: true}},
			"ok_ext_lyr":   {Source: "demo_plugin", SourceID: "ok_ext_lyr", Title: "星夜协奏", Artist: "海鸥乐团", DurationSec: &dur, Capabilities: domain.Capabilities{BackgroundPlayback: true, AudioStream: true}},
			"bad_track":    {Source: "demo_plugin", SourceID: "bad_track", Title: "插件測試禁詞甲", Artist: "歌手", DurationSec: &dur, Capabilities: domain.Capabilities{BackgroundPlayback: true, AudioStream: true}},
		},
		lyricsMap: map[string]*source.Lyrics{
			"ok_clean_lyr": {Lines: []source.LyricLine{{StartMS: 0, EndMS: 3000, Text: "海风轻轻吹"}}},
			"ok_bad_plyr":  {Lines: []source.LyricLine{{StartMS: 0, EndMS: 3000, Text: "clean", Translation: "翻译含测试禁词甲"}}},
		},
	}

	st, err := store.Open(filepath.Join(t.TempDir(), "plugin_filter.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	reg := source.NewRegistry()
	reg.Register(fakesrc.New())
	reg.Register(plugin)
	reg.RegisterAudio(plugin.Name(), "演示插件", plugin)
	reg.SetFilter(chk)

	// 外部歌词源：给 ok_bad_plyr 也配一条干净歌词（验证插件歌词命中后不回落外部歌词）；
	// 给 ok_ext_lyr 配一条先写入磁盘缓存的违规歌词（验证缓存命中前仍做过滤）。
	cacheDir := t.TempDir()
	extSrc := &apiStubExtLyrics{found: map[string]lyrics.Found{
		"demo_plugin:ok_bad_plyr": {LRC: "[00:01.00]外部干净歌词不应被回落返回"},
		"demo_plugin:ok_ext_lyr":  {LRC: "[00:01.00]缓存里的测试禁词甲歌词"},
	}}
	// 先在未开启过滤时把 ok_ext_lyr 写入磁盘缓存
	preSvc := lyrics.NewService(&lyrics.Sources{All: []lyrics.Source{extSrc}, Cache: cacheDir}, lyrics.Options{})
	if r := preSvc.Lookup(ctx, lyrics.Query{ID: "demo_plugin:ok_ext_lyr", Name: "星夜协奏", Artist: "海鸥乐团", Duration: 180}); r.Status != lyrics.StatusFound {
		t.Fatalf("pre-cache lookup failed: %+v", r)
	}
	lyricsSvc := lyrics.NewService(&lyrics.Sources{All: []lyrics.Source{extSrc}, Cache: cacheDir}, lyrics.Options{Filter: chk})

	rt, err := server.New(server.Config{Filter: chk}, st, domain.RealClock{}, reg, newTestLogger(t))
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()

	app := New(rt, st, reg, domain.RealClock{}, newTestLogger(t), 100, lyricsSvc)
	srv := httptest.NewServer(app.Routes())
	defer srv.Close()

	ownerID := domain.NewID("u_")
	if err := st.CreateUser(ctx, store.User{ID: ownerID, Name: "房主", Kind: domain.KindHuman, CreatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	ownerTok := domain.NewToken()
	if err := st.CreateToken(ctx, store.Token{
		ID: domain.NewID("tk_"), UserID: ownerID, Hash: domain.HashToken(ownerTok), Name: "owner", CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	doReq := func(method, path string, body any) (int, map[string]any, string) {
		var bodyReader *strings.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			bodyReader = strings.NewReader(string(b))
		} else {
			bodyReader = strings.NewReader("")
		}
		req, _ := http.NewRequest(method, srv.URL+path, bodyReader)
		req.Header.Set("Authorization", "Bearer "+ownerTok)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw := readAllString(resp.Body)
		var out map[string]any
		_ = json.Unmarshal([]byte(raw), &out)
		return resp.StatusCode, out, raw
	}

	stCode, out, raw := doReq("POST", "/v1/rooms", map[string]any{"name": "插件点歌房"})
	if stCode != http.StatusCreated {
		t.Fatalf("create room: %d %s", stCode, raw)
	}
	roomID := out["room"].(map[string]any)["id"].(string)

	// 1. 插件搜索词命中 → 422 且不调用插件 Search
	stCode, _, raw = doReq("GET", "/v1/tracks/search?source=demo_plugin&q="+url.QueryEscape("測試禁詞甲"), nil)
	if stCode != http.StatusUnprocessableEntity || plugin.searchCalls != 0 {
		t.Fatalf("blocked plugin search: status=%d calls=%d raw=%s", stCode, plugin.searchCalls, raw)
	}
	// 2. 插件搜索结果剔除坏条
	stCode, out, raw = doReq("GET", "/v1/tracks/search?source=demo_plugin&q=海风", nil)
	if stCode != http.StatusOK || len(out["tracks"].([]any)) != 1 {
		t.Fatalf("filtered plugin search: status=%d raw=%s", stCode, raw)
	}
	// 3. 插件链接/ID 坏曲目入队 → 422
	stCode, _, raw = doReq("POST", "/v1/rooms/"+roomID+"/queue", map[string]any{"url": "https://plugin.example/song/bad_track"})
	if stCode != http.StatusUnprocessableEntity {
		t.Fatalf("blocked plugin URL enqueue: %d %s", stCode, raw)
	}
	stCode, _, raw = doReq("POST", "/v1/rooms/"+roomID+"/queue", map[string]any{"source": "demo_plugin", "track_id": "bad_track"})
	if stCode != http.StatusUnprocessableEntity {
		t.Fatalf("blocked plugin ID enqueue: %d %s", stCode, raw)
	}

	// 4. 插件合规曲目入队 → 音频转发正常 + 合规自带歌词 status=found
	stCode, out, raw = doReq("POST", "/v1/rooms/"+roomID+"/queue", map[string]any{"source": "demo_plugin", "track_id": "ok_clean_lyr"})
	if stCode != http.StatusOK {
		t.Fatalf("clean plugin enqueue: %d %s", stCode, raw)
	}
	cleanEntryID := out["entry"].(map[string]any)["id"].(string)

	// 音频流能力未丢失（POST /v1/rooms/{id}/playback/stream → GET stream URL）
	stCode, out, raw = doReq("POST", "/v1/rooms/"+roomID+"/playback/stream", map[string]any{"entry_id": cleanEntryID})
	if stCode != http.StatusOK {
		t.Fatalf("plugin audio ticket failed: %d %s", stCode, raw)
	}
	streamPath, _ := out["url"].(string)
	if streamPath == "" {
		t.Fatalf("missing stream url: %s", raw)
	}
	streamResp, err := srv.Client().Get(srv.URL + streamPath)
	if err != nil {
		t.Fatal(err)
	}
	streamBody := readAllString(streamResp.Body)
	streamResp.Body.Close()
	if streamResp.StatusCode != http.StatusOK || streamBody != "ID3_FAKE_AUDIO_BYTES" {
		t.Fatalf("plugin audio stream broken: status=%d body=%q", streamResp.StatusCode, streamBody)
	}

	// 合规自带歌词
	stCode, out, raw = doReq("GET", "/v1/rooms/"+roomID+"/lyrics?entry_id="+cleanEntryID, nil)
	if stCode != http.StatusOK || out["status"] != lyrics.StatusFound || len(out["lines"].([]any)) != 1 {
		t.Fatalf("clean plugin lyrics broken: %d %s", stCode, raw)
	}

	// 5. 插件自带歌词命中 → 整首视为 status=none（不回落外部干净歌词）
	stCode, out, raw = doReq("POST", "/v1/rooms/"+roomID+"/queue", map[string]any{"source": "demo_plugin", "track_id": "ok_bad_plyr"})
	if stCode != http.StatusOK {
		t.Fatalf("enqueue ok_bad_plyr: %d %s", stCode, raw)
	}
	badPLyrEntryID := out["entry"].(map[string]any)["id"].(string)
	stCode, out, raw = doReq("GET", "/v1/rooms/"+roomID+"/lyrics?entry_id="+badPLyrEntryID, nil)
	if stCode != http.StatusOK || out["status"] != lyrics.StatusNone || len(out["lines"].([]any)) != 0 {
		t.Fatalf("blocked plugin lyrics must return status=none without fallback: %d %s", stCode, raw)
	}

	// 6. 外部歌词磁盘缓存命中违规词 → 整首视为 status=none
	stCode, out, raw = doReq("POST", "/v1/rooms/"+roomID+"/queue", map[string]any{"source": "demo_plugin", "track_id": "ok_ext_lyr"})
	if stCode != http.StatusOK {
		t.Fatalf("enqueue ok_ext_lyr: %d %s", stCode, raw)
	}
	extLyrEntryID := out["entry"].(map[string]any)["id"].(string)
	stCode, out, raw = doReq("GET", "/v1/rooms/"+roomID+"/lyrics?entry_id="+extLyrEntryID, nil)
	if stCode != http.StatusOK || out["status"] != lyrics.StatusNone || len(out["lines"].([]any)) != 0 {
		t.Fatalf("cached blocked external lyrics must return status=none: %d %s", stCode, raw)
	}
}
