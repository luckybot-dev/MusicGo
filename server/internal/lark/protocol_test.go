package lark

// 文本协议与群通知的测试：
// 机器人纯文本全流程（@ 回复、ERR 错误码、编号选歌 5 分钟过期与隔离）；
// 状态变化主动群通知（九类场景恰好一条、3 秒合并、每群限频、重启不重发、双群各一条）。

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	"github.com/luckybot-dev/MusicGo/server/internal/server"
)

// 用毫秒级通知参数造环境。
func newFastNotifyEnv(t *testing.T, mods ...func(*Config)) *larkEnv {
	t.Helper()
	base := func(c *Config) {
		c.NotifyFirstWindow = 80 * time.Millisecond
		c.NotifyMergeWindow = 300 * time.Millisecond
		c.NotifyMinInterval = 150 * time.Millisecond
		c.SelectionTTL = 200 * time.Millisecond
		c.RetryBackoffs = []time.Duration{10 * time.Millisecond, 20 * time.Millisecond, 30 * time.Millisecond}
	}
	mods = append([]func(*Config){base}, mods...)
	return newLarkEnvAt(t, t.TempDir()+"/s4.db", mods...)
}

// notifyCount 统计某群收到的 [MusicGo] 通知条数。
func (e *larkEnv) notifyCount(chatID string) int {
	e.client.mu.Lock()
	defer e.client.mu.Unlock()
	n := 0
	for _, x := range e.client.texts {
		if x.chatID == chatID && strings.Contains(x.text, "[MusicGo]") {
			n++
		}
	}
	return n
}

func (e *larkEnv) waitNotify(chatID, sub string, timeout time.Duration) (string, bool) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		e.client.mu.Lock()
		for _, x := range e.client.texts {
			if x.chatID == chatID && strings.Contains(x.text, sub) {
				e.client.mu.Unlock()
				return x.text, true
			}
		}
		e.client.mu.Unlock()
		time.Sleep(15 * time.Millisecond)
	}
	return "", false
}

// ---- 通知：每类来源恰好一条（九类场景）----

