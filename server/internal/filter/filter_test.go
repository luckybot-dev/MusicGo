package filter

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"testing"

	opencc "github.com/yanmingcao/opencc-go"
)

func TestWordlistChecker_CoreMatching(t *testing.T) {
	ctx := context.Background()
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))

	c, err := NewWordlistChecker(
		[]string{"测试禁词甲", "測試禁詞乙", "blockedword1", "BadTerm", "bad phrase"},
		[]string{"测试禁词甲合集", "safe_allow_only", "good badterm phrase"},
		logger,
	)
	if err != nil {
		t.Fatalf("NewWordlistChecker: %v", err)
	}
	if !c.Enabled() {
		t.Fatal("expected checker to be enabled")
	}

	cases := []struct {
		name    string
		text    string
		blocked bool
	}{
		{"plain_hit_simplified", "一首测试禁词甲的歌", true},
		{"traditional_to_simplified", "一首測試禁詞甲的歌", true},
		{"simplified_hits_traditional_term", "点播测试禁词乙", true},
		{"nfkc_fullwidth_ascii", "listen to ＢＬＯＣＫＥＤＷＯＲＤ１ now", true},
		{"case_insensitive_ascii", "this is BADTERM!", true},
		{"han_interleaved_spaces", "测 试 禁 词 甲", true},
		{"han_interleaved_symbols", "测·试-禁_词!甲", true},
		{"han_interleaved_zero_width", "测\u200b试\u200d禁词甲", true},
		{"han_interleaved_combining_mn_cgj", "测\u034f试\ufe0f禁\u0301词甲", true},
		{"han_no_cross_newline", "测试\n禁词甲", false},
		{"han_no_cross_pipe", "歌名：测试 | 禁词甲", false},
		{"ascii_whole_word_exact", "blockedword1", true},
		{"ascii_whole_word_punct", "(blockedword1)", true},
		{"ascii_whole_word_cjk_adjacent", "中文blockedword1歌曲", true},
		{"ascii_partial_prefix_allowed", "myblockedword1", false},
		{"ascii_partial_suffix_allowed", "blockedword100", false},
		{"ascii_partial_both_allowed", "xxbadtermzz", false},
		{"ascii_multiword_phrase_exact", "play bad phrase now", true},
		{"ascii_multiword_phrase_prefix_allowed", "xbad phrase", false},
		{"ascii_multiword_phrase_suffix_allowed", "bad phrasey", false},
		{"ascii_multiword_allow_covers", "this is good badterm phrase!", false},
		{"ascii_multiword_allow_no_overallow", "xgood badterm phrasey", true},
		{"phrase_allow_covers_hit", "播放测试禁词甲合集吧", false},
		{"phrase_allow_plus_uncovered_hit", "测试禁词甲合集与测试禁词甲", true},
		{"clean_text", "晴天 周杰伦 Official Audio", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := c.Check(ctx, "test_entry", tc.text)
			if got != tc.blocked {
				t.Fatalf("Check(%q) = %v, want %v", tc.text, got, tc.blocked)
			}
		})
	}

	// 验证日志只记入口与次数，绝不出现测试占位词或输入文本
	logs := logBuf.String()
	for _, forbiddenInLog := range []string{"测试禁词甲", "测试禁词乙", "blockedword1", "badterm", "一首"} {
		if strings.Contains(strings.ToLower(logs), forbiddenInLog) {
			t.Fatalf("log leaked content %q: %s", forbiddenInLog, logs)
		}
	}
	if !strings.Contains(logs, `"entry":"test_entry"`) {
		t.Fatalf("expected entry field in logs, got: %s", logs)
	}
	counts := c.Counts()
	if counts["test_entry"] == 0 {
		t.Fatalf("expected non-zero block count, got %v", counts)
	}
}

