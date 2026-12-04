package domain

import (
	"encoding/json"
	"testing"
	"time"
)

func TestPlaybackStateAndAdvance(t *testing.T) {
	t.Run("进度推算与 seek/pause/resume", func(t *testing.T) {
		r, clk := mkRoom(t)
		e := enqueue(t, r, clk, "u_dave", "t1")
		// 开播即 playing，进度 0
		if r.Status != StatusPlaying || r.Current.ID != e.ID {
			t.Fatalf("点歌后应立即开播: %+v", r.PlaybackView(clk.Now()))
		}
		clk.Add(30 * time.Second)
		if p := r.PositionAt(clk.Now()); p != 30 {
			t.Fatalf("30 秒后进度应为 30，得到 %v", p)
		}
		// seek 到 60
		if _, err := r.Seek(actorOf(r, "u_bob"), e.ID, 60, clk.Now()); err != nil {
			t.Fatal(err)
		}
		clk.Add(10 * time.Second)
		if p := r.PositionAt(clk.Now()); p != 70 {
			t.Fatalf("seek 后进度应为 70，得到 %v", p)
		}
		// pause 冻结
		if _, err := r.Pause(actorOf(r, "u_bob"), clk.Now()); err != nil {
			t.Fatal(err)
		}
		clk.Add(100 * time.Second)
		if p := r.PositionAt(clk.Now()); p != 70 {
			t.Fatalf("暂停后进度应冻结在 70，得到 %v", p)
		}
		// resume 从冻结点继续
		if _, err := r.Resume(actorOf(r, "u_bob"), clk.Now()); err != nil {
			t.Fatal(err)
		}
		clk.Add(5 * time.Second)
		if p := r.PositionAt(clk.Now()); p != 75 {
			t.Fatalf("继续后进度应为 75，得到 %v", p)
		}
	})

	t.Run("已知时长到点自动切歌（含宽限）", func(t *testing.T) {
		r, clk := mkRoom(t)
		d := 10.0
		// 时长 10 秒 + 宽限 3 秒
		if _, _, err := r.Enqueue(actorOf(r, "u_dave"), Track{Source: "fake", SourceID: "short", DurationSec: &d}, "", clk.Now()); err != nil {
			t.Fatal(err)
		}
		cur := r.Current.ID
		clk.Add(12 * time.Second)
		if evs := r.Tick(clk.Now()); len(evs) != 0 {
			t.Fatal("未到宽限期不应切歌")
		}
		if r.Current == nil || r.Current.ID != cur {
			t.Fatal("不应已切歌")
		}
		clk.Add(2 * time.Second) // 共 14 秒 ≥ 10+3
		evs := r.Tick(clk.Now())
		if r.Current != nil {
			t.Fatal("到点应切歌（队列空 → idle）")
		}
		if len(evs) == 0 || evs[0].Type != "playback_advanced" {
			t.Fatalf("应有 playback_advanced 事件: %+v", evs)
		}
		if r.Status != StatusIdle {
			t.Fatal("切完最后一首应 idle")
		}
		if len(r.History) != 1 {
			t.Fatal("应写入历史")
		}
	})

	t.Run("队列有下一首时自动切到下一首", func(t *testing.T) {
		r, clk := mkRoom(t)
		d := 5.0
		if _, _, err := r.Enqueue(actorOf(r, "u_dave"), Track{Source: "fake", SourceID: "s1", DurationSec: &d}, "", clk.Now()); err != nil {
			t.Fatal(err)
		}
		enqueue(t, r, clk, "u_carol", "s2")
		clk.Add(10 * time.Second)
		if evs := r.Tick(clk.Now()); len(evs) == 0 {
			t.Fatal("应切歌")
		}
		if r.Current == nil || r.Current.Track.SourceID != "s2" {
			t.Fatalf("应切到 s2，得到 %+v", r.Current)
		}
		if r.Status != StatusPlaying {
			t.Fatal("应处于播放中")
		}
	})

	t.Run("时长未知：等播完上报，重复上报幂等（stale_entry）", func(t *testing.T) {
		r, clk := mkRoom(t)
		unk := Track{Source: "fake", SourceID: "live", DurationSec: nil}
		if _, _, err := r.Enqueue(actorOf(r, "u_dave"), unk, "", clk.Now()); err != nil {
			t.Fatal(err)
		}
		enqueue(t, r, clk, "u_carol", "next")
		cur := r.Current.ID
		clk.Add(600 * time.Second)
		if evs := r.Tick(clk.Now()); len(evs) != 0 {
			t.Fatal("时长未知不应自动切歌")
		}
		if _, err := r.ReportCompleted(actorOf(r, "u_carol"), cur, clk.Now()); err != nil {
			t.Fatal(err)
		}
		if r.Current == nil || r.Current.Track.SourceID != "next" {
			t.Fatal("上报后应切到下一首")
		}
		// 同一条目重复上报：已是旧条目 → stale_entry，不连切
		if _, err := r.ReportCompleted(actorOf(r, "u_carol"), cur, clk.Now()); err == nil {
			t.Fatal("重复上报应返回 stale_entry")
		} else if err.(*Error).Code != CodeStaleEntry {
			t.Fatalf("期望 stale_entry，得到 %v", err)
		}
		if r.Current == nil || r.Current.Track.SourceID != "next" {
			t.Fatal("重复上报不得再切一首")
		}
	})

	t.Run("切最后一首后 idle，再点歌立即开播", func(t *testing.T) {
		r, clk := mkRoom(t)
		e := enqueue(t, r, clk, "u_dave", "t1")
		if _, err := r.Skip(actorOf(r, "u_bob"), e.ID, clk.Now()); err != nil {
			t.Fatal(err)
		}
		if r.Status != StatusIdle {
			t.Fatal("应 idle")
		}
		enqueue(t, r, clk, "u_carol", "t2")
		if r.Status != StatusPlaying || r.Current == nil {
			t.Fatal("idle 后点歌应立即开播")
		}
	})

	t.Run("状态 JSON 往返后进度推算不变（重启恢复的基础）", func(t *testing.T) {
		r, clk := mkRoom(t)
		enqueue(t, r, clk, "u_dave", "t1")
		clk.Add(45 * time.Second)
		before := r.PositionAt(clk.Now())

		data, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		var r2 Room
		if err := json.Unmarshal(data, &r2); err != nil {
			t.Fatal(err)
		}
		after := r2.PositionAt(clk.Now())
		if before != after {
			t.Fatalf("往返后进度应一致: %v vs %v", before, after)
		}
		// 往返后的房间仍能正常切歌
		clk.Add(time.Hour)
		if r2.Current == nil || len(r2.Tick(clk.Now())) == 0 {
			t.Fatal("恢复后到点仍应自动切歌")
		}
	})

	t.Run("NextAdvanceAt 与暂停", func(t *testing.T) {
		r, clk := mkRoom(t)
		enqueue(t, r, clk, "u_dave", "t1")
		at, ok := r.NextAdvanceAt()
		if !ok {
			t.Fatal("应可计算自动切歌时刻")
		}
		if want := clk.Now().Add(183 * time.Second); !at.Equal(want) {
			t.Fatalf("应到点时刻 = 开播 + 180 + 宽限 3，得到 %v want %v", at, want)
		}
		if _, err := r.Pause(actorOf(r, "u_bob"), clk.Now()); err != nil {
			t.Fatal(err)
		}
		if _, ok := r.NextAdvanceAt(); ok {
			t.Fatal("暂停时不应有自动切歌")
		}
	})

	t.Run("revision 严格递增且事件带 revision", func(t *testing.T) {
		r, clk := mkRoom(t)
		enqueue(t, r, clk, "u_dave", "t1")
		enqueue(t, r, clk, "u_carol", "t2")
		evs1, err := r.Skip(actorOf(r, "u_bob"), r.Current.ID, clk.Now())
		if err != nil {
			t.Fatal(err)
		}
		var last int64
		for _, ev := range evs1 {
			if ev.Revision <= last {
				t.Fatalf("事件 revision 应严格递增: %+v", evs1)
			}
			last = ev.Revision
		}
		if last != r.Revision {
			t.Fatalf("最后的 revision 应等于房间 revision")
		}
	})

	t.Run("presence 变化触发投票重算", func(t *testing.T) {
		r, clk := mkRoom(t)
		enqueue(t, r, clk, "u_dave", "t1")
		enqueue(t, r, clk, "u_carol", "t2")
		cur := r.Current.ID
		// 5 人在线，门槛 3；carol 和 dave 投了两票，alice 离线 → 门槛降到 1 → 切歌
		if _, _, err := r.CastVote(actorOf(r, "u_carol"), cur, VoteKindSkip, 5, clk.Now()); err != nil {
			t.Fatal(err)
		}
		if _, _, err := r.CastVote(actorOf(r, "u_dave"), cur, VoteKindSkip, 5, clk.Now()); err != nil {
			t.Fatal(err)
		}
		if r.Current == nil || r.Current.ID != cur {
			t.Fatal("此时不应切歌")
		}
		evs := r.PresenceChanged([]string{"u_carol", "u_dave"}, 2, clk.Now())
		if r.Current == nil || r.Current.ID == cur {
			t.Fatalf("presence 重算门槛（2 人 → 门槛 1）后应切歌")
		}
		if len(evs) == 0 {
			t.Fatal("应产生事件")
		}
	})
}