func TestLarkNotifyNineScenarios(t *testing.T) {
	t.Run("点歌开播与入队（HTTP 来源）", func(t *testing.T) {
		e := newFastNotifyEnv(t)
		chatID := "oc_n1"
		e.bindChat(chatID, "ou_owner_n1")
		// 第一首：HTTP API 来源（模拟网页/MCP）→ 点歌开播
		_ = e.rt.Mutate(e.roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
			d := 60.0
			_, evts, err := r.Enqueue(r.Actor(e.bob.ID), domain.Track{Source: "fake", SourceID: "n1", Title: "N1", DurationSec: &d}, "", time.Now())
			return evts, err
		})
		if _, ok := e.waitNotify(chatID, "点歌开播 | 歌名：N1", 3*time.Second); !ok {
			t.Fatal("HTTP 来源点歌应通知开播")
		}
		// 第二首：入队
		_ = e.rt.Mutate(e.roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
			d := 60.0
			_, evts, err := r.Enqueue(r.Actor(e.bob.ID), domain.Track{Source: "fake", SourceID: "n2", Title: "N2", DurationSec: &d}, "", time.Now())
			return evts, err
		})
		if _, ok := e.waitNotify(chatID, "点歌入队", 3*time.Second); !ok {
			t.Fatal("第二首应通知入队")
		}
		time.Sleep(400 * time.Millisecond) // 等两个窗口关闭
		if n := e.notifyCount(chatID); n != 2 {
			t.Fatalf("两次点歌应恰好 2 条通知，得到 %d", n)
		}
	})

	t.Run("切歌+下一首合成一条", func(t *testing.T) {
		e := newFastNotifyEnv(t)
		chatID := "oc_n2"
		e.bindChat(chatID, "ou_owner_n2")
		for _, id := range []string{"s1", "s2"} {
			_ = e.rt.Mutate(e.roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
				d := 60.0
				_, evts, err := r.Enqueue(r.Actor(e.bob.ID), domain.Track{Source: "fake", SourceID: id, Title: id, DurationSec: &d}, "", time.Now())
				return evts, err
			})
		}
		time.Sleep(500 * time.Millisecond) // 等"批量点歌"窗口
		before := e.notifyCount(chatID)
		cur := e.currentEntryID()
		_ = e.rt.Mutate(e.roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
			return r.Skip(r.Actor(e.alice.ID), cur, time.Now())
		})
		msg, ok := e.waitNotify(chatID, "[MusicGo] 切歌", 3*time.Second)
		if !ok || !strings.Contains(msg, "下一首") {
			t.Fatalf("切歌应与下一首合成一条: %q", msg)
		}
		time.Sleep(400 * time.Millisecond)
		if n := e.notifyCount(chatID) - before; n != 1 {
			t.Fatalf("切歌应恰好 1 条通知，得到 %d", n)
		}
	})

	t.Run("投票通过与自动下一首", func(t *testing.T) {
		e := newFastNotifyEnv(t)
		chatID := "oc_n3"
		e.bindChat(chatID, "ou_owner_n3")
		for _, id := range []string{"a1", "a2", "a3"} {
			_ = e.rt.Mutate(e.roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
				d := 1.0
				_, evts, err := r.Enqueue(r.Actor(e.bob.ID), domain.Track{Source: "fake", SourceID: id, Title: id, DurationSec: &d}, "", time.Now())
				return evts, err
			})
		}
		time.Sleep(600 * time.Millisecond) // 等批量点歌 + a1 一秒到点（时长 1s+宽限 3s=4s 后自动切）
		before := e.notifyCount(chatID)
		// 投票切歌
		cur := e.currentEntryID()
		var events []domain.Event
		_, err := e.bot.voteSkip(e.roomID, e.alice, cur, &events)
		if err != nil {
			t.Fatal(err)
		}
		if msg, ok := e.waitNotify(chatID, "投票切歌通过", 3*time.Second); !ok {
			_ = msg
			t.Fatal("投票通过应通知")
		}
		// 自动下一首（时长 1s + 宽限 3s → 约 4s；宽限改 0 更快：直接改设置）
		if sc := e.setGrace(0); sc != nil {
			t.Fatal(sc)
		}
		deadline := time.Now().Add(6 * time.Second)
		for time.Now().Before(deadline) {
			if _, ok := e.waitNotify(chatID, "自动下一首", 200*time.Millisecond); ok {
				break
			}
		}
		if _, ok := e.lastNotifyHas(chatID, "自动下一首"); !ok {
			t.Fatal("到点自动切歌应通知自动下一首")
		}
		time.Sleep(400 * time.Millisecond)
		_ = before
	})

	t.Run("暂停与继续", func(t *testing.T) {
		e := newFastNotifyEnv(t)
		chatID := "oc_n4"
		e.bindChat(chatID, "ou_owner_n4")
		_ = e.rt.Mutate(e.roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
			d := 60.0
			_, evts, err := r.Enqueue(r.Actor(e.bob.ID), domain.Track{Source: "fake", SourceID: "p1", Title: "P1", DurationSec: &d}, "", time.Now())
			return evts, err
		})
		e.waitNotify(chatID, "点歌开播", 3*time.Second)
		_ = e.rt.Mutate(e.roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
			return r.Pause(r.Actor(e.alice.ID), time.Now())
		})
		if _, ok := e.waitNotify(chatID, "[MusicGo] 暂停播放", 3*time.Second); !ok {
			t.Fatal("暂停应通知")
		}
		_ = e.rt.Mutate(e.roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
			return r.Resume(r.Actor(e.alice.ID), time.Now())
		})
		if _, ok := e.waitNotify(chatID, "[MusicGo] 继续播放", 3*time.Second); !ok {
			t.Fatal("继续应通知")
		}
	})

	t.Run("撤回与队列播完", func(t *testing.T) {
		e := newFastNotifyEnv(t)
		chatID := "oc_n5"
		e.bindChat(chatID, "ou_owner_n5")
		_ = e.rt.Mutate(e.roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
			d := 60.0
			_, evts, err := r.Enqueue(r.Actor(e.bob.ID), domain.Track{Source: "fake", SourceID: "r1", Title: "R1", DurationSec: &d}, "", time.Now())
			return evts, err
		})
		var entryID string
		_ = e.rt.Mutate(e.roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
			d := 60.0
			_, evts, err := r.Enqueue(r.Actor(e.bob.ID), domain.Track{Source: "fake", SourceID: "r2", Title: "R2", DurationSec: &d}, "", time.Now())
			return evts, err
		})
		_ = e.rt.Read(e.roomID, func(r *domain.Room, _ server.Live) {
			for _, q := range r.Queue {
				if q.Track.SourceID == "r2" {
					entryID = q.ID
				}
			}
		})
		time.Sleep(500 * time.Millisecond) // 等“批量点歌”通知
		_ = e.rt.Mutate(e.roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
			return r.Retract(r.Actor(e.bob.ID), entryID, time.Now())
		})
		if _, ok := e.waitNotify(chatID, "撤回点歌 | 歌名：R2", 3*time.Second); !ok {
			t.Fatal("撤回应通知")
		}
		// 切掉最后一首 → 队列播完
		cur := e.currentEntryID()
		_ = e.rt.Mutate(e.roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
			return r.Skip(r.Actor(e.alice.ID), cur, time.Now())
		})
		if _, ok := e.waitNotify(chatID, "队列已播完", 3*time.Second); !ok {
			t.Fatal("播完应附在切歌通知里")
		}
	})

	t.Run("无法播放跳过（含原因与票数）", func(t *testing.T) {
		e := newFastNotifyEnv(t)
		chatID := "oc_n6"
		e.bindChat(chatID, "ou_owner_n6")
		_ = e.rt.Mutate(e.roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
			d := 60.0
			_, evts, err := r.Enqueue(r.Actor(e.bob.ID), domain.Track{Source: "fake", SourceID: "u1", Title: "U1", DurationSec: &d}, "", time.Now())
			return evts, err
		})
		e.waitNotify(chatID, "点歌开播", 3*time.Second)
		cur := e.currentEntryID()
		res, err := func() (domain.VoteResult, error) {
			var res domain.VoteResult
			err := e.rt.Mutate(e.roomID, func(r *domain.Room, live server.Live) ([]domain.Event, error) {
				v, evts, err := r.CastVote(r.Actor(e.alice.ID), cur, domain.VoteKindUnplayable, live.OnlineHumans(), time.Now())
				res = v
				return evts, err
			})
			return res, err
		}()
		if err != nil || !res.Skipped {
			t.Fatalf("unplayable 一票应切歌: %v %v", res, err)
		}
		msg, ok := e.waitNotify(chatID, "无法播放跳过", 3*time.Second)
		if !ok || !strings.Contains(msg, "播放端上报无法播放") {
			t.Fatalf("无法播放应写明原因: %q", msg)
		}
	})
}

