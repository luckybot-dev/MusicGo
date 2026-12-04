package domain

import (
	"testing"
	"time"
)

// ---- 测试脚手架 ----

type fakeClock struct{ t time.Time }

func (c *fakeClock) Now() time.Time { return c.t }
func (c *fakeClock) Add(d time.Duration) *fakeClock {
	c.t = c.t.Add(d)
	return c
}

func newClock() *fakeClock { return &fakeClock{t: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)} }

// mkRoom 建房：alice=human owner，bob=human admin，carol/dave=human member，bot=agent member。
func mkRoom(t *testing.T) (*Room, *fakeClock) {
	t.Helper()
	clk := newClock()
	r, _, err := CreateRoom(Actor{UserID: "u_alice", Name: "alice", Kind: KindHuman}, "r_x", "测试房", clk.Now())
	if err != nil {
		t.Fatal(err)
	}
	add(t, r, clk, "u_bob", "bob", KindHuman, RoleAdmin)
	add(t, r, clk, "u_carol", "carol", KindHuman, RoleMember)
	add(t, r, clk, "u_dave", "dave", KindHuman, RoleMember)
	add(t, r, clk, "u_bot", "bot", KindAgent, RoleMember)
	// bob/carol/dave/bot 通过直接设置 Members 加入（绕过邀请码，测试专注权限本身）
	return r, clk
}

func add(t *testing.T, r *Room, clk *fakeClock, id, name, kind, role string) {
	t.Helper()
	r.Members[id] = &Member{UserID: id, Name: name, Kind: kind, Role: role, JoinedAt: clk.Now()}
	r.MemberOrder = append(r.MemberOrder, id)
}

func actorOf(r *Room, id string) Actor { return r.Actor(id) }

func track(id string, dur *float64) Track {
	d := 180.0
	if dur != nil {
		d = *dur
	}
	return Track{Source: "fake", SourceID: id, Title: "T" + id, Artist: "A", DurationSec: &d, Capabilities: Capabilities{BackgroundPlayback: true}}
}

func enqueue(t *testing.T, r *Room, clk *fakeClock, userID, trackID string) *Entry {
	t.Helper()
	e, _, err := r.Enqueue(actorOf(r, userID), track(trackID, nil), "", clk.Now())
	if err != nil {
		t.Fatalf("enqueue %s %s: %v", userID, trackID, err)
	}
	return e
}

// ---- 权限矩阵表格式测试 ----

