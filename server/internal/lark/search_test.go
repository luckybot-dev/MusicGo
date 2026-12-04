package lark

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	"github.com/luckybot-dev/MusicGo/server/internal/source"
	fakesrc "github.com/luckybot-dev/MusicGo/server/internal/source/fake"
	youtubesrc "github.com/luckybot-dev/MusicGo/server/internal/source/youtube"
)

// listSrc 搜索时按次序编号，第二次搜到的与第一次不同。
type listSrc struct {
	*fakesrc.Fake
	name  string
	n     int
	err   error
	calls atomic.Int32
}

func (s *listSrc) Name() string { return s.name }

func (s *listSrc) Search(context.Context, string, int) ([]domain.Track, error) {
	call := s.calls.Add(1)
	var out []domain.Track
	for i := range s.n {
		d := 60.0
		id := fmt.Sprintf("%s-%d-%d", s.name, call, i+1)
		out = append(out, domain.Track{Source: s.name, SourceID: id, Title: id, DurationSec: &d})
	}
	return out, s.err
}

func titles(ts []domain.Track) string {
	var out []string
	for _, t := range ts {
		out = append(out, t.Title)
	}
	return strings.Join(out, " ")
}

func TestSearchAsksEverySource(t *testing.T) {
	e := newFastNotifyEnv(t) // 已有测试音源 fake
	e.bot.cfg.SearchLimit = 5
	one, two := &listSrc{Fake: fakesrc.New(), name: "one", n: 4}, &listSrc{Fake: fakesrc.New(), name: "two", n: 2}
	e.bot.reg = source.NewRegistry()
	e.bot.reg.Register(fakesrc.New())
	if ts, err := e.bot.search(context.Background(), "q"); err != nil || len(ts) == 0 {
		t.Fatalf("只有测试音源时应能搜: %v %v", ts, err)
	}
	e.bot.reg.Register(one)
	e.bot.reg.Register(two)
	ts, err := e.bot.search(context.Background(), "q")
	if got := titles(ts); err != nil || got != "one-1-1 two-1-1 one-1-2 two-1-2 one-1-3" {
		t.Fatalf("应交替列出、不含测试音源: %q %v", got, err)
	}
	one.err, one.n = errors.New("boom"), 0
	if ts, err := e.bot.search(context.Background(), "q"); err != nil || len(ts) != 2 {
		t.Fatalf("一家出错，另一家的结果照常给: %v %v", ts, err)
	}
	two.n = 0
	if ts, err := e.bot.search(context.Background(), "q"); err == nil {
		t.Fatalf("出错不能说成没有这首歌: %v", ts)
	}
	one.err = nil
	if ts, err := e.bot.search(context.Background(), "q"); err != nil || len(ts) != 0 {
		t.Fatalf("真的没有: %v %v", ts, err)
	}
	e.bot.reg.Register(youtubesrc.New("", "", nil, e.st))
	if ts, err := e.bot.search(context.Background(), "q"); err != nil || len(ts) != 0 {
		t.Fatalf("YouTube 没配密钥不影响别的音源的结论: %v %v", ts, err)
	}
}

// 「选 N」点的就是列表里的第 N 首：只搜一次。
func TestPickMatchesTheListShown(t *testing.T) {
	e := newFastNotifyEnv(t)
	e.bindChat("oc-one", "ou_owner_one")
	src := &listSrc{Fake: fakesrc.New(), name: "one", n: 3}
	e.bot.reg.Register(src)
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "one-1", ChatID: "oc-one", OpenID: "ou_one", Text: "点歌 某歌"})
	if n := src.calls.Load(); n != 1 {
		t.Fatalf("搜了 %d 次", n)
	}
	sel := e.bot.validSelection("oc-one", "ou_one")
	cards := e.client.searchCardsTo("oc-one", "ou_one")
	if sel == nil || len(sel.tracks) != 3 || len(cards) == 0 {
		t.Fatalf("没有编号列表或结果卡: %+v", sel)
	}
	if shown := fmt.Sprint(cards[len(cards)-1]); !strings.Contains(shown, "2. "+sel.tracks[1].Title) {
		t.Fatalf("显示的和记下的不是同一份: %s / %s", shown, titles(sel.tracks))
	}
}