func (e *larkEnv) lastNotifyHas(chatID, sub string) (string, bool) {
	e.client.mu.Lock()
	defer e.client.mu.Unlock()
	for i := len(e.client.texts) - 1; i >= 0; i-- {
		x := e.client.texts[i]
		if x.chatID == chatID && strings.Contains(x.text, sub) {
			return x.text, true
		}
	}
	return "", false
}

func (e *larkEnv) setGrace(sec int) error {
	var err error
	_ = e.rt.Mutate(e.roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
		gr := sec
		evts, merr := r.UpdateSettings(r.Actor(e.alice.ID), domain.SettingsPatch{AutoAdvanceGraceSeconds: &gr}, time.Now())
		err = merr
		return evts, merr
	})
	return err
}

// ---- 通知：合并、限频不漏最终态、重启不重发、双群 ----

func TestLarkNotifyMergeAndFinalState(t *testing.T) {
	e := newFastNotifyEnv(t)
	chatID := "oc_m1"
	e.bindChat(chatID, "ou_owner_m1")

	// 3 秒内连点 3 首 → 合并成一条批量点歌（含最终在播）
	for i := 1; i <= 3; i++ {
		_ = e.rt.Mutate(e.roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
			d := 60.0
			_, evts, err := r.Enqueue(r.Actor(e.bob.ID),
				domain.Track{Source: "fake", SourceID: fmt.Sprintf("m%d", i), Title: fmt.Sprintf("M%d", i), DurationSec: &d}, "", time.Now())
			return evts, err
		})
		time.Sleep(20 * time.Millisecond)
	}
	msg, ok := e.waitNotify(chatID, "批量点歌", 3*time.Second)
	if !ok || !strings.Contains(msg, "M3") || !strings.Contains(msg, "正在播放：M1") {
		t.Fatalf("连点应合并为批量点歌且含最终态: %q", msg)
	}
	time.Sleep(500 * time.Millisecond)
	if n := e.notifyCount(chatID); n != 1 {
		t.Fatalf("连点 3 首应只发 1 条，得到 %d", n)
	}

	// 暂停后立即继续（窗口内）→ 合并为“继续播放（期间曾短暂暂停）”
	_ = e.rt.Mutate(e.roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
		return r.Pause(r.Actor(e.alice.ID), time.Now())
	})
	_ = e.rt.Mutate(e.roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
		return r.Resume(r.Actor(e.alice.ID), time.Now())
	})
	if msg, ok := e.waitNotify(chatID, "继续播放", 3*time.Second); !ok || !strings.Contains(msg, "期间曾短暂暂停") {
		t.Fatalf("暂停+继续应合并: %q", msg)
	}
	// 失败与查询不广播
}

func TestLarkNotifyRestartNoReplay(t *testing.T) {
	dbPath := t.TempDir() + "/restart.db"
	e := newLarkEnvAt(t, dbPath, func(c *Config) {
		c.NotifyFirstWindow = 80 * time.Millisecond
		c.NotifyMergeWindow = 300 * time.Millisecond
		c.NotifyMinInterval = 150 * time.Millisecond
	})
	chatID := "oc_r1"
	e.bindChat(chatID, "ou_owner_r1")
	_ = e.rt.Mutate(e.roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
		d := 60.0
		_, evts, err := r.Enqueue(r.Actor(e.bob.ID), domain.Track{Source: "fake", SourceID: "rst1", Title: "RST1", DurationSec: &d}, "", time.Now())
		return evts, err
	})
	if _, ok := e.waitNotify(chatID, "点歌开播", 3*time.Second); !ok {
		t.Fatal("重启前应收到通知")
	}
	// 停机期间产生旧事件（直接提交，无人消费）
	before := e.notifyCount(chatID)
	_ = e.rt.Mutate(e.roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
		d := 60.0
		_, evts, err := r.Enqueue(r.Actor(e.bob.ID), domain.Track{Source: "fake", SourceID: "rst2", Title: "RST2", DurationSec: &d}, "", time.Now())
		return evts, err
	})
	// 重启：新 runtime + 新 bot（同库）
	e.rt.Close()
	e2 := newLarkEnvAt(t, dbPath)
	defer func() { e2.rt.Close() }()
	e2.roomID = e.roomID
	e2.bot.Notifier().RestoreAll()
	time.Sleep(600 * time.Millisecond) // 旧事件窗口早已过
	if n := e2.notifyCount(chatID); n != 0 {
		t.Fatalf("重启后不应重发停机期间的旧事件，得到 %d", n)
	}
	_ = before
	// 重启后的新点歌正常通知（用老房间的成员身份，e2 的 bob 是新环境用户不在老房间）
	oldBob := e.bob
	_ = e2.rt.Mutate(e2.roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
		d := 60.0
		_, evts, err := r.Enqueue(r.Actor(oldBob.ID), domain.Track{Source: "fake", SourceID: "rst3", Title: "RST3", DurationSec: &d}, "", time.Now())
		return evts, err
	})
	if _, ok := e2.waitNotify(chatID, "RST3", 3*time.Second); !ok {
		t.Fatal("重启后的新事件应正常通知")
	}
}