func TestPermissionMatrix(t *testing.T) {
	cases := []struct {
		name  string
		user  string // u_alice(owner/human) u_bob(admin/human) u_carol(member/human) u_bot(member/agent) u_eve(admin/agent) u_zoe(非成员)
		setup func(*testing.T, *Room, *fakeClock)
		op    func(*testing.T, *Room, *fakeClock) error
		want  string // "" = 允许；否则期望的错误码
	}{
		{"owner 点歌", "u_alice", nil, func(t *testing.T, r *Room, c *fakeClock) error {
			_, _, err := r.Enqueue(actorOf(r, "u_alice"), track("t1", nil), "", c.Now())
			return err
		}, ""},

		{"member 点歌", "u_carol", nil, func(t *testing.T, r *Room, c *fakeClock) error {
			_, _, err := r.Enqueue(actorOf(r, "u_carol"), track("t1", nil), "", c.Now())
			return err
		}, ""},

		{"agent member 点歌", "u_bot", nil, func(t *testing.T, r *Room, c *fakeClock) error {
			_, _, err := r.Enqueue(actorOf(r, "u_bot"), track("t1", nil), "", c.Now())
			return err
		}, ""},

		{"非成员点歌被拒", "u_zoe", nil, func(t *testing.T, r *Room, c *fakeClock) error {
			_, _, err := r.Enqueue(actorOf(r, "u_zoe"), track("t1", nil), "", c.Now())
			return err
		}, CodeForbidden},

		{"member 撤回自己的", "u_carol", func(t *testing.T, r *Room, c *fakeClock) {
			enqueue(t, r, c, "u_dave", "t0") // 先占住当前播放
			enqueue(t, r, c, "u_carol", "t1")
			enqueue(t, r, c, "u_dave", "t2")
		}, func(t *testing.T, r *Room, c *fakeClock) error {
			var id string
			for _, e := range r.Queue {
				if e.RequestedBy == "u_carol" {
					id = e.ID
				}
			}
			_, err := r.Retract(actorOf(r, "u_carol"), id, c.Now())
			return err
		}, ""},

		{"member 撤回别人的被拒", "u_carol", func(t *testing.T, r *Room, c *fakeClock) {
			enqueue(t, r, c, "u_dave", "t1")
			enqueue(t, r, c, "u_dave", "t2")
		}, func(t *testing.T, r *Room, c *fakeClock) error {
			_, err := r.Retract(actorOf(r, "u_carol"), r.Queue[0].ID, c.Now())
			return err
		}, CodeForbidden},

		{"admin 撤回别人的", "u_bob", func(t *testing.T, r *Room, c *fakeClock) {
			enqueue(t, r, c, "u_dave", "t1")
			enqueue(t, r, c, "u_dave", "t2")
		}, func(t *testing.T, r *Room, c *fakeClock) error {
			_, err := r.Retract(actorOf(r, "u_bob"), r.Queue[0].ID, c.Now())
			return err
		}, ""},

		{"member 调整顺序被拒", "u_carol", func(t *testing.T, r *Room, c *fakeClock) {
			enqueue(t, r, c, "u_dave", "t1")
			enqueue(t, r, c, "u_dave", "t2")
		}, func(t *testing.T, r *Room, c *fakeClock) error {
			_, err := r.MoveEntry(actorOf(r, "u_carol"), r.Queue[0].ID, 1, c.Now())
			return err
		}, CodeForbidden},

		{"admin 调整顺序", "u_bob", func(t *testing.T, r *Room, c *fakeClock) {
			enqueue(t, r, c, "u_dave", "t1")
			enqueue(t, r, c, "u_dave", "t2")
		}, func(t *testing.T, r *Room, c *fakeClock) error {
			_, err := r.MoveEntry(actorOf(r, "u_bob"), r.Queue[0].ID, 1, c.Now())
			return err
		}, ""},

		{"member 直接切别人的歌被拒", "u_carol", func(t *testing.T, r *Room, c *fakeClock) {
			enqueue(t, r, c, "u_dave", "t1")
		}, func(t *testing.T, r *Room, c *fakeClock) error {
			_, err := r.Skip(actorOf(r, "u_carol"), r.Current.ID, c.Now())
			return err
		}, CodeForbidden},

		{"点歌人切自己正在播的歌", "u_dave", func(t *testing.T, r *Room, c *fakeClock) {
			enqueue(t, r, c, "u_dave", "t1")
		}, func(t *testing.T, r *Room, c *fakeClock) error {
			_, err := r.Skip(actorOf(r, "u_dave"), r.Current.ID, c.Now())
			return err
		}, ""},

		{"admin 直接切歌", "u_bob", func(t *testing.T, r *Room, c *fakeClock) {
			enqueue(t, r, c, "u_dave", "t1")
		}, func(t *testing.T, r *Room, c *fakeClock) error {
			_, err := r.Skip(actorOf(r, "u_bob"), r.Current.ID, c.Now())
			return err
		}, ""},

		{"agent admin 也可直接切歌", "u_eve", func(t *testing.T, r *Room, c *fakeClock) {
			add(t, r, c, "u_eve", "eve", KindAgent, RoleAdmin)
			enqueue(t, r, c, "u_dave", "t1")
		}, func(t *testing.T, r *Room, c *fakeClock) error {
			_, err := r.Skip(actorOf(r, "u_eve"), r.Current.ID, c.Now())
			return err
		}, ""},

		{"member 暂停被拒", "u_carol", func(t *testing.T, r *Room, c *fakeClock) {
			enqueue(t, r, c, "u_dave", "t1")
		}, func(t *testing.T, r *Room, c *fakeClock) error {
			_, err := r.Pause(actorOf(r, "u_carol"), c.Now())
			return err
		}, CodeForbidden},

		{"admin 暂停", "u_bob", func(t *testing.T, r *Room, c *fakeClock) {
			enqueue(t, r, c, "u_dave", "t1")
		}, func(t *testing.T, r *Room, c *fakeClock) error {
			_, err := r.Pause(actorOf(r, "u_bob"), c.Now())
			return err
		}, ""},

		{"member 跳转进度被拒", "u_carol", func(t *testing.T, r *Room, c *fakeClock) {
			enqueue(t, r, c, "u_dave", "t1")
		}, func(t *testing.T, r *Room, c *fakeClock) error {
			_, err := r.Seek(actorOf(r, "u_carol"), r.Current.ID, 10, c.Now())
			return err
		}, CodeForbidden},

		{"member 改设置被拒", "u_carol", nil, func(t *testing.T, r *Room, c *fakeClock) error {
			_, err := r.UpdateSettings(actorOf(r, "u_carol"), SettingsPatch{}, c.Now())
			return err
		}, CodeForbidden},

		{"admin 改设置被拒", "u_bob", nil, func(t *testing.T, r *Room, c *fakeClock) error {
			_, err := r.UpdateSettings(actorOf(r, "u_bob"), SettingsPatch{}, c.Now())
			return err
		}, CodeForbidden},

		{"owner 改设置", "u_alice", nil, func(t *testing.T, r *Room, c *fakeClock) error {
			_, err := r.UpdateSettings(actorOf(r, "u_alice"), SettingsPatch{}, c.Now())
			return err
		}, ""},

		{"admin 踢人被拒", "u_bob", nil, func(t *testing.T, r *Room, c *fakeClock) error {
			_, err := r.Kick(actorOf(r, "u_bob"), "u_dave", c.Now())
			return err
		}, CodeForbidden},

		{"owner 踢人", "u_alice", nil, func(t *testing.T, r *Room, c *fakeClock) error {
			_, err := r.Kick(actorOf(r, "u_alice"), "u_dave", c.Now())
			return err
		}, ""},

		{"admin 任免 admin 被拒", "u_bob", nil, func(t *testing.T, r *Room, c *fakeClock) error {
			_, err := r.SetRole(actorOf(r, "u_bob"), "u_carol", RoleAdmin, c.Now())
			return err
		}, CodeForbidden},

		{"admin 重置邀请码被拒", "u_bob", nil, func(t *testing.T, r *Room, c *fakeClock) error {
			_, _, err := r.ResetInvite(actorOf(r, "u_bob"), c.Now())
			return err
		}, CodeForbidden},

		{"admin 转让房间被拒", "u_bob", nil, func(t *testing.T, r *Room, c *fakeClock) error {
			_, err := r.TransferOwner(actorOf(r, "u_bob"), "u_carol", c.Now())
			return err
		}, CodeForbidden},

		{"admin 绑定外部会话", "u_bob", nil, func(t *testing.T, r *Room, c *fakeClock) error {
			_, err := r.AddBinding(actorOf(r, "u_bob"), "feishu", "oc_1", c.Now())
			return err
		}, ""},

		{"member 绑定外部会话被拒", "u_carol", nil, func(t *testing.T, r *Room, c *fakeClock) error {
			_, err := r.AddBinding(actorOf(r, "u_carol"), "feishu", "oc_1", c.Now())
			return err
		}, CodeForbidden},

		{"member 播完上报", "u_carol", func(t *testing.T, r *Room, c *fakeClock) {
			enqueue(t, r, c, "u_dave", "t1")
		}, func(t *testing.T, r *Room, c *fakeClock) error {
			_, err := r.ReportCompleted(actorOf(r, "u_carol"), r.Current.ID, c.Now())
			return err
		}, ""},

		{"非成员播完上报被拒", "u_zoe", func(t *testing.T, r *Room, c *fakeClock) {
			enqueue(t, r, c, "u_dave", "t1")
		}, func(t *testing.T, r *Room, c *fakeClock) error {
			_, err := r.ReportCompleted(actorOf(r, "u_zoe"), r.Current.ID, c.Now())
			return err
		}, CodeForbidden},

		{"owner 任免 admin", "u_alice", nil, func(t *testing.T, r *Room, c *fakeClock) error {
			_, err := r.SetRole(actorOf(r, "u_alice"), "u_carol", RoleAdmin, c.Now())
			return err
		}, ""},

		{"owner 转让房间", "u_alice", nil, func(t *testing.T, r *Room, c *fakeClock) error {
			_, err := r.TransferOwner(actorOf(r, "u_alice"), "u_carol", c.Now())
			return err
		}, ""},

		{"owner 重置邀请码", "u_alice", nil, func(t *testing.T, r *Room, c *fakeClock) error {
			_, _, err := r.ResetInvite(actorOf(r, "u_alice"), c.Now())
			return err
		}, ""},

		{"admin 继续播放", "u_bob", func(t *testing.T, r *Room, c *fakeClock) {
			enqueue(t, r, c, "u_dave", "t1")
			if _, err := r.Pause(actorOf(r, "u_bob"), c.Now()); err != nil {
				t.Fatal(err)
			}
		}, func(t *testing.T, r *Room, c *fakeClock) error {
			_, err := r.Resume(actorOf(r, "u_bob"), c.Now())
			return err
		}, ""},

		{"非成员暂停被拒", "u_zoe", func(t *testing.T, r *Room, c *fakeClock) {
			enqueue(t, r, c, "u_dave", "t1")
		}, func(t *testing.T, r *Room, c *fakeClock) error {
			_, err := r.Pause(actorOf(r, "u_zoe"), c.Now())
			return err
		}, CodeForbidden},

		{"agent 投票不计票", "u_bot", func(t *testing.T, r *Room, c *fakeClock) {
			enqueue(t, r, c, "u_dave", "t1")
		}, func(t *testing.T, r *Room, c *fakeClock) error {
			res, _, err := r.CastVote(actorOf(r, "u_bot"), r.Current.ID, VoteKindSkip, 1, c.Now())
			if err != nil {
				return err
			}
			if res.Counted {
				t.Error("agent 票不应计入")
			}
			return nil
		}, ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, clk := mkRoom(t)
			if tc.setup != nil {
				tc.setup(t, r, clk)
			}
			err := tc.op(t, r, clk)
			if tc.want == "" {
				if err != nil {
					t.Fatalf("期望允许，得到错误: %v", err)
				}
			} else {
				if err == nil {
					t.Fatal("期望被拒绝，却成功了")
				}
				de, ok := err.(*Error)
				if !ok {
					t.Fatalf("期望 *domain.Error，得到 %T: %v", err, err)
				}
				if de.Code != tc.want {
					t.Fatalf("期望错误码 %s，得到 %s（%s）", tc.want, de.Code, de.Message)
				}
			}
		})
	}
}