func TestLoadFromEnv_UnsetMissingEmptyAndAllow(t *testing.T) {
	ctx := context.Background()

	// 1. 未配置 MUSICGO_FILTER_DIR -> 照常启动，日志明确写“内容拦截未开启”
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	c, err := LoadFromEnv(func(string) string { return "" }, logger)
	if err != nil {
		t.Fatalf("expected nil error when unset, got %v", err)
	}
	if c.Enabled() {
		t.Fatal("expected disabled checker when unset")
	}
	if !strings.Contains(logBuf.String(), "内容拦截未开启") {
		t.Fatalf("expected disabled warning log, got: %s", logBuf.String())
	}

	// 2. 配置了但目录不存在 -> 启动失败
	if _, err := LoadFromEnv(func(k string) string {
		if k == EnvFilterDir {
			return filepath.Join(t.TempDir(), "does-not-exist")
		}
		return ""
	}, logger); err == nil {
		t.Fatal("expected error for missing filter dir")
	}

	// 3. 配置了但目录里无 .txt -> 启动失败
	emptyDir := t.TempDir()
	if _, err := LoadFromDir(emptyDir, "", logger); err == nil {
		t.Fatal("expected error for dir without txt files")
	}

	// 4. 配置了 .txt 但内容全是空行 -> 启动失败
	blankDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(blankDir, "list.txt"), []byte("\n  \n\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFromDir(blankDir, "", logger); err == nil {
		t.Fatal("expected error for empty wordlist")
	}

	// 5. 正常加载多个 .txt + 放行文件（含精确放行与短语放行）
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("\ufeff测试禁词甲\nblockedword1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "b.txt"), []byte("测试禁词乙\n占位放行词\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	allowFile := filepath.Join(t.TempDir(), "allow.txt")
	if err := os.WriteFile(allowFile, []byte("# comment\n占位放行词\n测试禁词甲特别版\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	loaded, err := LoadFromEnv(func(k string) string {
		switch k {
		case EnvFilterDir:
			return dir
		case EnvFilterAllow:
			return allowFile
		default:
			return ""
		}
	}, logger)
	if err != nil {
		t.Fatalf("LoadFromEnv valid: %v", err)
	}
	if !loaded.Enabled() {
		t.Fatal("expected enabled checker")
	}
	if !loaded.Check(ctx, "t", "测试禁词甲") {
		t.Fatal("expected hit on 测试禁词甲")
	}
	if !loaded.Check(ctx, "t", "测试禁词乙") {
		t.Fatal("expected hit on 测试禁词乙")
	}
	if loaded.Check(ctx, "t", "占位放行词") {
		t.Fatal("expected exact allow term to pass")
	}
	if loaded.Check(ctx, "t", "测试禁词甲特别版") {
		t.Fatal("expected phrase allow term to pass")
	}

	// 6. 配置了不存在的放行文件 -> 启动失败
	if _, err := LoadFromDir(dir, filepath.Join(t.TempDir(), "missing-allow.txt"), logger); err == nil {
		t.Fatal("expected error for unreadable allow file")
	}
}

func TestWordlistChecker_ConcurrentSafety(t *testing.T) {
	ctx := context.Background()
	c, err := NewWordlistChecker([]string{"测试禁词甲", "blockedword1"}, []string{"测试禁词甲白名单"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				if !c.Check(ctx, "concurrent", "点一首测试禁词甲") {
					t.Errorf("goroutine %d missed hit", id)
					return
				}
				if c.Check(ctx, "concurrent", "正常的歌名与歌手") {
					t.Errorf("goroutine %d false positive", id)
					return
				}
			}
		}(g)
	}
	wg.Wait()
	if got := c.Counts()["concurrent"]; got != 16*200 {
		t.Fatalf("count = %d, want %d", got, 16*200)
	}
}

func BenchmarkWordlistChecker_10kTerms(b *testing.B) {
	terms := make([]string, 0, 10000)
	for i := 0; i < 5000; i++ {
		terms = append(terms, fmt.Sprintf("占位禁词%05d", i))
		terms = append(terms, fmt.Sprintf("placeholderword%05d", i))
	}
	c, err := NewWordlistChecker(terms, nil, nil)
	if err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()
	// 预热一次（OpenCC sync.OnceValue 词典加载）
	_ = c.Check(ctx, "bench", "预热文本")

	sampleClean := "YOASOBI - 夜に駆ける (Official Music Video) 深夜电台现场版"
	sampleCleanASCII := "Daft Punk - Instant Crush (Official Video) ft. Julian Casablancas"
	sampleHit := "点一首 占位禁词04321 特别现场版"

	b.Run("clean_10k", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			if c.Check(ctx, "bench", sampleClean) {
				b.Fatal("unexpected hit")
			}
		}
	})
	b.Run("clean_ascii_10k", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			if c.Check(ctx, "bench", sampleCleanASCII) {
				b.Fatal("unexpected hit")
			}
		}
	})
	b.Run("hit_10k", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			if !c.Check(ctx, "bench", sampleHit) {
				b.Fatal("expected hit")
			}
		}
	})
}