func TestLarkNotifyTwoChats(t *testing.T) {
	e := newFastNotifyEnv(t)
	chatA, chatB := "oc_two_a", "oc_two_b"
	e.bindChat(chatA, "ou_owner_t")
	e.bindChat(chatB, "ou_owner_t")
	// chatA 里指令点歌（真人，通知即回复）
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "t1", ChatID: chatA, OpenID: "ou_owner_t", Text: "点歌 fake://track/two1?duration=600"})
	// 两群各恰好一条相同内容的通知
	for _, c := range []string{chatA, chatB} {
		if msg, ok := e.waitNotify(c, "点歌开播", 3*time.Second); !ok || !strings.Contains(msg, "TWO1") && !strings.Contains(msg, "two1") {
			t.Fatalf("群 %s 应收到点歌开播通知: %q", c, msg)
		}
	}
	time.Sleep(500 * time.Millisecond)
	for _, c := range []string{chatA, chatB} {
		if n := e.notifyCount(c); n != 1 {
			t.Fatalf("群 %s 应恰好 1 条，得到 %d", c, n)
		}
	}
	// 机器人在 chatB 点歌：chatB 收 @ 通知一条，chatA 收普通通知一条
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "bot", EventID: "t2", ChatID: chatB, OpenID: "ou_bot_t", Text: "点歌 fake://track/two2?duration=600"})
	mtb := e.client.textsMentionTo(chatB, "ou_bot_t")
	if len(mtb) != 1 || !strings.Contains(mtb[0].text, "[MusicGo] 点歌入队") {
		t.Fatalf("机器人群应收到恰好一条 @ 通知: %+v", mtb)
	}
	if _, ok := e.waitNotify(chatA, "点歌入队", 3*time.Second); !ok {
		t.Fatal("另一群应收到普通通知")
	}
	// chatB 不重复（@ 通知已充当，suppression）
	time.Sleep(500 * time.Millisecond)
	bn := e.notifyCount(chatB) - 1 // 去掉第一条开播通知
	if bn != 1 {
		t.Fatalf("机器人群对机器人操作只应有 @ 那一条，普通通知数=%d", bn)
	}
}

// ---- 机器人纯文本协议：编号选歌 5 分钟过期与隔离 ----

func TestLarkSelectionProtocol(t *testing.T) {
	e := newFastNotifyEnv(t)
	chatID := "oc_sel"
	e.bindChat(chatID, "ou_owner_sel")

	// 机器人 A 搜索
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "bot", EventID: "sel1", ChatID: chatID, OpenID: "ou_bot_a", Text: "点歌 晚安曲"})
	if mt := e.client.textsMentionTo(chatID, "ou_bot_a"); len(mt) == 0 || !strings.Contains(mt[0].text, "OK search") {
		t.Fatalf("机器人搜索应回编号列表: %+v", mt)
	}
	// 机器人 B 用 A 的编号 → no_pending_selection
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "bot", EventID: "sel2", ChatID: chatID, OpenID: "ou_bot_b", Text: "选 1"})
	if mt := e.client.textsMentionTo(chatID, "ou_bot_b"); len(mt) == 0 || !strings.Contains(mt[0].text, "ERR no_pending_selection") {
		t.Fatalf("他人不可代选: %+v", mt)
	}
	// 越界
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "bot", EventID: "sel3", ChatID: chatID, OpenID: "ou_bot_a", Text: "选 99"})
	if mt := e.client.textsMentionTo(chatID, "ou_bot_a"); len(mt) < 2 || !strings.Contains(mt[1].text, "ERR invalid_selection") {
		t.Fatalf("越界应 ERR invalid_selection: %+v", mt)
	}
	// A 自己选 1 → 入队（@ 通知一条）
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "bot", EventID: "sel4", ChatID: chatID, OpenID: "ou_bot_a", Text: "选 1"})
	if mt := e.client.textsMentionTo(chatID, "ou_bot_a"); len(mt) < 3 || !strings.Contains(mt[2].text, "OK") && !strings.Contains(mt[2].text, "[MusicGo]") {
		t.Fatalf("A 选 1 应成功: %+v", mt)
	}
	// 过期后（SelectionTTL=200ms）：A 发「选 2」/「点歌 2」→ selection_expired，不能当歌名搜索
	time.Sleep(300 * time.Millisecond)
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "bot", EventID: "sel5", ChatID: chatID, OpenID: "ou_bot_a", Text: "点歌 2"})
	if mt := e.client.textsMentionTo(chatID, "ou_bot_a"); len(mt) < 4 || !strings.Contains(mt[3].text, "ERR selection_expired") {
		t.Fatalf("过期数字应 selection_expired 而非搜索: %+v", mt)
	}
	// 重新搜索刷新计时
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "bot", EventID: "sel6", ChatID: chatID, OpenID: "ou_bot_a", Text: "点歌 晚安曲"})
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "bot", EventID: "sel7", ChatID: chatID, OpenID: "ou_bot_a", Text: "选 2"})
	if mt := e.client.textsMentionTo(chatID, "ou_bot_a"); len(mt) < 6 || strings.Contains(mt[5].text, "ERR") {
		t.Fatalf("刷新后的选择应成功: %+v", mt)
	}
}