func TestVoteThreshold(t *testing.T) {
	cases := []struct {
		online int
		ratio  float64
		want   int
	}{
		{0, 0.5, 1},  // 至少 1
		{1, 0.5, 1},  // ceil(0.5)=1
		{2, 0.5, 1},  // ceil(1)=1
		{3, 0.5, 2},  // ceil(1.5)=2
		{5, 0.5, 3},  // ceil(2.5)=3
		{4, 1.0, 4},  // 全票
		{10, 0.7, 7}, // ceil(7)=7
	}
	for _, c := range cases {
		if got := VoteThreshold(c.online, c.ratio); got != c.want {
			t.Errorf("VoteThreshold(%d, %v) = %d, want %d", c.online, c.ratio, got, c.want)
		}
	}
}

// ---- 投票切歌行为 ----

func TestVoteSkipFlow(t *testing.T) {
	t.Run("达到门槛自动切歌，票在切歌后清零", func(t *testing.T) {
		r, clk := mkRoom(t)
		enqueue(t, r, clk, "u_dave", "t1")
		enqueue(t, r, clk, "u_carol", "t2")
		cur := r.Current.ID

		// 3 个在线 human，门槛 ceil(1.5)=2
		res, evts, err := r.CastVote(actorOf(r, "u_carol"), cur, VoteKindSkip, 3, clk.Now())
		if err != nil || !res.Counted || res.Skipped {
			t.Fatalf("第一票: %+v err=%v", res, err)
		}
		if res.Threshold != 2 {
			t.Fatalf("门槛应为 2，得到 %d", res.Threshold)
		}
		if len(r.History) != 0 {
			t.Fatal("不应已切歌")
		}
		res, _, err = r.CastVote(actorOf(r, "u_dave"), cur, VoteKindSkip, 3, clk.Now())
		if err != nil || !res.Skipped {
			t.Fatalf("第二票应触发切歌: %+v err=%v", res, err)
		}
		if r.Current == nil || r.Current.ID == cur {
			t.Fatal("应已切到下一首")
		}
		if len(r.Votes) != 0 {
			t.Fatal("切歌后投票应清零")
		}
		if len(evts) == 0 {
			t.Fatal("应有事件产生")
		}
	})

	t.Run("同人对同一条目重复投票幂等", func(t *testing.T) {
		r, clk := mkRoom(t)
		enqueue(t, r, clk, "u_dave", "t1")
		enqueue(t, r, clk, "u_carol", "t2")
		cur := r.Current.ID
		rev0 := r.Revision
		_, _, err := r.CastVote(actorOf(r, "u_carol"), cur, VoteKindSkip, 5, clk.Now())
		if err != nil {
			t.Fatal(err)
		}
		rev1 := r.Revision
		res, evts, err := r.CastVote(actorOf(r, "u_carol"), cur, VoteKindSkip, 5, clk.Now())
		if err != nil {
			t.Fatal(err)
		}
		if res.Count != 1 || res.Skipped {
			t.Fatalf("重复投票应幂等: %+v", res)
		}
		if len(evts) != 0 || r.Revision != rev1 {
			t.Fatalf("重复投票不应产生事件（rev %d → %d）", rev1, r.Revision)
		}
		if rev1 == rev0 {
			t.Fatal("第一票应增加 revision")
		}
	})

	t.Run("unplayable 上报也是一张票", func(t *testing.T) {
		r, clk := mkRoom(t)
		enqueue(t, r, clk, "u_dave", "t1")
		enqueue(t, r, clk, "u_carol", "t2")
		cur := r.Current.ID
		// 在线 human 只有 1 人（投票者自己），门槛 1 → 直接切
		res, _, err := r.CastVote(actorOf(r, "u_carol"), cur, VoteKindUnplayable, 1, clk.Now())
		if err != nil || !res.Skipped {
			t.Fatalf("unplayable 应按票处理: %+v err=%v", res, err)
		}
		if r.Current == nil || r.Current.ID == cur {
			t.Fatal("应已切歌")
		}
	})

	t.Run("针对旧条目投票返回 stale_entry（并发切歌只切一首）", func(t *testing.T) {
		r, clk := mkRoom(t)
		enqueue(t, r, clk, "u_dave", "t1")
		enqueue(t, r, clk, "u_carol", "t2")
		cur := r.Current.ID
		if _, err := r.Skip(actorOf(r, "u_bob"), cur, clk.Now()); err != nil {
			t.Fatal(err)
		}
		_, _, err := r.CastVote(actorOf(r, "u_carol"), cur, VoteKindSkip, 1, clk.Now())
		if err == nil || err.(*Error).Code != CodeStaleEntry {
			t.Fatalf("对旧条目投票应返回 stale_entry，得到 %v", err)
		}
		if len(r.History) != 1 {
			t.Fatalf("不应连切两首，history=%d", len(r.History))
		}
		if r.Current == nil || r.Current.Track.SourceID != "t2" {
			t.Fatal("当前应是第二首歌")
		}
	})
}
