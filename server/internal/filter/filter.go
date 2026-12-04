// Package filter 提供服务端内容拦截接口 Checker 与基于开源 Aho-Corasick / OpenCC / NFKC 的实现。
//
// 词表属于运行时的外部数据，不随仓库或二进制分发；本包代码与测试不含任何真实词表。
// 后续如需接入模型判断，只需实现 Checker 接口即可平滑替换或组合。
package filter

import (
	"context"
	"fmt"
	"log/slog"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"unicode"

	ahocorasick "github.com/rrethy/ahocorasick"
	opencc "github.com/yanmingcao/opencc-go"
	"golang.org/x/text/unicode/norm"
)

const (
	// CodeContentBlocked 是内容被拦截时的稳定错误码。
	CodeContentBlocked = "content_blocked"
	// BlockedMessage 是返回给调用方的固定提示，不回显输入、标题或命中词。
	BlockedMessage = "这个内容不能在这里点，换一首吧。"
	// Placeholder 是出口兜底检查命中时替换外部文字的占位文案。
	Placeholder = "（内容已隐藏）"
)

// Checker 定义内容拦截接口，便于将来接入模型判断或多级组合检查。
// 实现必须并发安全。
type Checker interface {
	// Check 检查传入的一组文本；命中拦截返回 true。
	// entry 仅用于安全计数与审计日志（不记录文本与命中词）。
	Check(ctx context.Context, entry string, texts ...string) bool
	// Enabled 表示拦截器是否已开启。
	Enabled() bool
}

// NopChecker 在未配置词表目录时使用：一律放行，Enabled() 返回 false。
type NopChecker struct{}

func (NopChecker) Check(_ context.Context, _ string, _ ...string) bool { return false }
func (NopChecker) Enabled() bool                                       { return false }

// SanitizeText 检查外部文字；若命中拦截则替换为 Placeholder。
func SanitizeText(ctx context.Context, c Checker, entry, text string) string {
	if c == nil || !c.Enabled() || text == "" {
		return text
	}
	if c.Check(ctx, entry, text) {
		return Placeholder
	}
	return text
}

// openccT2S 与 internal/lyrics 保持一致，使用内嵌字典完成纯 Go 繁转简（无 cgo、无外部数据文件）。
const openccT2S = `{"name":"t2s","segmentation":{"type":"mmseg","dict":{"type":"text","file":"TSPhrases.txt"}},"conversion_chain":[{"dict":{"type":"group","dicts":[{"type":"text","file":"TSPhrases.txt"},{"type":"text","file":"TSCharacters.txt"}]}}]}`

var (
	openccMu       sync.Mutex
	openccReady    atomic.Bool
	openccConv     *opencc.SimpleConverter
	openccInitErr  error
	openccInitFunc = func() (*opencc.SimpleConverter, error) {
		return opencc.NewSimpleConverterFromData([]byte(openccT2S))
	}
)

// ensureOpenCC 确保繁转简转换器已成功初始化；初始化完成后走 atomic.Bool 无锁快路径，失败时返回错误（不静默降级）。
func ensureOpenCC() (*opencc.SimpleConverter, error) {
	if openccReady.Load() {
		if openccInitErr != nil {
			return nil, openccInitErr
		}
		if openccConv == nil {
			return nil, fmt.Errorf("opencc converter is nil")
		}
		return openccConv, nil
	}
	openccMu.Lock()
	defer openccMu.Unlock()
	if !openccReady.Load() {
		openccConv, openccInitErr = openccInitFunc()
		openccReady.Store(true)
	}
	if openccInitErr != nil {
		return nil, openccInitErr
	}
	if openccConv == nil {
		return nil, fmt.Errorf("opencc converter is nil")
	}
	return openccConv, nil
}

// Normalize 对文本执行 NFKC、去零宽格式字符与剩余组合附加符号、繁转简和小写折叠。
func Normalize(s string) string {
	if s == "" {
		return ""
	}
	if !hasNonASCII(s) {
		return strings.ToLower(s)
	}
	s = norm.NFKC.String(s)
	s = stripFormatAndMarkRunes(s)
	if conv, err := ensureOpenCC(); err == nil && conv != nil {
		s = conv.Convert(s)
	}
	return strings.ToLower(s)
}

func hasNonASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return true
		}
	}
	return false
}