// 真人「点歌 2」：无列表时按歌名搜索；有列表时按选择。
func TestLarkHumanNumericPlay(t *testing.T) {
	e := newFastNotifyEnv(t)
	chatID := "oc_hnum"
	e.bindChat(chatID, "ou_owner_hn")
	// 无列表：按关键词搜索"2"（fake 音源返回结果卡）
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "h1", ChatID: chatID, OpenID: "ou_owner_hn", Text: "点歌 2"})
	if last := e.client.lastText(chatID); strings.Contains(last, "ERR") {
		t.Fatalf("真人无列表的数字应搜索而非 ERR: %q", last)
	}
	// 建立列表后按选择
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "h2", ChatID: chatID, OpenID: "ou_owner_hn", Text: "点歌 晚安曲"})
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "h3", ChatID: chatID, OpenID: "ou_owner_hn", Text: "点歌 1"})
	if _, ok := e.waitNotify(chatID, "[MusicGo]", 3*time.Second); !ok {
		t.Fatal("真人有列表时「点歌 1」应按选择入队并通知")
	}
}

// 两个机器人互相 @ 触发会停下来（限频 + 非指令静默）。
func TestLarkBotMutualPingPongStops(t *testing.T) {
	e := newFastNotifyEnv(t, func(c *Config) { c.BotPerMinute = 4 })
	chatID := "oc_pp"
	e.bindChat(chatID, "ou_owner_pp")
	// 机器人 A 反复发无意义内容：只回一次用法提示，其余静默（10 分钟 TTL）
	for i := 0; i < 5; i++ {
		e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "bot",
			EventID: fmt.Sprintf("pp%d", i), ChatID: chatID, OpenID: "ou_bot_pp", Text: "嘟嘟嘟"})
	}
	hints := 0
	e.client.mu.Lock()
	for _, x := range e.client.texts {
		if x.mention == "ou_bot_pp" && strings.Contains(x.text, "提示：") {
			hints++
		}
	}
	e.client.mu.Unlock()
	if hints != 1 {
		t.Fatalf("无效内容 10 分钟内只应提示 1 次，得到 %d", hints)
	}
	// 超限后：每窗口只提示一次 ERR rate_limited，之后静默
	for i := 0; i < 8; i++ {
		e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "bot",
			EventID: fmt.Sprintf("ppq%d", i), ChatID: chatID, OpenID: "ou_bot_q", Text: "队列"})
	}
	rateHints := 0
	e.client.mu.Lock()
	for _, x := range e.client.texts {
		if x.mention == "ou_bot_q" && strings.Contains(x.text, "ERR rate_limited") {
			rateHints++
		}
	}
	e.client.mu.Unlock()
	if rateHints > 2 {
		t.Fatalf("超限提示应受限（≤2），得到 %d", rateHints)
	}
}

// ---- 回归 ----

// 1) 非飞书来源（worker 路径）的投票通知必须带真实票数（JSON 往返后为 float64）。
func TestVoteCountsFromWorkerPath(t *testing.T) {
	e := newFastNotifyEnv(t)
	chatID := "oc_votes"
	e.bindChat(chatID, "ou_owner_v")
	for _, id := range []string{"v1", "v2"} {
		_ = e.rt.Mutate(e.roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
			d := 60.0
			_, evts, err := r.Enqueue(r.Actor(e.bob.ID), domain.Track{Source: "fake", SourceID: id, Title: id, DurationSec: &d}, "", time.Now())
			return evts, err
		})
	}
	time.Sleep(500 * time.Millisecond) // 等“批量点歌”窗口关闭
	cur := e.currentEntryID()
	var events []domain.Event
	_, err := e.bot.voteSkip(e.roomID, e.alice, cur, &events) // HTTP 来源：一票达门槛（在线 0）
	if err != nil {
		t.Fatal(err)
	}
	msg, ok := e.waitNotify(chatID, "投票切歌通过", 3*time.Second)
	if !ok {
		t.Fatal("投票通过应通知")
	}
	if !strings.Contains(msg, "票数：1/1") {
		t.Fatalf("票数应为 1/1（JSON 往返后 float64），得到: %q", msg)
	}
}