func TestNewWordlistChecker_OpenCCInitFailureFailsClosed(t *testing.T) {
	openccMu.Lock()
	origReady := openccReady.Load()
	origConv, origErr, origFunc := openccConv, openccInitErr, openccInitFunc
	openccReady.Store(false)
	openccConv = nil
	openccInitErr = nil
	openccInitFunc = func() (*opencc.SimpleConverter, error) {
		return nil, errors.New("simulated unwritable tmpdir")
	}
	openccMu.Unlock()
	t.Cleanup(func() {
		openccMu.Lock()
		openccConv, openccInitErr, openccInitFunc = origConv, origErr, origFunc
		openccReady.Store(origReady)
		openccMu.Unlock()
	})

	if _, err := NewWordlistChecker([]string{"测试禁词甲"}, nil, nil); err == nil {
		t.Fatal("expected NewWordlistChecker to fail closed when OpenCC init fails")
	}
}

func generateNonPrefixPlaceholderTerms(n int) []string {
	out := make([]string, n)
	for i := 0; i < n; i++ {
		r0 := rune(0x4E00 + (i % 4096))
		r1 := rune(0x5E00 + ((i/4096)*137+i*31)%4096)
		r2 := rune(0x6E00 + ((i * 73) % 4096))
		r3 := rune(0x7E00 + ((i * 97) % 4096))
		out[i] = string([]rune{r0, r1, r2, r3})
	}
	return out
}

func TestWordlistChecker_100kNonPrefixMemoryBudget(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping 100k memory budget test in -short mode")
	}
	// 预热 OpenCC 词典，避免计入增量基线
	_, _ = ensureOpenCC()
	terms := generateNonPrefixPlaceholderTerms(100000)

	runtime.GC()
	debug.FreeOSMemory()
	var before runtime.MemStats
	runtime.ReadMemStats(&before)

	c, err := NewWordlistChecker(terms, nil, nil)
	if err != nil {
		t.Fatalf("NewWordlistChecker 100k: %v", err)
	}
	targetHit := terms[54321]
	terms = nil

	runtime.GC()
	debug.FreeOSMemory()
	var after runtime.MemStats
	runtime.ReadMemStats(&after)

	var deltaMB float64
	if after.HeapAlloc > before.HeapAlloc {
		deltaMB = float64(after.HeapAlloc-before.HeapAlloc) / (1024 * 1024)
	}
	t.Logf("100k non-prefix terms: termCount=%d HeapAllocBefore=%.1fMB HeapAllocAfter=%.1fMB Delta=%.1fMB HeapInuse=%.1fMB",
		c.TermCount(),
		float64(before.HeapAlloc)/(1024*1024),
		float64(after.HeapAlloc)/(1024*1024),
		deltaMB,
		float64(after.HeapInuse)/(1024*1024),
	)
	if deltaMB > 100.0 {
		t.Fatalf("100k non-prefix wordlist heap increase %.1f MB exceeds 100 MB budget", deltaMB)
	}
	ctx := context.Background()
	if !c.Check(ctx, "mem_test", "前缀"+targetHit+"后缀") {
		t.Fatal("expected 100k checker to match generated placeholder term")
	}
	if c.Check(ctx, "mem_test", "Daft Punk - Instant Crush (Official Video)") {
		t.Fatal("unexpected hit on clean ASCII text")
	}
	runtime.KeepAlive(c)
}

func BenchmarkWordlistChecker_100kNonPrefix(b *testing.B) {
	terms := generateNonPrefixPlaceholderTerms(100000)
	c, err := NewWordlistChecker(terms, nil, nil)
	if err != nil {
		b.Fatal(err)
	}
	hitSample := "点一首 " + terms[77777] + " 现场版"
	cleanSample := "YOASOBI - 夜に駆ける (Official Music Video) 深夜电台现场版"
	cleanASCII := "Daft Punk - Instant Crush (Official Video) ft. Julian Casablancas"
	terms = nil
	ctx := context.Background()

	b.ResetTimer()
	b.Run("clean_cjk_100k", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			if c.Check(ctx, "bench100k", cleanSample) {
				b.Fatal("unexpected hit")
			}
		}
	})
	b.Run("clean_ascii_100k", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			if c.Check(ctx, "bench100k", cleanASCII) {
				b.Fatal("unexpected hit")
			}
		}
	})
	b.Run("hit_100k", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			if !c.Check(ctx, "bench100k", hitSample) {
				b.Fatal("expected hit")
			}
		}
	})
}
