package main

import (
	"bufio"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/mdp/qrterminal/v3"
	"golang.org/x/term"

	"github.com/luckybot-dev/MusicGo/server/internal/mygo/i18n"
	"github.com/luckybot-dev/MusicGo/server/internal/mygo/music"
	"github.com/luckybot-dev/MusicGo/server/internal/mygo/plugin"
	"github.com/luckybot-dev/MusicGo/server/internal/source"
	fakesrc "github.com/luckybot-dev/MusicGo/server/internal/source/fake"
	"github.com/luckybot-dev/MusicGo/server/internal/source/mygosrc"
	youtubesrc "github.com/luckybot-dev/MusicGo/server/internal/source/youtube"
	"github.com/luckybot-dev/MusicGo/server/internal/store"
)

// mygoVersion 是插件运行时对应的 mygo-music 版本，插件用 minAppVersion 与它比较。
const mygoVersion = "0.1.26"

func initPlugins() {
	i18n.SetLanguage(i18n.Chinese)
	plugin.SetAppVersion(mygoVersion)
}

// pluginDirs 是插件目录和它们的数据目录，默认在数据库旁边。
func pluginDirs(db string) (dir, data string) {
	root := envOr("MUSICGO_PLUGIN_DIR", filepath.Join(filepath.Dir(db), "plugins"))
	// 插件会用自己的目录拼 file:// 地址，必须是绝对路径。
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	return root, filepath.Join(root, ".data")
}

// buildSources 注册音源：自带的加上装好的插件。list（MUSICGO_SOURCES，逗号分隔）
// 不为空时只开列出的；没开的音源既不认链接也不能搜索。
func buildSources(list string, builtin []source.Source, plugins []*mygosrc.Source) (*source.Registry, error) {
	all := append([]source.Source{}, builtin...)
	audio := map[string]*mygosrc.Source{}
	for _, p := range plugins {
		all = append(all, p)
		audio[p.Name()] = p
	}
	byName := map[string]source.Source{}
	var names []string
	for _, s := range all {
		if byName[s.Name()] != nil {
			return nil, fmt.Errorf("有两个音源都叫 %q", s.Name())
		}
		byName[s.Name()] = s
		names = append(names, s.Name())
	}
	want := names
	if strings.TrimSpace(list) != "" {
		want = nil
		for _, name := range strings.Split(list, ",") {
			if name = strings.TrimSpace(name); name == "" {
				continue
			}
			if byName[name] == nil {
				return nil, fmt.Errorf("MUSICGO_SOURCES 里的 %q 不存在（可用：%s）", name, strings.Join(names, "、"))
			}
			want = append(want, name)
		}
	}
	if len(want) == 0 {
		return nil, fmt.Errorf("MUSICGO_SOURCES 没有开启任何音源")
	}
	reg := source.NewRegistry()
	for _, name := range want {
		reg.Register(byName[name])
		if p := audio[name]; p != nil {
			reg.RegisterAudio(name, p.Label(), p)
		}
	}
	return reg, nil
}

// loadSources 加载自带音源和插件。装坏的插件只记日志，不影响启动。
func loadSources(db, ytBase string, st *store.Store, logger *slog.Logger) (*source.Registry, func(), error) {
	initPlugins()
	dir, data := pluginDirs(db)
	found := plugin.Discover(dir, data)
	var plugins []*mygosrc.Source
	taken := map[string]bool{}
	for _, name := range plugin.Reserved {
		taken[name] = true
	}
	for _, p := range found {
		s, err := mygosrc.New(p, st)
		if err != nil {
			logger.Warn("plugin left out", "reason", err.Error())
			continue
		}
		if taken[s.Name()] {
			logger.Warn("plugin left out", "reason", "已经有音源叫 "+s.Name())
			continue
		}
		taken[s.Name()] = true
		plugins = append(plugins, s)
	}
	reg, err := buildSources(os.Getenv("MUSICGO_SOURCES"), []source.Source{
		fakesrc.New(), youtubesrc.New(os.Getenv("YOUTUBE_API_KEY"), ytBase, nil, st),
	}, plugins)
	return reg, func() {
		for _, p := range found {
			p.Close()
		}
	}, err
}

const pluginUsage = `用法：
  musicgo plugin list
  musicgo plugin install OWNER/REPO | 目录 | 压缩包 [--yes]
  musicgo plugin remove ID
  musicgo plugin set ID KEY        按提示输入值，不显示也不进命令历史；也可用管道传入
  musicgo plugin signin ID | signout ID

插件目录默认是数据库旁边的 plugins，可用 --db 或 MUSICGO_PLUGIN_DIR 指定。
先停服务再改插件，改完重新启动。`