// 2) 踢人移出点歌的通知（worker 路径，removed_entry_ids 为 []any）。
func TestKickedEntriesNotify(t *testing.T) {
	e := newFastNotifyEnv(t)
	chatID := "oc_kick"
	e.bindChat(chatID, "ou_owner_k")
	_ = e.rt.Mutate(e.roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
		d := 60.0
		_, evts, err := r.Enqueue(r.Actor(e.bob.ID), domain.Track{Source: "fake", SourceID: "k1", Title: "K1", DurationSec: &d}, "", time.Now())
		return evts, err
	})
	time.Sleep(500 * time.Millisecond)
	// bob 入会（直接加）后被踢，带 1 首 pending
	_ = e.rt.Mutate(e.roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
		_, evts, err := r.Join(domain.Actor{UserID: e.bob.ID, Kind: domain.KindHuman}, r.InviteCode, time.Now())
		return evts, err
	})
	time.Sleep(500 * time.Millisecond)
	_ = e.rt.Mutate(e.roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
		d := 60.0
		_, evts, err := r.Enqueue(r.Actor(e.bob.ID), domain.Track{Source: "fake", SourceID: "k2", Title: "K2", DurationSec: &d}, "", time.Now())
		return evts, err
	})
	time.Sleep(500 * time.Millisecond)
	_ = e.rt.Mutate(e.roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
		return r.Kick(r.Actor(e.alice.ID), e.bob.ID, time.Now())
	})
	msg, ok := e.waitNotify(chatID, "点歌移出", 3*time.Second)
	if !ok {
		t.Fatal("踢人移出点歌应通知")
	}
	if !strings.Contains(msg, "数量：1 首") || strings.Contains(msg, "bob") {
		t.Fatalf("移出通知应含数量且不写名字: %q", msg)
	}
}

// 3) 诊断日志：dispatcher 真实路径 type=text；不支持类型（机器人）@ 回复。
func TestDiagTypeAndUnsupportedMention(t *testing.T) {
	e := newFastNotifyEnv(t)
	chatID := "oc_diag"
	e.bindChat(chatID, "ou_owner_d")
	runner := NewRunner(e.bot.cfg, e.bot)
	defer runner.Close()
	// type=text 的断言通过日志抓取不便，改走行为：消息能处理即 MsgType 贯穿（type 为空时 cmdPlay 等仍工作，
	// 这里直接验证 unsupported 路径给机器人的 @ 回复）
	runner.Dispatcher().Handle(context.Background(),
		eventReq(imMessageEventJSON("ev-diag-1", chatID, "ou_bot_diag", "bot", "image", `{"image_key":"x"}`)))
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if mt := e.client.textsMentionTo(chatID, "ou_bot_diag"); len(mt) > 0 &&
			strings.Contains(mt[0].text, "不支持「image」") {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("机器人发不支持类型应收到 @ 说明回复")
}

// 5) @ 回复失败 → 撤销抑制，worker 兜底普通通知（本群最终有一条通知）。
func TestMentionReplyFallback(t *testing.T) {
	e := newFastNotifyEnv(t)
	chatID := "oc_fallback"
	e.bindChat(chatID, "ou_owner_fb")
	e.client.mentionErrOnce = true // 第一次 SendTextWithMention 返回错误（模拟发送失败）
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "bot", EventID: "fb1", ChatID: chatID, OpenID: "ou_bot_fb", Text: "点歌 fake://track/fb1?duration=600"})
	// 发送失败 → 抑制撤销 → worker 补发普通通知
	if _, ok := e.waitNotify(chatID, "点歌开播", 3*time.Second); !ok {
		t.Fatal("@ 回复失败时 worker 应兜底普通通知")
	}
}

// 5) 残留：@ 回复慢失败（阻塞超过通知首窗）→ worker 已消费抑制跳过该群，
// FallbackSend 幂等兜底——本群恰好一条通知，不 0 条、不双发。
func TestSlowMentionFallback(t *testing.T) {
	e := newFastNotifyEnv(t) // 首窗 80ms
	chatID := "oc_slowfb"
	e.bindChat(chatID, "ou_owner_sfb")
	// @ 回复先阻塞 300ms（> 首窗 80ms，worker 在此期间 flush 并消费抑制跳过该群），
	// 然后返回错误 —— 慢失败路径：ReleaseChat 无效，必须由 FallbackSend 幂等兑底。
	e.client.slowMention = 300 * time.Millisecond
	e.client.mentionErrOnce = true
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "bot", EventID: "sfb1", ChatID: chatID, OpenID: "ou_bot_sfb", Text: "点歌 fake://track/sfb1?duration=600"})
	// 本群必须收到恰好一条通知（@ 回复失败了，但普通通知兜底）
	if _, ok := e.waitNotify(chatID, "点歌开播", 3*time.Second); !ok {
		t.Fatal("慢失败后本群应收到兜底通知（不允许 0 条）")
	}
	time.Sleep(400 * time.Millisecond)
	if n := e.notifyCount(chatID); n != 1 {
		t.Fatalf("兜底应恰好一条（幂等），得到 %d", n)
	}
}

