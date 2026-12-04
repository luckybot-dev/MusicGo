package filter

import (
	"bufio"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	// EnvFilterDir 指向服务端外部词表目录（读取其中所有 .txt，一行一词）。
	EnvFilterDir = "MUSICGO_FILTER_DIR"
	// EnvFilterAllow 可选放行词文件路径（一行一词，支持 # 注释）。
	EnvFilterAllow = "MUSICGO_FILTER_ALLOW"
)

var (
	// ErrEmptyWordlist 表示已配置词表目录但未加载到任何有效词条。
	ErrEmptyWordlist = errors.New("内容拦截词表为空")
)

// LoadFromEnv 按环境变量加载内容拦截器：
//   - 未配置 MUSICGO_FILTER_DIR：返回 NopChecker 且不报错，日志明确记录“内容拦截未开启”；
//   - 已配置但目录不可读、无 .txt 或词表为空（或放行文件不可读）：返回错误，拒绝静默放行。
func LoadFromEnv(getenv func(string) string, logger *slog.Logger) (Checker, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	dir := strings.TrimSpace(getenv(EnvFilterDir))
	allowPath := strings.TrimSpace(getenv(EnvFilterAllow))
	if dir == "" {
		if logger != nil {
			logger.Info("内容拦截未开启", "reason", "未配置 "+EnvFilterDir)
		}
		return NopChecker{}, nil
	}
	return LoadFromDir(dir, allowPath, logger)
}

// LoadFromDir 从指定外部目录读取全部 .txt 词表文件，以及可选的放行文件。
func LoadFromDir(dir, allowPath string, logger *slog.Logger) (*WordlistChecker, error) {
	info, err := os.Stat(dir)
	if err != nil {
		return nil, fmt.Errorf("无法读取内容拦截词表目录: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("内容拦截词表路径不是目录")
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("无法列出内容拦截词表目录: %w", err)
	}

	var files []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if strings.EqualFold(filepath.Ext(e.Name()), ".txt") {
			files = append(files, filepath.Join(dir, e.Name()))
		}
	}
	sort.Strings(files)
	if len(files) == 0 {
		return nil, fmt.Errorf("内容拦截词表目录中未找到 .txt 文件: %w", ErrEmptyWordlist)
	}

	var blockedTerms []string
	for _, path := range files {
		lines, err := readTermFile(path, false)
		if err != nil {
			return nil, fmt.Errorf("读取词表文件失败: %w", err)
		}
		blockedTerms = append(blockedTerms, lines...)
	}

	var allowTerms []string
	if allowPath != "" {
		lines, err := readTermFile(allowPath, true)
		if err != nil {
			return nil, fmt.Errorf("读取放行词表失败: %w", err)
		}
		allowTerms = lines
	}

	checker, err := NewWordlistChecker(blockedTerms, allowTerms, logger)
	if err != nil {
		return nil, err
	}
	if logger != nil {
		logger.Info("内容拦截已开启", "files", len(files), "terms", checker.TermCount(), "allow_terms", checker.AllowCount())
	}
	return checker, nil
}

func readTermFile(path string, allowComments bool) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var out []string
	sc := bufio.NewScanner(f)
	// 允许较长单行，避免异常长词条导致 scanner 提前失败
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	first := true
	for sc.Scan() {
		line := sc.Text()
		if first {
			line = strings.TrimPrefix(line, "\ufeff")
			first = false
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if allowComments && strings.HasPrefix(line, "#") {
			continue
		}
		out = append(out, line)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
