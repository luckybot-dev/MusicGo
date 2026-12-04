package domain

import (
	"math"
	"testing"
	"time"
)

// qreq 返回队列的点歌人序列，便于断言顺序。
func qreq(r *Room) []string {
	out := []string{}
	for _, e := range r.Queue {
		out = append(out, e.RequestedBy[len("u_"):]+":"+e.Track.SourceID)
	}
	return out
}

func eq(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestFairOrdering(t *testing.T) {
	t.Run("纯轮转：每人轮流一首", func(t *testing.T) {
		r, clk := mkRoom(t)
		filler(t, r, clk)
		// 三个用户依次点 2 首：A A B B C C 按到达顺序
		enqueue(t, r, clk, "u_alice", "a1")
		enqueue(t, r, clk, "u_bob", "b1")
		enqueue(t, r, clk, "u_carol", "c1")
		enqueue(t, r, clk, "u_alice", "a2")
		enqueue(t, r, clk, "u_bob", "b2")
		enqueue(t, r, clk, "u_carol", "c2")
		want := []string{"alice:a1", "bob:b1", "carol:c1", "alice:a2", "bob:b2", "carol:c2"}
		if !eq(qreq(r), want) {
			t.Fatalf("轮转序错误: %v, want %v", qreq(r), want)
		}
	})

	t.Run("乱序到达仍收敛到轮转", func(t *testing.T) {
		r, clk := mkRoom(t)
		filler(t, r, clk)
		enqueue(t, r, clk, "u_alice", "a1")
		enqueue(t, r, clk, "u_alice", "a2")
		enqueue(t, r, clk, "u_alice", "a3")
		enqueue(t, r, clk, "u_bob", "b1") // bob 的第一首应插在 a1 之后、a2 之前
		want := []string{"alice:a1", "bob:b1", "alice:a2", "alice:a3"}
		if !eq(qreq(r), want) {
			t.Fatalf("got %v want %v", qreq(r), want)
		}
		enqueue(t, r, clk, "u_carol", "c1")
		want = []string{"alice:a1", "bob:b1", "carol:c1", "alice:a2", "alice:a3"}
		if !eq(qreq(r), want) {
			t.Fatalf("got %v want %v", qreq(r), want)
		}
		enqueue(t, r, clk, "u_bob", "b2")
		want = []string{"alice:a1", "bob:b1", "carol:c1", "alice:a2", "bob:b2", "alice:a3"}
		if !eq(qreq(r), want) {
			t.Fatalf("got %v want %v", qreq(r), want)
		}
	})

	t.Run("撤回后重算仍然公平", func(t *testing.T) {
		r, clk := mkRoom(t)
		filler(t, r, clk)
		e1 := enqueue(t, r, clk, "u_alice", "a1")
		enqueue(t, r, clk, "u_bob", "b1")
		enqueue(t, r, clk, "u_bob", "b2")
		// alice 撤回自己的第一首
		if _, err := r.Retract(actorOf(r, "u_alice"), e1.ID, clk.Now()); err != nil {
			t.Fatal(err)
		}
		enqueue(t, r, clk, "u_alice", "a2")
		want := []string{"bob:b1", "alice:a2", "bob:b2"}
		if !eq(qreq(r), want) {
			t.Fatalf("got %v want %v", qreq(r), want)
		}
	})

	t.Run("人工调整不被后续点歌打乱", func(t *testing.T) {
		r, clk := mkRoom(t)
		filler(t, r, clk)
		enqueue(t, r, clk, "u_alice", "a1")
		enqueue(t, r, clk, "u_bob", "b1")
		enqueue(t, r, clk, "u_carol", "c1")
		// admin 把 carol 的歌挪到最前
		var cid string
		for _, e := range r.Queue {
			if e.RequestedBy == "u_carol" {
				cid = e.ID
			}
		}
		if _, err := r.MoveEntry(actorOf(r, "u_bob"), cid, 0, clk.Now()); err != nil {
			t.Fatal(err)
		}
		if !eq(qreq(r), []string{"carol:c1", "alice:a1", "bob:b1"}) {
			t.Fatalf("人工调整失败: %v", qreq(r))
		}
		// bob 再点一首：新歌插入不得移动任何已有条目
		enqueue(t, r, clk, "u_bob", "b2")
		got := qreq(r)
		if !eq(got, []string{"carol:c1", "alice:a1", "bob:b1", "bob:b2"}) {
			t.Fatalf("人工顺序被打乱: %v", got)
		}
	})

	t.Run("fifo 模式先来先播", func(t *testing.T) {
		r, clk := mkRoom(t)
		mode := OrderFIFO
		if _, err := r.UpdateSettings(actorOf(r, "u_alice"), SettingsPatch{OrderMode: &mode}, clk.Now()); err != nil {
			t.Fatal(err)
		}
		filler(t, r, clk)
		enqueue(t, r, clk, "u_alice", "a1")
		enqueue(t, r, clk, "u_alice", "a2")
		enqueue(t, r, clk, "u_bob", "b1")
		want := []string{"alice:a1", "alice:a2", "bob:b1"}
		if !eq(qreq(r), want) {
			t.Fatalf("got %v want %v", qreq(r), want)
		}
	})
}

func TestQueueLimits(t *testing.T) {
	t.Run("human 默认上限 5", func(t *testing.T) {
		r, clk := mkRoom(t)
		filler(t, r, clk)
		for i := 0; i < 5; i++ {
			enqueue(t, r, clk, "u_carol", trackID(i))
		}
		_, _, err := r.Enqueue(actorOf(r, "u_carol"), track(trackID(5), nil), "", clk.Now())
		if err == nil || err.(*Error).Code != CodeQueueLimitExceeded {
			t.Fatalf("应超上限: %v", err)
		}
	})

	t.Run("agent 默认上限 2", func(t *testing.T) {
		r, clk := mkRoom(t)
		filler(t, r, clk)
		enqueue(t, r, clk, "u_bot", trackID(0))
		enqueue(t, r, clk, "u_bot", trackID(1))
		_, _, err := r.Enqueue(actorOf(r, "u_bot"), track(trackID(2), nil), "", clk.Now())
		if err == nil || err.(*Error).Code != CodeQueueLimitExceeded {
			t.Fatalf("agent 应超上限: %v", err)
		}
	})

	t.Run("human owner/admin 不受限", func(t *testing.T) {
		r, clk := mkRoom(t)
		filler(t, r, clk)
		for i := 0; i < 7; i++ {
			enqueue(t, r, clk, "u_alice", trackID(i))
		}
		if r.pendingCount("u_alice") != 7 {
			t.Fatal("owner human 应不受限")
		}
	})

	t.Run("agent admin 仍受限", func(t *testing.T) {
		r, clk := mkRoom(t)
		filler(t, r, clk)
		add(t, r, clk, "u_eve", "eve", KindAgent, RoleAdmin)
		enqueue(t, r, clk, "u_eve", trackID(0))
		enqueue(t, r, clk, "u_eve", trackID(1))
		_, _, err := r.Enqueue(actorOf(r, "u_eve"), track(trackID(2), nil), "", clk.Now())
		if err == nil || err.(*Error).Code != CodeQueueLimitExceeded {
			t.Fatalf("agent admin 不应有特权: %v", err)
		}
	})

	t.Run("房间可改上限", func(t *testing.T) {
		r, clk := mkRoom(t)
		one := 1
		if _, err := r.UpdateSettings(actorOf(r, "u_alice"), SettingsPatch{MaxPendingHuman: &one}, clk.Now()); err != nil {
			t.Fatal(err)
		}
		filler(t, r, clk)
		enqueue(t, r, clk, "u_carol", trackID(0))
		_, _, err := r.Enqueue(actorOf(r, "u_carol"), track(trackID(1), nil), "", clk.Now())
		if err == nil || err.(*Error).Code != CodeQueueLimitExceeded {
			t.Fatalf("应受新上限约束: %v", err)
		}
	})

	t.Run("正在播的不计入 pending 上限", func(t *testing.T) {
		r, clk := mkRoom(t)
		one := 1
		if _, err := r.UpdateSettings(actorOf(r, "u_alice"), SettingsPatch{MaxPendingHuman: &one}, clk.Now()); err != nil {
			t.Fatal(err)
		}
		enqueue(t, r, clk, "u_carol", "t1") // 立即开播，pending=0
		enqueue(t, r, clk, "u_carol", "t2") // pending=1，应成功
		_, _, err := r.Enqueue(actorOf(r, "u_carol"), track("t3", nil), "", clk.Now())
		if err == nil || err.(*Error).Code != CodeQueueLimitExceeded {
			t.Fatalf("第三首应超上限: %v", err)
		}
	})
}

func TestDuplicateEnqueue(t *testing.T) {
	r, clk := mkRoom(t)
	filler(t, r, clk)
	enqueue(t, r, clk, "u_carol", "t1")
	enqueue(t, r, clk, "u_dave", "t2")
	_, _, err := r.Enqueue(actorOf(r, "u_dave"), track("t1", nil), "", clk.Now())
	if err == nil || err.(*Error).Code != CodeDuplicateTrack {
		t.Fatalf("重复点歌应拒绝: %v", err)
	}
	de := err.(*Error)
	if de.Details["existing_entry"] == nil {
		t.Fatal("应返回已有条目")
	}
	// 不同 source 同 id 不算重复
	if _, _, err := r.Enqueue(actorOf(r, "u_dave"), Track{Source: "youtube", SourceID: "t1", DurationSec: nil}, "", clk.Now()); err != nil {
		t.Fatalf("不同音源不应视为重复: %v", err)
	}
}

func trackID(i int) string {
	return "id" + string(rune('A'+i))
}

// filler 先占住当前播放，让后续点歌留在 pending 队列里供断言顺序。
func filler(t *testing.T, r *Room, clk *fakeClock) {
	t.Helper()
	enqueue(t, r, clk, "u_alice", "FILLER")
}

func TestKickRemovesPendingEntries(t *testing.T) {
	r, clk := mkRoom(t)
	filler(t, r, clk)                   // alice 占住当前播放
	enqueue(t, r, clk, "u_carol", "k1") // carol pending
	enqueue(t, r, clk, "u_carol", "k2")
	enqueue(t, r, clk, "u_dave", "d1") // dave pending（不应被波及）
	if _, err := r.Kick(actorOf(r, "u_alice"), "u_carol", clk.Now()); err != nil {
		t.Fatal(err)
	}
	if len(r.Queue) != 1 || r.Queue[0].Track.SourceID != "d1" {
		t.Fatalf("carol 的 pending 应被移除，dave 的应保留: %v", qreq(r))
	}
	// 被踢者失去成员身份
	if r.Member("u_carol") != nil {
		t.Fatal("carol 应已被移出成员")
	}
	// 当前播放不受影响
	if r.Current == nil {
		t.Fatal("正在播的歌不受踢人影响")
	}
}

// 时长超限/非法值在入队时被拒（防止 Duration 溢出与 CPU 空转）。
func TestEnqueueRejectsInvalidDuration(t *testing.T) {
	r, clk := mkRoom(t)
	cases := []struct {
		name string
		dur  float64
	}{
		{"负数", -5},
		{"零", 0},
		{"超7天", MaxTrackDurationSec + 1},
		{"天文数字", 1e18},
		{"NaN", math.NaN()},
		{"Inf", math.Inf(1)},
	}
	for _, c := range cases {
		d := c.dur
		_, _, err := r.Enqueue(actorOf(r, "u_carol"), Track{Source: "fake", SourceID: c.name, DurationSec: &d}, "", clk.Now())
		if err == nil || err.(*Error).Code != CodeInvalidRequest {
			t.Fatalf("%s 时长应被拒绝: %v", c.name, err)
		}
	}
	// 合法边界：正好 7 天
	d := float64(MaxTrackDurationSec)
	if _, _, err := r.Enqueue(actorOf(r, "u_carol"), Track{Source: "fake", SourceID: "max", DurationSec: &d}, "", clk.Now()); err != nil {
		t.Fatalf("7 天边界应允许: %v", err)
	}
	// 合法时长下 NextAdvanceAt 不溢出
	at, ok := r.NextAdvanceAt()
	if !ok {
		t.Fatal("playing + 已知时长应可计算到点时刻")
	}
	if want := clk.Now().Add(time.Duration((MaxTrackDurationSec + 3) * float64(time.Second))); !at.Equal(want) {
		t.Fatalf("到点时刻应为 base+时长+宽限: %v want %v", at, want)
	}
}