func cmdPlugin(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("缺少子命令\n%s", pluginUsage)
	}
	fs := flag.NewFlagSet("plugin", flag.ContinueOnError)
	db := fs.String("db", dbPath(), "SQLite 数据库路径（插件目录默认在它旁边）")
	yes := fs.Bool("yes", false, "不询问，直接安装")
	// 选项写在参数前后都行。
	var pos []string
	for rest := args[1:]; len(rest) > 0; {
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if rest = fs.Args(); len(rest) > 0 {
			pos, rest = append(pos, rest[0]), rest[1:]
		}
	}
	initPlugins()
	dir, data := pluginDirs(*db)
	need := func(n int) error {
		if len(pos) != n {
			return fmt.Errorf("参数不对\n%s", pluginUsage)
		}
		return nil
	}
	find := func() (*plugin.Plugin, error) {
		for _, p := range plugin.Discover(dir, data) {
			if p.Info().ID == pos[0] {
				return p, nil
			}
		}
		return nil, fmt.Errorf("没有装 %q；用 musicgo plugin list 查看", pos[0])
	}

	switch args[0] {
	case "list":
		plugins := plugin.Discover(dir, data)
		if len(plugins) == 0 {
			fmt.Println("还没有装插件。可以在 https://music.egoist.dev/zh/plugins 找。")
		}
		for _, p := range plugins {
			info := p.Info()
			from := "本地"
			if o := p.Origin(); o != nil {
				from = o.Repo + " " + o.Version
			}
			fmt.Printf("%s\t%s\t%s\n", info.ID, info.Name, from)
			for _, s := range info.Settings {
				state := "未设置"
				if p.Setting(s.Key) != "" {
					state = "已设置"
				}
				fmt.Printf("  设置 %s\t%s（%s）\n", s.Key, s.Label, state)
			}
		}
		return nil

	case "install":
		if err := need(1); err != nil {
			return err
		}
		return installPlugin(pos[0], dir, *yes)

	case "remove":
		if err := need(1); err != nil {
			return err
		}
		p, err := find()
		if err != nil {
			return err
		}
		if err := p.Remove(nil); err != nil {
			return err
		}
		fmt.Printf("已删除 %s。登录信息还在 %s，不再用就手动删掉。\n", pos[0], filepath.Join(data, pos[0]))
		return nil

	case "set":
		if err := need(2); err != nil {
			return err
		}
		p, err := find()
		if err != nil {
			return err
		}
		known := false
		for _, s := range p.Info().Settings {
			known = known || s.Key == pos[1]
		}
		if !known {
			return fmt.Errorf("%s 没有叫 %q 的设置", pos[0], pos[1])
		}
		warnRunning()
		value, err := readValue(pos[1])
		if err != nil {
			return err
		}
		if err := p.SetSetting(pos[1], value); err != nil {
			return err
		}
		fmt.Println("已保存，重启服务后生效。")
		return nil

	case "signin":
		if err := need(1); err != nil {
			return err
		}
		p, err := find()
		if err != nil {
			return err
		}
		defer p.Close()
		if !p.Can("signIn") {
			return fmt.Errorf("%s 不需要登录", pos[0])
		}
		warnRunning()
		shown := ""
		p.OnSignInPrompt(func(prompt music.SignInPrompt) {
			if prompt.QR != "" && prompt.QR != shown {
				shown = prompt.QR
				qrterminal.GenerateHalfBlock(prompt.QR, qrterminal.L, os.Stdout)
			}
			if prompt.Text != "" {
				fmt.Println(prompt.Text)
			}
		})
		account, err := p.SignIn()
		if err != nil {
			return err
		}
		fmt.Printf("已登录：%s。重启服务后生效。\n", account.Name)
		return nil

	case "signout":
		if err := need(1); err != nil {
			return err
		}
		p, err := find()
		if err != nil {
			return err
		}
		defer p.Close()
		return p.SignOut()
	}
	return fmt.Errorf("未知子命令 %q\n%s", args[0], pluginUsage)
}

// warnRunning 提醒先停服务：运行中的插件会把内存里的旧登录信息写回去。
func warnRunning() {
	fmt.Fprintln(os.Stderr, "提醒：请先停止 MusicGo 服务，否则运行中的插件可能用旧的登录信息盖掉这次修改。")
}

// readValue 读一个设置值：终端里不回显，管道则读第一行。
func readValue(key string) (string, error) {
	if fd := int(os.Stdin.Fd()); term.IsTerminal(fd) {
		fmt.Fprintf(os.Stderr, "%s（输入不显示）：", key)
		b, err := term.ReadPassword(fd)
		fmt.Fprintln(os.Stderr)
		return string(b), err
	}
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		return "", fmt.Errorf("没有读到 %s 的值", key)
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func installPlugin(from, dir string, yes bool) error {
	var pending *plugin.Pending
	var err error
	if _, statErr := os.Stat(from); statErr == nil {
		pending, err = plugin.Open(from, dir)
	} else {
		var repo string
		if repo, err = plugin.ParseRepo(from); err != nil {
			return err
		}
		fmt.Printf("正在从 github.com/%s 下载…\n", repo)
		pending, err = plugin.Fetch(repo, dir)
	}
	if err != nil {
		return err
	}
	m := pending.Manifest
	fmt.Printf("%s（%s）%s\n", m.Name, m.ID, pending.Version)
	network := strings.Join(m.Permissions.Network, "、")
	switch {
	case network == "":
		network = "无"
	case strings.Contains(network, "*") && containsAny(m.Permissions.Network):
		network = "任何地址，包括这台服务器所在的内网"
	}
	fmt.Println("能访问：", network)
	if len(m.Permissions.Process) > 0 {
		fmt.Println("它还想启动程序：", strings.Join(m.Permissions.Process, "、"), "—— MusicGo 不允许，用到这些程序的歌放不了。")
	}
	if m.Playback == music.PlaybackRemote {
		pending.Discard()
		return fmt.Errorf("这个插件自己控制播放设备，MusicGo 用不了")
	}
	if !yes {
		fmt.Print("插件是第三方代码，确定安装吗？[y/N] ")
		answer, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(answer)); a != "y" && a != "yes" {
			pending.Discard()
			return fmt.Errorf("没有安装")
		}
	}
	if err := pending.Install(dir); err != nil {
		return err
	}
	fmt.Println("已安装，重启服务后生效。")
	return nil
}

func containsAny(hosts []string) bool {
	for _, h := range hosts {
		if h == "*" {
			return true
		}
	}
	return false
}
