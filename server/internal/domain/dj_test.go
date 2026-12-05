package domain

import (
	"testing"
	"time"
)

func addOp(id, set string) BatchOp {
	t := track(id, nil)
	return BatchOp{Op: OpAdd, Track: &t, Set: set}
}

func grantDJ(t *testing.T, r *Room, clk *fakeClock, userID string, d time.Duration) {
	t.Helper()
	if _, _, err := r.GrantDJ(actorOf(r, "u_alice"), userID, d, 0, false, clk.Now()); err != nil {
		t.Fatal(err)
	}
}

func mustBatch(t *testing.T, r *Room, clk *fakeClock, userID string, ops ...BatchOp) BatchOutcome {
	t.Helper()
	out, _, err := r.ApplyBatch(actorOf(r, userID), ops, "", false, clk.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !out.Applied {
		for _, res := range out.Results {
			if res.Err != nil {
				t.Fatalf("op %d (%s) failed: %v", res.Index, res.Op, res.Err)
			}
		}
		t.Fatal("batch not applied")
	}
	return out
}

func TestDJGrantPermissionsAndExpiry(t *testing.T) {
	r, clk := mkRoom(t)
	if _, _, err := r.GrantDJ(actorOf(r, "u_carol"), "u_bot", time.Hour, 0, false, clk.Now()); err == nil {
		t.Fatal("普通成员不能指定 DJ")
	}
	if _, _, err := r.GrantDJ(actorOf(r, "u_alice"), "u_zoe", time.Hour, 0, false, clk.Now()); err == nil {
		t.Fatal("非成员不能当 DJ")
	}
	if _, _, err := r.GrantDJ(actorOf(r, "u_alice"), "u_bot", 100*time.Hour, 0, false, clk.Now()); err == nil {
		t.Fatal("超过 72 小时应拒绝")
	}
	grantDJ(t, r, clk, "u_bot", time.Hour)
	if r.ActiveDJ("u_bot", clk.Now()) == nil {
		t.Fatal("应是 DJ")
	}
	if at, ok := r.NextWakeAt(); !ok || !at.Equal(clk.Now().Add(time.Hour)) {
		t.Fatalf("调度器应在到期时醒来: %v %v", at, ok)
	}
	// 上限提高：agent 平时 2 首，DJ 期间 30 首
	if got := r.PendingLimit(actorOf(r, "u_bot"), clk.Now()); got != DJDefaultMaxPending {
		t.Fatalf("DJ 上限 = %d", got)
	}
	clk.Add(time.Hour)
	evts := r.Tick(clk.Now())
	if len(evts) != 1 || evts[0].Type != "dj_ended" || evts[0].Payload["reason"] != "expired" {
		t.Fatalf("到期应产生 dj_ended: %+v", evts)
	}
	if r.ActiveDJ("u_bot", clk.Now()) != nil || len(r.DJs) != 0 {
		t.Fatal("到期后应清理")
	}
	if got := r.PendingLimit(actorOf(r, "u_bot"), clk.Now()); got != 2 {
		t.Fatalf("到期后恢复上限 = %d", got)
	}
}

func TestDJEndByAdminOrSelf(t *testing.T) {
	r, clk := mkRoom(t)
	grantDJ(t, r, clk, "u_bot", time.Hour)
	if _, err := r.EndDJ(actorOf(r, "u_carol"), "u_bot", clk.Now()); err == nil {
		t.Fatal("别人不能撤 DJ")
	}
	evts, err := r.EndDJ(actorOf(r, "u_bot"), "u_bot", clk.Now())
	if err != nil || evts[0].Payload["reason"] != "resigned" {
		t.Fatalf("DJ 可以自己下台: %v %+v", err, evts)
	}
	grantDJ(t, r, clk, "u_carol", time.Hour)
	if _, err := r.EndDJ(actorOf(r, "u_bob"), "u_carol", clk.Now()); err != nil {
		t.Fatal("admin 可以撤 DJ")
	}
}

func TestSetIsNotSplitByOthers(t *testing.T) {
	r, clk := mkRoom(t)
	filler(t, r, clk) // alice 正在播
	grantDJ(t, r, clk, "u_bot", time.Hour)
	mustBatch(t, r, clk, "u_bot", addOp("s1", "A"), addOp("s2", "A"), addOp("s3", "A"))
	enqueue(t, r, clk, "u_carol", "c1")
	enqueue(t, r, clk, "u_carol", "c2")
	// 段落整体算 bot 的第 1 轮：carol 的第 1 首在段落之后，不会插进中间
	want := []string{"bot:s1", "bot:s2", "bot:s3", "carol:c1", "carol:c2"}
	if !eq(qreq(r), want) {
		t.Fatalf("got %v want %v", qreq(r), want)
	}
	// 第二段：bot 的第 2 轮，排在 carol 第 1 首之后、第 2 首之前
	mustBatch(t, r, clk, "u_bot", addOp("t1", "B"), addOp("t2", "B"))
	want = []string{"bot:s1", "bot:s2", "bot:s3", "carol:c1", "bot:t1", "bot:t2", "carol:c2"}
	if !eq(qreq(r), want) {
		t.Fatalf("got %v want %v", qreq(r), want)
	}
	// 往已有段落追加：接在段尾
	sid := r.Queue[0].SetID
	mustBatch(t, r, clk, "u_bot", addOp("s4", sid))
	want = []string{"bot:s1", "bot:s2", "bot:s3", "bot:s4", "carol:c1", "bot:t1", "bot:t2", "carol:c2"}
	if !eq(qreq(r), want) {
		t.Fatalf("got %v want %v", qreq(r), want)
	}
}

func TestPlayingSetKeepsItsTail(t *testing.T) {
	r, clk := mkRoom(t)
	grantDJ(t, r, clk, "u_bot", time.Hour)
	// 房间空闲：段落第一首立即开播，剩下的紧跟其后
	mustBatch(t, r, clk, "u_bot", addOp("s1", "A"), addOp("s2", "A"))
	if r.Current == nil || r.Current.Track.SourceID != "s1" {
		t.Fatal("s1 应开播")
	}
	// dave 是新用户，fair 规则本会排在最前；但正在播的段落剩下的歌要先播完
	enqueue(t, r, clk, "u_dave", "d1")
	want := []string{"bot:s2", "dave:d1"}
	if !eq(qreq(r), want) {
		t.Fatalf("got %v want %v", qreq(r), want)
	}
}

func TestOnlyDJCanMakeSets(t *testing.T) {
	r, clk := mkRoom(t)
	out, evts, err := r.ApplyBatch(actorOf(r, "u_carol"), []BatchOp{addOp("x", "A")}, "", false, clk.Now())
	if err != nil || out.Applied || evts != nil || out.Results[0].Err == nil || out.Results[0].Err.Code != CodeForbidden {
		t.Fatalf("非 DJ 建段落应失败: %+v %v", out, err)
	}
}

func TestBatchIsAtomic(t *testing.T) {
	r, clk := mkRoom(t)
	filler(t, r, clk)
	before := r.QueueVersion()
	rev := r.Revision
	// bot 平时上限 2：第三首超限，整批都不生效
	out, evts, err := r.ApplyBatch(actorOf(r, "u_bot"), []BatchOp{addOp("b1", ""), addOp("b2", ""), addOp("b3", "")}, "", false, clk.Now())
	if err != nil {
		t.Fatal(err)
	}
	if out.Applied || evts != nil {
		t.Fatal("有失败时不应生效")
	}
	if out.Results[2].Err == nil || out.Results[2].Err.Code != CodeQueueLimitExceeded || out.Results[0].Err != nil {
		t.Fatalf("结果不对: %+v", out.Results)
	}
	if out.Results[0].Entry != nil {
		t.Fatal("失败的批次不应返回条目")
	}
	if r.QueueVersion() != before || r.Revision != rev || len(r.Queue) != 0 {
		t.Fatal("房间状态应原样恢复")
	}
}

func TestBatchDryRunAndVersion(t *testing.T) {
	r, clk := mkRoom(t)
	filler(t, r, clk)
	v := r.QueueVersion()
	out, evts, err := r.ApplyBatch(actorOf(r, "u_carol"), []BatchOp{addOp("c1", ""), addOp("c2", "")}, v, true, clk.Now())
	if err != nil || out.Applied || evts != nil || len(out.Queue) != 2 {
		t.Fatalf("dry_run 应给出预览且不生效: %+v %v", out, err)
	}
	if len(r.Queue) != 0 || r.QueueVersion() != v {
		t.Fatal("dry_run 不应改变房间")
	}
	enqueue(t, r, clk, "u_dave", "d1")
	_, _, err = r.ApplyBatch(actorOf(r, "u_carol"), []BatchOp{addOp("c1", "")}, v, false, clk.Now())
	if de, ok := err.(*Error); !ok || de.Code != CodeStaleQueue {
		t.Fatalf("队列变了应返回 stale_queue: %v", err)
	}
}

func TestBatchRemoveOnlyOwn(t *testing.T) {
	r, clk := mkRoom(t)
	filler(t, r, clk)
	c := enqueue(t, r, clk, "u_carol", "c1")
	b := enqueue(t, r, clk, "u_bot", "b1")
	out, _, _ := r.ApplyBatch(actorOf(r, "u_bot"), []BatchOp{{Op: OpRemove, EntryID: b.ID}, {Op: OpRemove, EntryID: c.ID}}, "", false, clk.Now())
	if out.Applied || out.Results[1].Err.Code != CodeForbidden {
		t.Fatalf("不能删别人的歌: %+v", out.Results)
	}
	if len(r.Queue) != 2 {
		t.Fatal("整批不应生效")
	}
	// 先删再加：删掉腾出名额
	enqueue(t, r, clk, "u_bot", "b2")
	mustBatch(t, r, clk, "u_bot", BatchOp{Op: OpRemove, EntryID: b.ID}, addOp("b3", ""))
}

func TestReorderOwnKeepsOthersInPlace(t *testing.T) {
	r, clk := mkRoom(t)
	filler(t, r, clk)
	r.Settings.MaxPendingHuman = 10
	c1 := enqueue(t, r, clk, "u_carol", "c1")
	enqueue(t, r, clk, "u_dave", "d1")
	c2 := enqueue(t, r, clk, "u_carol", "c2")
	enqueue(t, r, clk, "u_dave", "d2")
	c3 := enqueue(t, r, clk, "u_carol", "c3")
	if _, err := r.ReorderOwn(actorOf(r, "u_carol"), []string{c3.ID, c1.ID, c2.ID}, clk.Now()); err != nil {
		t.Fatal(err)
	}
	want := []string{"carol:c3", "dave:d1", "carol:c1", "dave:d2", "carol:c2"}
	if !eq(qreq(r), want) {
		t.Fatalf("got %v want %v", qreq(r), want)
	}
	d := r.Queue[1]
	if _, err := r.ReorderOwn(actorOf(r, "u_carol"), []string{d.ID, c1.ID}, clk.Now()); err == nil {
		t.Fatal("不能重排别人的歌")
	}
}

func TestReorderCannotSplitSet(t *testing.T) {
	r, clk := mkRoom(t)
	filler(t, r, clk)
	grantDJ(t, r, clk, "u_bot", time.Hour)
	out := mustBatch(t, r, clk, "u_bot", addOp("s1", "A"), addOp("s2", "A"), addOp("x1", ""))
	s1, s2, x1 := out.Results[0].Entry, out.Results[1].Entry, out.Results[2].Entry
	// 段落内部调整可以
	if _, err := r.ReorderOwn(actorOf(r, "u_bot"), []string{s2.ID, s1.ID}, clk.Now()); err != nil {
		t.Fatal(err)
	}
	// 把单曲插进段落中间不行
	if _, err := r.ReorderOwn(actorOf(r, "u_bot"), []string{s2.ID, x1.ID, s1.ID}, clk.Now()); err == nil {
		t.Fatalf("不应拆散段落: %v", qreq(r))
	}
}

func TestSetLengthCap(t *testing.T) {
	r, clk := mkRoom(t)
	filler(t, r, clk)
	grantDJ(t, r, clk, "u_bot", time.Hour)
	var ops []BatchOp
	for i := 0; i <= MaxSetLen; i++ {
		ops = append(ops, addOp(trackID(i), "A"))
	}
	out, _, _ := r.ApplyBatch(actorOf(r, "u_bot"), ops, "", false, clk.Now())
	if out.Applied || out.Results[MaxSetLen].Err == nil {
		t.Fatal("段落超长应失败")
	}
}

func TestDJHandoverAndCoDJ(t *testing.T) {
	r, clk := mkRoom(t)
	grantDJ(t, r, clk, "u_bot", time.Hour)
	// 默认交接：u_bot 下台，reason=handover
	_, evts, err := r.GrantDJ(actorOf(r, "u_alice"), "u_carol", time.Hour, 0, false, clk.Now())
	if err != nil {
		t.Fatal(err)
	}
	if r.ActiveDJ("u_bot", clk.Now()) != nil || r.ActiveDJ("u_carol", clk.Now()) == nil {
		t.Fatal("应交接给 carol")
	}
	if len(evts) != 2 || evts[0].Type != "dj_ended" || evts[0].Payload["reason"] != "handover" || evts[0].Payload["to"] != "u_carol" {
		t.Fatalf("应先发 dj_ended(handover): %+v", evts)
	}
	// 续期自己不算交接
	if _, evts, _ := r.GrantDJ(actorOf(r, "u_alice"), "u_carol", 2*time.Hour, 0, false, clk.Now()); len(evts) != 1 {
		t.Fatalf("续期不应让别人下台: %+v", evts)
	}
	// 同时值班
	if _, _, err := r.GrantDJ(actorOf(r, "u_alice"), "u_bot", time.Hour, 0, true, clk.Now()); err != nil {
		t.Fatal(err)
	}
	if len(r.ActiveDJs(clk.Now())) != 2 {
		t.Fatal("co_dj 应两人同时值班")
	}
}
