package lark

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	"github.com/luckybot-dev/MusicGo/server/internal/source"
)

// searchTimeout 是一次搜索最多等一个音源多久，免得慢的拖住快的。
const searchTimeout = 8 * time.Second

// search 同时搜开着的所有音源，交替列出各家的结果。有一家搜到就算成功；都没搜到
// 而有音源出错时返回错误，不当作没有这首歌。没有别的音源能搜时才用测试音源。
func (b *Bot) search(ctx context.Context, query string) ([]domain.Track, error) {
	var names []string
	_, hasFake := b.reg.ByName("fake")
	for _, name := range b.reg.Names() {
		if name != "fake" {
			names = append(names, name)
		}
	}
	tracks, usable, err := b.searchIn(ctx, names, query)
	if !usable && hasFake {
		tracks, _, err = b.searchIn(ctx, []string{"fake"}, query)
	}
	return tracks, err
}

// searchIn 搜 names 里的音源；usable 为假表示没有一个是配置好的。
func (b *Bot) searchIn(ctx context.Context, names []string, query string) (out []domain.Track, usable bool, failed error) {
	ctx, cancel := context.WithTimeout(ctx, searchTimeout)
	defer cancel()
	found := make([][]domain.Track, len(names))
	errs := make([]error, len(names))
	var wg sync.WaitGroup
	for i, name := range names {
		wg.Go(func() {
			defer func() {
				if recover() != nil {
					errs[i] = errors.New("音源搜索崩溃")
				}
			}()
			if src, ok := b.reg.ByName(name); ok {
				found[i], errs[i] = src.Search(ctx, query, b.cfg.SearchLimit)
			}
		})
	}
	wg.Wait()

	for row, more := 0, true; more; row++ {
		more = false
		for _, tracks := range found {
			if row < len(tracks) && len(out) < b.cfg.SearchLimit {
				out = append(out, tracks[row])
				more = true
			}
		}
	}
	var noKey error
	for i, err := range errs {
		var se *source.Error
		if errors.As(err, &se) && se.Code == source.CodeAPIKeyMissing {
			noKey = err
			continue
		}
		usable = true
		if errors.As(err, &se) && se.Code == source.CodeContentBlocked {
			return nil, true, err // 搜索词被内容检查拦下，各家都一样
		}
		if err != nil {
			b.log.Warn("search failed", "source", names[i], "code", domainErrCode(err))
			failed = err
		}
	}
	switch {
	case len(out) > 0:
		failed = nil
	case !usable:
		failed = noKey
	}
	return out, usable, failed
}