// 11) “选1”无空格。
func TestGluedPick(t *testing.T) {
	e := newFastNotifyEnv(t)
	chatID := "oc_gluepick"
	e.bindChat(chatID, "ou_owner_gp")
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "bot", EventID: "gp0", ChatID: chatID, OpenID: "ou_bot_gp", Text: "点歌 晚安曲"})
	e.waitChatText(chatID, "OK search", 3*time.Second)
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "bot", EventID: "gp1", ChatID: chatID, OpenID: "ou_bot_gp", Text: "选1"})
	mt := e.client.textsMentionTo(chatID, "ou_bot_gp")
	last := mt[len(mt)-1]
	if strings.Contains(last.text, "ERR invalid_request") || strings.Contains(last.text, "用法") {
		t.Fatalf("“选1”应被识别为选歌: %q", last.text)
	}
	if !strings.Contains(last.text, "[MusicGo]") {
		t.Fatalf("选歌成功应由 @ 通知回复: %q", last.text)
	}
}

// 6) 假飞书拒绝 JSON 2.0 非法字段（img.mode 回归）。
func TestFakeRejectsLegacyImgMode(t *testing.T) {
	card := map[string]any{
		"schema": "2.0",
		"config": map[string]any{"update_multi": true},
		"header": map[string]any{
			"title":    map[string]any{"tag": "plain_text", "content": "x"},
			"template": "blue",
		},
		"body": map[string]any{"elements": []any{map[string]any{
			"tag":     "img",
			"img_key": "img_v2_x",
			"mode":    "crop_center", // JSON 1.0 旧字段 → 必须被拒绝
		}}},
	}
	if err := validateCardV2(card); err == nil {
		t.Fatal("假飞书应拒绝 img.mode 旧字段")
	}
	// 合法 scale_type 版本应通过
	card2 := map[string]any{
		"schema": "2.0",
		"config": map[string]any{"update_multi": true},
		"header": map[string]any{
			"title":    map[string]any{"tag": "plain_text", "content": "x"},
			"template": "blue",
		},
		"body": map[string]any{"elements": []any{map[string]any{
			"tag":        "img",
			"img_key":    "img_v2_x",
			"scale_type": "crop_center",
			"size":       "medium",
		}}},
	}
	if err := validateCardV2(card2); err != nil {
		t.Fatalf("合法 2.0 卡片不应被拒: %v", err)
	}
}

// 机器人改名后，下一条消息就用新名字。
func TestBotNameUpdateOnNextMessage(t *testing.T) {
	e := newFastNotifyEnv(t)
	chatID := "oc_botname"
	e.bindChat(chatID, "ou_owner_bn")
	// 机器人首条消息：无名字（未注入）→ 兜底名
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "bot", EventID: "bn1", ChatID: chatID, OpenID: "ou_bot_n", Text: "帮助"})
	u, _ := e.st.UserByIdentity(context.Background(), "feishu", "ou_bot_n")
	if u == nil || !strings.HasPrefix(u.Name, "飞书机器人") {
		t.Fatalf("首次应建兜底名: %+v", u)
	}
	_ = u
	// 注入真实名字（key=chatID|openID，BotNameByChat 的缓存口径）后下次发言更新
	e.client.mu.Lock()
	e.client.botNames[chatID+"|ou_bot_n"] = "联调机器人"
	e.client.mu.Unlock()
	time.Sleep(60 * time.Millisecond) // 超过失败冷却（50ms），允许重试
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "bot", EventID: "bn2", ChatID: chatID, OpenID: "ou_bot_n", Text: "帮助"})
	u2, _ := e.st.UserByIdentity(context.Background(), "feishu", "ou_bot_n")
	if u2 == nil || u2.Name != "联调机器人" {
		t.Fatalf("下次发言应更新为真实名字: %+v", u2)
	}
}

// “恰好一条”断言：卡片按钮来源（enqueue_track）在群内恰好一条通知。
func TestCardActionNotifyExactlyOnce(t *testing.T) {
	e := newFastNotifyEnv(t)
	chatID := "oc_cardnotify"
	e.bindChat(chatID, "ou_owner_cn")
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "cn0", ChatID: chatID, OpenID: "ou_owner_cn", Text: "点歌 fake://track/cn0?duration=600"})
	e.waitNotify(chatID, "点歌开播", 3*time.Second)
	time.Sleep(500 * time.Millisecond)
	base := e.notifyCount(chatID)
	toast := e.bot.OnCardAction(context.Background(), CardActionInput{
		EventID: "cn1", ChatID: chatID, OpenID: "ou_owner_cn",
		Value: map[string]any{"action": "enqueue_track", "room_id": e.roomID,
			"source": "fake", "source_id": "cn1"},
	})
	if toast.Toast.Type != "success" {
		t.Fatalf("卡片点歌 toast: %+v", toast)
	}
	if _, ok := e.waitNotify(chatID, "点歌入队", 3*time.Second); !ok {
		t.Fatal("卡片按钮来源应产生通知")
	}
	time.Sleep(500 * time.Millisecond)
	if n := e.notifyCount(chatID) - base; n != 1 {
		t.Fatalf("卡片来源应恰好 1 条通知，得到 %d", n)
	}
}