func TestNextAdvanceAfterSeek(t *testing.T) {
	// 回归：seek 之后自动切歌时刻必须从基准进度算起，
	// 而不是 base_at + 整首歌时长。
	r, clk := mkRoom(t)
	enqueue(t, r, clk, "u_dave", "t1") // 时长 180，宽限 3
	clk.Add(10 * time.Second)
	if _, err := r.Seek(actorOf(r, "u_bob"), r.Current.ID, 170, clk.Now()); err != nil {
		t.Fatal(err)
	}
	at, ok := r.NextAdvanceAt()
	if !ok {
		t.Fatal("seek 后仍应可计算自动切歌时刻")
	}
	if want := clk.Now().Add(13 * time.Second); !at.Equal(want) {
		t.Fatalf("seek 到 170 后应在 13 秒后到点，得到 %v want %v", at, want)
	}
}

// 事件 payload 携带渲染通知所需的歌名/操作者/票数。
func TestEventPayloadCarriesTrackAndVotes(t *testing.T) {
	r, clk := mkRoom(t)
	enqueue(t, r, clk, "u_dave", "payload_track") // 开播
	cur := r.Current.ID

	t.Run("Pause/Resume 带 by 与进度", func(t *testing.T) {
		evts, err := r.Pause(actorOf(r, "u_bob"), clk.Now())
		if err != nil {
			t.Fatal(err)
		}
		if evts[0].Payload["by"] != "u_bob" || evts[0].Payload["position_sec"] == nil {
			t.Fatalf("playback_paused 缺字段: %v", evts[0].Payload)
		}
		evts, err = r.Resume(actorOf(r, "u_bob"), clk.Now())
		if err != nil || evts[0].Payload["by"] != "u_bob" {
			t.Fatalf("playback_resumed 缺 by: %v", evts)
		}
	})

	t.Run("Skip 带 track", func(t *testing.T) {
		evts, err := r.Skip(actorOf(r, "u_bob"), cur, clk.Now())
		if err != nil {
			t.Fatal(err)
		}
		if evts[0].Payload["track"].(Track).Title != "T"+"payload_track" {
			t.Fatalf("playback_skipped 缺 track: %v", evts[0].Payload)
		}
	})

	t.Run("投票切歌带 track 与 votes", func(t *testing.T) {
		enqueue(t, r, clk, "u_carol", "vote_track")
		cur2 := r.Current.ID
		_, ev1, err := r.CastVote(actorOf(r, "u_carol"), cur2, VoteKindUnplayable, 1, clk.Now())
		if err != nil {
			t.Fatal(err)
		}
		var skip Event
		for _, ev := range ev1 {
			if ev.Type == "playback_skipped" {
				skip = ev
			}
		}
		if skip.Type != "playback_skipped" {
			t.Fatal("应产生切歌事件")
		}
		if skip.Payload["track"].(Track).SourceID != "vote_track" {
			t.Fatalf("切歌事件缺 track: %v", skip.Payload)
		}
		v, ok := skip.Payload["votes"].(map[string]any)
		if !ok || v["count"] != 1 || v["threshold"] != 1 {
			t.Fatalf("切歌事件缺 votes: %v", skip.Payload)
		}
	})

	t.Run("Tick 自动切歌带 track", func(t *testing.T) {
		enqueue(t, r, clk, "u_dave", "tick_track") // 投票切歌后房间 idle，先点一首
		clk.Add(200 * time.Second)                 // 当前歌时长 180s + 宽限 3s，已到点
		evts := r.Tick(clk.Now())
		var adv Event
		for _, ev := range evts {
			if ev.Type == "playback_advanced" {
				adv = ev
			}
		}
		if adv.Type == "" || adv.Payload["track"] == nil {
			t.Fatalf("playback_advanced 缺 track: %v", adv)
		}
	})

	t.Run("撤回带 track", func(t *testing.T) {
		enqueue(t, r, clk, "u_dave", "filler_retract")
		entry := enqueue(t, r, clk, "u_carol", "retract_track")
		evts, err := r.Retract(actorOf(r, "u_carol"), entry.ID, clk.Now())
		if err != nil {
			t.Fatal(err)
		}
		if evts[0].Payload["track"].(Track).SourceID != "retract_track" {
			t.Fatalf("entry_retracted 缺 track: %v", evts[0].Payload)
		}
	})
}
