package lark

import (
	"context"
	"errors"
	"time"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	fakesrc "github.com/luckybot-dev/MusicGo/server/internal/source/fake"
)

// countingSrc 包装 fake 音源统计搜索调用次数（断言"关闭时音源零调用"）。
type countingSrc struct {
	inner *fakesrc.Fake
	n     *int
}

func (c *countingSrc) Name() string { return "fake" }

func (c *countingSrc) Capabilities() domain.Capabilities { return c.inner.Capabilities() }

func (c *countingSrc) MatchURL(raw string) bool { return c.inner.MatchURL(raw) }

func (c *countingSrc) Resolve(ctx context.Context, raw string) (domain.Track, error) {
	return c.inner.Resolve(ctx, raw)
}

func (c *countingSrc) ResolveID(ctx context.Context, id string) (domain.Track, error) {
	return c.inner.ResolveID(ctx, id)
}

func (c *countingSrc) Search(ctx context.Context, q string, n int) ([]domain.Track, error) {
	*c.n++
	return c.inner.Search(ctx, q, n)
}

// useCountingSearch 用计数音源覆盖 fake 注册，返回读取调用次数的函数。
func (e *larkEnv) useCountingSearch() func() int {
	n := 0
	e.reg.Register(&countingSrc{inner: fakesrc.New(), n: &n})
	return func() int { return n }
}

// errSlowFail 慢音源的模拟失败（测失败兜底路径）。
var errSlowFail = errors.New("slow source simulated failure")

// slowSearchSrc 慢音源（ctx-aware：Search/Resolve 感知取消）。
type slowSearchSrc struct {
	inner     *fakesrc.Fake
	delay     time.Duration
	failAfter bool // delay 后返回错误（测失败兜底）
}

func (c *slowSearchSrc) Name() string { return "fake" }

func (c *slowSearchSrc) Capabilities() domain.Capabilities { return c.inner.Capabilities() }

func (c *slowSearchSrc) MatchURL(raw string) bool { return c.inner.MatchURL(raw) }

func (c *slowSearchSrc) Resolve(ctx context.Context, raw string) (domain.Track, error) {
	return c.ResolveID(ctx, raw)
}

func (c *slowSearchSrc) ResolveID(ctx context.Context, id string) (domain.Track, error) {
	select {
	case <-ctx.Done():
		return domain.Track{}, ctx.Err() // ctx-aware：取消即失败（真实 HTTP 客户端行为）
	case <-time.After(c.delay):
	}
	if c.failAfter {
		return domain.Track{}, errSlowFail
	}
	return c.inner.ResolveID(ctx, id)
}

func (c *slowSearchSrc) Search(ctx context.Context, q string, n int) ([]domain.Track, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(c.delay):
	}
	return c.inner.Search(ctx, q, n)
}