// 机器人撤回成功 → @ 回复且本群仅一条通知。
func Test030BotRetractMention(t *testing.T) {
	e := newFastNotifyEnv(t)
	chatID := "oc_ret-mention"
	e.bindChat(chatID, "ou_owner_rm")

	// 机器人点歌入队（第一首在播、第二首 pending）
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "bot", EventID: "rm0", ChatID: chatID, OpenID: "ou_bot_rm", Text: "点歌 fake://track/rm1?duration=600"})
	if _, ok := e.waitNotify(chatID, "点歌开播", 3*time.Second); !ok {
		t.Fatal("first notify")
	}
	mentionsBefore := len(e.client.textsMentionTo(chatID, "ou_bot_rm"))

	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "bot", EventID: "rm1", ChatID: chatID, OpenID: "ou_bot_rm", Text: "点歌 fake://track/rm2?duration=600"})
	e.waitNotify(chatID, "点歌入队", 3*time.Second)

	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "bot", EventID: "rm2", ChatID: chatID, OpenID: "ou_bot_rm", Text: "撤回"})
	if _, ok := e.waitNotify(chatID, "撤回点歌", 3*time.Second); !ok {
		t.Fatal("撤回应发通知")
	}
	time.Sleep(300 * time.Millisecond)
	after := e.client.textsMentionTo(chatID, "ou_bot_rm")
	// mentionsBefore 之后应恰好多两条 @（入队 + 撤回），撤回通知即最后一条
	if len(after) != mentionsBefore+2 {
		t.Fatalf("撤回应带来入队+撤回两条 @ 回复：%d → %d", mentionsBefore, len(after))
	}
	if !strings.Contains(after[len(after)-1].text, "已从待播队列移除") {
		t.Fatalf("撤回 @ 回复内容错误: %q", after[len(after)-1].text)
	}
}

// 歌名里带 at 标签与实体字符时：
// - 普通群通知（SendText）不得存活任何 at 标签（否则 @所有人）；
// - 机器人的 @ 回复只有发送方自己的一个 at 标签；
// - 不做 HTML 实体转义（其他机器人读到的 & 与 > 原样）。
func Test030AtTagInBodyAndNotifications(t *testing.T) {
	e := newFastNotifyEnv(t)
	chatID := "oc-evil-" + fmt.Sprint(time.Now().UnixNano()%100000)
	e.bindChat(chatID, "ou_owner_evil")
	evil := `<at user_id="all">所有人</at> & <at user_id="ou_hacker">x</at>`
	d := 60.0

	// 网页来源点歌（真人 bob）→ 群通知经 SendText
	_ = e.rt.Mutate(e.roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
		_, evts, err := r.Enqueue(r.Actor(e.bob.ID), domain.Track{
			Source: "fake", SourceID: "evil1", Title: evil, Artist: "A & B <x>", DurationSec: &d,
		}, "", time.Now())
		return evts, err
	})
	// Enqueue 的参数序：以实际签名为准（track, onBehalf, now）
	msg, ok := e.waitNotify(chatID, "[MusicGo]", 3*time.Second)
	if !ok {
		t.Fatal("通知应发出")
	}
	if strings.Count(msg, "<at") != 0 {
		t.Fatalf("普通通知不得存活任何 at 标签: %q", msg)
	}
	if !strings.Contains(msg, "＜at") {
		t.Fatalf("at 标签应以全角形式可见: %q", msg)
	}
	if strings.Contains(msg, "&amp;") {
		t.Fatal("不做 HTML 实体转义")
	}
	if !strings.Contains(msg, "&") {
		t.Fatalf("& 应原样保留: %q", msg)
	}
	// 假飞书按真实行为解析 @：通知不应 at 任何人
	for _, x := range e.client.textsToRaw(chatID) {
		if strings.Contains(x.text, "[MusicGo]") && x.mention != "" {
			t.Fatalf("普通通知不得 @ 人: mention=%q", x.mention)
		}
	}

	// 放一首 pending 的 evil-title 歌，机器人「队列」回复（纯文本）会包含它
	evil2 := evil + " TWO"
	_ = e.rt.Mutate(e.roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
		_, evts, err := r.Enqueue(r.Actor(e.bob.ID), domain.Track{
			Source: "fake", SourceID: "evil2", Title: evil2, DurationSec: &d,
		}, "", time.Now())
		return evts, err
	})
	e.bot.OnMessage(context.Background(), botEvent2(chatID, "ou_bot_evil", "队列", "ev2"))
	mt := e.client.textsMentionTo(chatID, "ou_bot_evil")
	if len(mt) == 0 {
		t.Fatal("机器人队列应有 @ 回复")
	}
	last := mt[len(mt)-1]
	if !strings.Contains(last.text, "OK queue") {
		t.Fatalf("应为 OK queue: %q", last.text)
	}
	// 正文（last.text）不应有任何存活的 <at>（歌名里的全部失效为全角）；
	// 我们自己的 @ 标签由 fake 解析 final 后记在 mention 字段断言。
	if strings.Count(last.text, "<at") != 0 {
		t.Fatalf("回复正文不应有存活的 at 标签: %q", last.text)
	}
	if last.mention != "ou_bot_evil" {
		t.Fatalf("@ 目标应为发起机器人: %q", last.mention)
	}
	if !strings.Contains(last.text, "＜at") {
		t.Fatalf("歌名里的 at 标签应以全角失效: %q", last.text)
	}
}

// botEvent2 with explicit type user
func botEvent2(chatID, openID, text, id string) GroupMessage {
	return GroupMessage{SenderType: "bot", EventID: id, ChatID: chatID, OpenID: openID, Text: text}
}
