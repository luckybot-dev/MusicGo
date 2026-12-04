package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
)

func openTest(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestUsersTokensIdentities(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()

	u := User{ID: "u_1", Kind: domain.KindHuman, Name: "alice", CreatedAt: time.Now()}
	if err := s.CreateUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetUser(ctx, "u_1")
	if err != nil || got == nil || got.Name != "alice" {
		t.Fatalf("get user: %v %+v", err, got)
	}

	tok := domain.NewToken()
	if err := s.CreateToken(ctx, Token{ID: "tk_1", UserID: "u_1", Hash: domain.HashToken(tok), CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	byTok, err := s.UserByToken(ctx, tok)
	if err != nil || byTok == nil || byTok.ID != "u_1" {
		t.Fatalf("user by token: %v %+v", err, byTok)
	}
	if bad, err := s.UserByToken(ctx, "mgt_wrong"); err != nil || bad != nil {
		t.Fatalf("错误令牌应返回 nil: %v %+v", err, bad)
	}
	revoked, err := s.RevokeToken(ctx, tok)
	if err != nil || !revoked {
		t.Fatalf("吊销: %v %v", revoked, err)
	}
	byTok, err = s.UserByToken(ctx, tok)
	if err != nil || byTok != nil {
		t.Fatalf("吊销后令牌应失效: %v %+v", err, byTok)
	}
	// 再吊销一次（幂等）
	revoked, err = s.RevokeToken(ctx, tok)
	if err != nil || revoked {
		t.Fatalf("重复吊销应返回 false: %v %v", revoked, err)
	}

	if err := s.AddIdentity(ctx, "u_1", "feishu", "ou_x"); err != nil {
		t.Fatal(err)
	}
	ids, err := s.ListIdentities(ctx, "u_1")
	if err != nil || len(ids) != 1 || ids[0].Provider != "feishu" {
		t.Fatalf("identities: %v %+v", err, ids)
	}
	byId, err := s.UserByIdentity(ctx, "feishu", "ou_x")
	if err != nil || byId == nil || byId.ID != "u_1" {
		t.Fatalf("user by identity: %v %+v", err, byId)
	}
	ok, err := s.RemoveIdentity(ctx, "u_1", "feishu", "ou_x")
	if err != nil || !ok {
		t.Fatalf("remove identity: %v %v", ok, err)
	}
}

func TestRoomRoundtripAndEvents(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	clk := domain.RealClock{}

	a := domain.Actor{UserID: "u_1", Name: "alice", Kind: domain.KindHuman}
	r, ev, err := domain.CreateRoom(a, "r_1", "房间", clk.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CreateRoom(ctx, r, ev); err != nil {
		t.Fatal(err)
	}

	// 点两首歌：第一首开播
	r.Members["u_2"] = &domain.Member{UserID: "u_2", Name: "bob", Kind: domain.KindHuman, Role: domain.RoleMember, JoinedAt: clk.Now()}
	r.Members["u_3"] = &domain.Member{UserID: "u_3", Name: "carol", Kind: domain.KindHuman, Role: domain.RoleMember, JoinedAt: clk.Now()}
	d := 60.0
	_, evs, _ := r.Enqueue(r.Actor("u_2"), domain.Track{Source: "fake", SourceID: "t1", DurationSec: &d}, "", clk.Now())
	_, evs2, _ := r.Enqueue(r.Actor("u_3"), domain.Track{Source: "fake", SourceID: "t2"}, "", clk.Now())
	all := append(evs, evs2...)
	if err := s.SaveRoom(ctx, r, all); err != nil {
		t.Fatal(err)
	}

	// 重新加载：状态与 revision 一致，进度可继续推算
	loaded, err := s.LoadRoom(ctx, "r_1")
	if err != nil || loaded == nil {
		t.Fatal(err)
	}
	if loaded.Revision != r.Revision {
		t.Fatalf("revision 不一致: %d vs %d", loaded.Revision, r.Revision)
	}
	if loaded.Current == nil || loaded.Current.Track.SourceID != "t1" || len(loaded.Queue) != 1 {
		t.Fatalf("状态恢复错误: current=%+v queue=%d", loaded.Current, len(loaded.Queue))
	}
	p1 := loaded.PositionAt(clk.Now())
	time.Sleep(20 * time.Millisecond)
	p2 := loaded.PositionAt(clk.Now())
	if p2 <= p1 {
		t.Fatal("重启恢复后进度应继续增长")
	}

	// 事件可按 revision 读取（断线续传）
	evs3, err := s.EventsAfter(ctx, "r_1", 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs3) == 0 {
		t.Fatal("应能读到事件")
	}
	if evs3[0].Type != "room_created" {
		t.Fatalf("第一个事件应为 room_created: %+v", evs3[0])
	}
	if evs3[len(evs3)-1].Revision != loaded.Revision {
		t.Fatalf("最后事件 revision 应等于房间 revision")
	}

	// 部分续传
	evs4, err := s.EventsAfter(ctx, "r_1", loaded.Revision-2, 100)
	if err != nil || len(evs4) != 2 {
		t.Fatalf("增量事件数错误: %v", len(evs4))
	}
}

// 重启恢复：保存 → 重新打开数据库 → 加载 → 进度与自动切歌仍然正确。
func TestRestartRecovery(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "restart.db")
	ctx := context.Background()
	clk := domain.RealClock{}

	s1, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	a := domain.Actor{UserID: "u_1", Name: "alice", Kind: domain.KindHuman}
	r, ev, err := domain.CreateRoom(a, "r_1", "房间", clk.Now())
	if err != nil {
		t.Fatal(err)
	}
	r.Members["u_2"] = &domain.Member{UserID: "u_2", Name: "bob", Kind: domain.KindHuman, Role: domain.RoleMember, JoinedAt: clk.Now()}
	d := 10.0
	started := clk.Now()
	_, evs, _ := r.Enqueue(r.Actor("u_2"), domain.Track{Source: "fake", SourceID: "t1", DurationSec: &d}, "", started)
	_, evs2, _ := r.Enqueue(r.Actor("u_2"), domain.Track{Source: "fake", SourceID: "t2", DurationSec: &d}, "", started)
	if err := s1.CreateRoom(ctx, r, ev); err != nil {
		t.Fatal(err)
	}
	if err := s1.SaveRoom(ctx, r, append(evs, evs2...)); err != nil {
		t.Fatal(err)
	}
	s1.Close()

	time.Sleep(50 * time.Millisecond)
	s2, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	r2, err := s2.LoadRoom(ctx, "r_1")
	if err != nil || r2 == nil {
		t.Fatal(err)
	}
	// 恢复后进度非零，且到点自动切歌（Tick 语义）
	if r2.PositionAt(clk.Now()) <= 0 {
		t.Fatal("恢复后进度应基于基准时间继续推算")
	}
	if r2.PositionAt(started.Add(15*time.Second)) != 15 {
		t.Fatalf("按基准推算 15 秒进度应为 15，得到 %v", r2.PositionAt(started.Add(15*time.Second)))
	}
	tickNow := started.Add(15 * time.Second)
	if evs := r2.Tick(tickNow); len(evs) == 0 {
		t.Fatal("到点应自动切歌")
	} else if r2.Current == nil || r2.Current.Track.SourceID != "t2" {
		t.Fatal("自动切歌后应播 t2")
	}
}

func TestIdempotency(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	now := time.Now()

	st, rec, err := s.IdempotencyClaim(ctx, "u_1", "r_1", "k1", "POST", "/v1/rooms/r_1/queue", now)
	if err != nil || st != IdemClaimed || rec != nil {
		t.Fatalf("首次应抢占成功: %v %v %v", st, rec, err)
	}
	// 未写回响应前的并发请求 → in progress
	st, _, err = s.IdempotencyClaim(ctx, "u_1", "r_1", "k1", "POST", "/v1/rooms/r_1/queue", now)
	if err != nil || st != IdemInProgress {
		t.Fatalf("处理中应返回 in progress: %v %v", st, err)
	}
	if err := s.SaveIdempotencyResponse(ctx, "u_1", "r_1", "k1", 200, []byte(`{"ok":true}`)); err != nil {
		t.Fatal(err)
	}
	st, rec, err = s.IdempotencyClaim(ctx, "u_1", "r_1", "k1", "POST", "/v1/rooms/r_1/queue", now)
	if err != nil || st != IdemReplay || rec == nil || rec.Status != 200 || string(rec.Response) != `{"ok":true}` {
		t.Fatalf("应重放缓存响应: %v %v", st, rec)
	}
	// 不同用户/房间/键互不影响
	st, _, err = s.IdempotencyClaim(ctx, "u_1", "r_2", "k1", "POST", "/x", now)
	if err != nil || st != IdemClaimed {
		t.Fatalf("不同房间应新抢占: %v %v", st, err)
	}
}

func TestCacheTTL(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	if err := s.PutCache(ctx, "yt:v:abc", map[string]any{"title": "X"}, time.Hour); err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	ok, err := s.GetCache(ctx, "yt:v:abc", &v)
	if err != nil || !ok || v["title"] != "X" {
		t.Fatalf("缓存读取: %v %v", ok, err)
	}
	if err := s.PutCache(ctx, "yt:exp", map[string]any{"a": 1}, -time.Hour); err != nil {
		t.Fatal(err)
	}
	ok, err = s.GetCache(ctx, "yt:exp", &v)
	if err != nil || ok {
		t.Fatalf("过期缓存不应命中: %v %v", ok, err)
	}
}