func stripFormatAndMarkRunes(s string) string {
	hasStrip := false
	for _, r := range s {
		if unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Mn, r) {
			hasStrip = true
			break
		}
	}
	if !hasStrip {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if !unicode.Is(unicode.Cf, r) && !unicode.Is(unicode.Mn, r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// CompactBetweenHan 去掉中文字（Han）之间的空格与标点符号，用于二次匹配。
// 保留字母/数字附近的空白与符号，以免破坏纯字母数字词的整词边界。
func CompactBetweenHan(s string) string {
	runes := []rune(s)
	n := len(runes)
	if n < 3 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	changed := false
	i := 0
	for i < n {
		r := runes[i]
		if !unicode.Is(unicode.Han, r) {
			b.WriteRune(r)
			i++
			continue
		}
		b.WriteRune(r)
		i++
		// 向后探查连续的空白/标点/符号；仅当紧随其后的仍是汉字时才丢弃。
		j := i
		for j < n && isSeparatorRune(runes[j]) {
			j++
		}
		if j > i && j < n && unicode.Is(unicode.Han, runes[j]) {
			changed = true
			i = j
		}
	}
	if !changed {
		return s
	}
	return b.String()
}

func isSeparatorRune(r rune) bool {
	// 不跨越结构边界（换行、制表符、管道符），避免跨字段或跨行拼接误伤。
	switch r {
	case '\n', '\r', '\t', '|':
		return false
	}
	if unicode.Is(unicode.Han, r) || unicode.IsLetter(r) || unicode.IsDigit(r) {
		return false
	}
	return unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) || unicode.Is(unicode.Mn, r)
}

// needsASCIIWordBoundaryBytes 判断纯 ASCII 匹配字节串（含多词 ASCII 短语）是否需首尾整词边界匹配：
// 全为 ASCII 且首尾均为字母/数字时返回 true，防止子串误伤或放行表过度放行。
func needsASCIIWordBoundaryBytes(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	for _, c := range b {
		if c >= 0x80 {
			return false
		}
	}
	return isASCIIAlnumByte(b[0]) && isASCIIAlnumByte(b[len(b)-1])
}

func isASCIIAlnumByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9')
}

// WordlistChecker 基于双数组 Trie Aho-Corasick 的只读词表拦截器，并发安全。
type WordlistChecker struct {
	blockAC *ahocorasick.Matcher
	allowAC *ahocorasick.Matcher

	termCount  int
	allowCount int
	logger     *slog.Logger

	countsMu sync.RWMutex
	counts   map[string]*atomic.Int64
}

// NewWordlistChecker 从内存中的词条切片构造检查器（主要用于加载器与测试）。
// OpenCC 初始化失败或 blockedTerms 为空（含精确放行后为空）时返回错误。
func NewWordlistChecker(blockedTerms, allowTerms []string, logger *slog.Logger) (*WordlistChecker, error) {
	if _, err := ensureOpenCC(); err != nil {
		return nil, fmt.Errorf("初始化繁转简转换器失败: %w", err)
	}

	allowExact := make(map[string]struct{}, len(allowTerms))
	allowPatterns := make([]string, 0, len(allowTerms))
	allowSeen := make(map[string]struct{}, len(allowTerms))
	addAllow := func(p string) {
		if p == "" {
			return
		}
		allowExact[p] = struct{}{}
		if _, ok := allowSeen[p]; !ok {
			allowSeen[p] = struct{}{}
			allowPatterns = append(allowPatterns, p)
		}
	}
	for _, raw := range allowTerms {
		normTerm := strings.TrimSpace(Normalize(raw))
		if normTerm == "" {
			continue
		}
		addAllow(normTerm)
		if compact := CompactBetweenHan(normTerm); compact != "" && compact != normTerm {
			addAllow(compact)
		}
	}

	blockPatterns := make([]string, 0, len(blockedTerms))
	blockSeen := make(map[string]struct{}, len(blockedTerms))
	addBlock := func(p string) {
		if p == "" {
			return
		}
		if _, allowed := allowExact[p]; allowed {
			return
		}
		if _, ok := blockSeen[p]; !ok {
			blockSeen[p] = struct{}{}
			blockPatterns = append(blockPatterns, p)
		}
	}
	for _, raw := range blockedTerms {
		normTerm := strings.TrimSpace(Normalize(raw))
		if normTerm == "" {
			continue
		}
		// 若原词或去间隔后的词已被精确放行，则整条跳过
		compact := CompactBetweenHan(normTerm)
		if _, ok := allowExact[normTerm]; ok {
			continue
		}
		if compact != "" {
			if _, ok := allowExact[compact]; ok {
				continue
			}
		}
		addBlock(normTerm)
		if compact != "" && compact != normTerm {
			addBlock(compact)
		}
	}

	if len(blockPatterns) == 0 {
		return nil, ErrEmptyWordlist
	}

	// 释放构建期去重 map 以便及时回收临时内存
	blockSeen = nil
	allowSeen = nil
	allowExact = nil

	termCount := len(blockPatterns)
	allowCount := len(allowPatterns)

	blockAC := ahocorasick.CompileStrings(blockPatterns)
	blockPatterns = nil

	var allowAC *ahocorasick.Matcher
	if allowCount > 0 {
		allowAC = ahocorasick.CompileStrings(allowPatterns)
		allowPatterns = nil
	}

	if termCount >= 10000 {
		// 大词表仅在启动时构建一次，主动归还构建期临时页以控制常驻内存（RSS）
		runtime.GC()
		debug.FreeOSMemory()
	}

	return &WordlistChecker{
		blockAC:    blockAC,
		allowAC:    allowAC,
		termCount:  termCount,
		allowCount: allowCount,
		logger:     logger,
		counts:     map[string]*atomic.Int64{},
	}, nil
}

func (c *WordlistChecker) Enabled() bool   { return c != nil && c.blockAC != nil }
func (c *WordlistChecker) TermCount() int  { return c.termCount }
func (c *WordlistChecker) AllowCount() int { return c.allowCount }

// Check 对每段文本执行两轮检查（规范化后、以及去掉汉字间空白符号后）。
// 命中后仅记录入口名与计数，不记录任何输入文本或命中词。
func (c *WordlistChecker) Check(_ context.Context, entry string, texts ...string) bool {
	if c == nil || c.blockAC == nil {
		return false
	}
	for _, raw := range texts {
		if raw == "" {
			continue
		}
		normText := Normalize(raw)
		if normText == "" {
			continue
		}
		if c.matches(normText) {
			c.recordHit(entry)
			return true
		}
		if compact := CompactBetweenHan(normText); compact != normText {
			if c.matches(compact) {
				c.recordHit(entry)
				return true
			}
		}
	}
	return false
}

type span struct {
	start int
	end   int
}

func (c *WordlistChecker) matches(normText string) bool {
	data := []byte(normText)
	hits := c.blockAC.FindAllByteSlice(data)
	if len(hits) == 0 {
		return false
	}
	var allowSpans []span
	allowComputed := false

	for _, m := range hits {
		start := m.Index
		endExcl := m.Index + len(m.Word)
		if start < 0 || endExcl > len(data) || start >= endExcl {
			continue
		}
		if needsASCIIWordBoundaryBytes(m.Word) {
			if !hasASCIIWordBoundary(data, start, endExcl) {
				continue
			}
		}
		if c.allowAC != nil {
			if !allowComputed {
				allowComputed = true
				allowSpans = c.findAllowSpans(data)
			}
			if coveredByAny(start, endExcl, allowSpans) {
				continue
			}
		}
		return true
	}
	return false
}

func (c *WordlistChecker) findAllowSpans(data []byte) []span {
	hits := c.allowAC.FindAllByteSlice(data)
	if len(hits) == 0 {
		return nil
	}
	out := make([]span, 0, len(hits))
	for _, m := range hits {
		start := m.Index
		endExcl := m.Index + len(m.Word)
		if start < 0 || endExcl > len(data) || start >= endExcl {
			continue
		}
		if needsASCIIWordBoundaryBytes(m.Word) {
			if !hasASCIIWordBoundary(data, start, endExcl) {
				continue
			}
		}
		out = append(out, span{start: start, end: endExcl})
	}
	return out
}

func coveredByAny(start, end int, spans []span) bool {
	for _, sp := range spans {
		if sp.start <= start && end <= sp.end {
			return true
		}
	}
	return false
}

func hasASCIIWordBoundary(data []byte, start, endExcl int) bool {
	if start > 0 && isASCIIAlnumByte(data[start-1]) {
		return false
	}
	if endExcl < len(data) && isASCIIAlnumByte(data[endExcl]) {
		return false
	}
	return true
}

func (c *WordlistChecker) recordHit(entry string) {
	if entry == "" {
		entry = "unknown"
	}
	counter := c.counterFor(entry)
	total := counter.Add(1)
	if c.logger != nil {
		// 硬性规则：日志只记入口和次数，不记录输入、标题或命中词。
		c.logger.Info("content blocked", "entry", entry, "count", total)
	}
}

func (c *WordlistChecker) counterFor(entry string) *atomic.Int64 {
	c.countsMu.RLock()
	ctr, ok := c.counts[entry]
	c.countsMu.RUnlock()
	if ok {
		return ctr
	}
	c.countsMu.Lock()
	defer c.countsMu.Unlock()
	if ctr, ok = c.counts[entry]; ok {
		return ctr
	}
	ctr = &atomic.Int64{}
	c.counts[entry] = ctr
	return ctr
}

// Counts 返回各入口的累计拦截次数快照。
func (c *WordlistChecker) Counts() map[string]int64 {
	c.countsMu.RLock()
	defer c.countsMu.RUnlock()
	out := make(map[string]int64, len(c.counts))
	for k, v := range c.counts {
		out[k] = v.Load()
	}
	return out
}
