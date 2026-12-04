// musicgo 是 MusicGo 服务端：一个二进制包含 serve（服务器）、admin（用户/令牌管理）
// 和一个很薄的客户端 CLI（建房、加入、点歌、看队列、切歌、实时查看）。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"text/template"
	"time"

	"github.com/coder/websocket"
	"github.com/luckybot-dev/MusicGo/mcp/remote"
	"github.com/luckybot-dev/MusicGo/server/internal/api"
	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	"github.com/luckybot-dev/MusicGo/server/internal/filter"
	"github.com/luckybot-dev/MusicGo/server/internal/lark"
	"github.com/luckybot-dev/MusicGo/server/internal/lyrics"
	"github.com/luckybot-dev/MusicGo/server/internal/server"
	"github.com/luckybot-dev/MusicGo/server/internal/store"
)

const defaultAddr = "127.0.0.1"
const defaultPort = 8870

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	cmd := os.Args[1]
	args := os.Args[2:]
	var err error
	switch cmd {
	case "serve":
		err = cmdServe(args)
	case "admin":
		err = cmdAdmin(args)
	case "plugin":
		err = cmdPlugin(args)
	case "room", "queue", "playback", "live", "me", "search", "tracks":
		err = cmdClient(cmd, args)
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "musicgo: %v\n", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Print(`musicgo — MusicGo 服务端

用法：
  musicgo serve [--addr H] [--port N] [--db PATH]
  musicgo admin create-user --kind human|agent --name NAME [--db PATH]
  musicgo admin revoke-token --token TOKEN [--db PATH]
  musicgo plugin list | install | remove | set | signin | signout
  musicgo me
  musicgo room create --name NAME
  musicgo room join --room ID --code CODE
  musicgo room info --room ID
  musicgo queue add --room ID (--url URL | --source S --track-id ID) [--on-behalf-of UID]
  musicgo queue list --room ID
  musicgo playback skip --room ID --entry ID
  musicgo live --room ID
  musicgo search --source NAME --q QUERY

客户端命令通用参数：--server URL（默认 http://127.0.0.1:8870，或 MUSICGO_SERVER）、
--token（或 MUSICGO_TOKEN）。数据库默认 musicgo.db（或 MUSICGO_DB）。
`)
}

func dbPath() string {
	if p := os.Getenv("MUSICGO_DB"); p != "" {
		return p
	}
	return "musicgo.db"
}

// ---- serve ----

func cmdServe(args []string) error {
	ctx := context.Background()
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	addr := fs.String("addr", envOr("MUSICGO_ADDR", defaultAddr), "监听地址（默认取 MUSICGO_ADDR）")
	port := fs.Int("port", envPort(), "监听端口（默认取 MUSICGO_PORT）")
	db := fs.String("db", dbPath(), "SQLite 数据库路径")
	ytBase := fs.String("yt-base-url", "", "YouTube API base URL（测试用）")
	lyricsCache := fs.String("lyrics-cache", envOr("MUSICGO_LYRICS_CACHE_DIR", filepath.Join(filepath.Dir(dbPath()), "lyrics-cache")), "歌词缓存目录（默认在数据库旁边）")
	fs.Parse(args)
	lyricsCacheSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "lyrics-cache" {
			lyricsCacheSet = true
		}
	})
	if !lyricsCacheSet {
		// --db 可能改到别处，默认缓存目录跟着它走
		*lyricsCache = envOr("MUSICGO_LYRICS_CACHE_DIR", filepath.Join(filepath.Dir(*db), "lyrics-cache"))
	}

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	contentFilter, err := filter.LoadFromEnv(os.Getenv, logger)
	if err != nil {
		return fmt.Errorf("内容拦截初始化失败: %w", err)
	}

	st, err := store.Open(*db)
	if err != nil {
		return fmt.Errorf("打开数据库: %w", err)
	}
	defer st.Close()

	// 端口占用检查：本机有其他服务，绝不抢占
	ln, err := net.Listen("tcp", net.JoinHostPort(*addr, strconv.Itoa(*port)))
	if err != nil {
		return fmt.Errorf("端口 %s:%d 已被占用（本机有其他服务）：%w；请用 --port 换一个端口", *addr, *port, err)
	}

	reg, closePlugins, err := loadSources(*db, *ytBase, st, logger)
	if err != nil {
		return err
	}
	defer closePlugins()
	reg.SetFilter(contentFilter)

	rt, err := server.New(server.Config{
		DBPath:         *db,
		YouTubeAPIKey:  os.Getenv("YOUTUBE_API_KEY"),
		YTBaseURL:      *ytBase,
		YTSearchPerMin: 10,
		SourceURL:      sourceURL(),
		Filter:         contentFilter,
	}, st, domain.RealClock{}, reg, logger)
	if err != nil {
		return err
	}
	defer rt.Close()

	// 歌词源：三个源默认都开，均可用 MUSICGO_LYRICS_* 关闭；结果缓存在
	// 数据库旁边，开播时预取当前和下一首。
	lyricsOpts := lyrics.OptionsFromEnv(os.Getenv)
	lyricsOpts.Filter = contentFilter
	lyricsSvc := lyrics.NewService(
		lyrics.SourcesFromEnv(os.Getenv, *lyricsCache, &http.Client{Timeout: 8 * time.Second}),
		lyricsOpts,
	)
	rt.SetPlaybackStarted(func(_ string, current, next *domain.Track) {
		if current != nil {
			lyricsSvc.Prefetch(*current)
		}
		if next != nil {
			lyricsSvc.Prefetch(*next)
		}
	})

	app := api.New(rt, st, reg, domain.RealClock{}, logger, 10, lyricsSvc)

	// 托管网页构建产物（目录不存在则跳过）
	webDist := envOr("MUSICGO_WEB_DIST", "web/dist")
	statics := api.NewStaticHandler(webDist, logger)
	routes := app.Routes()
	srv := &http.Server{Handler: api.NewRootHandler(routes, remote.Handler(routes, logger), statics)}

	// 飞书接入（凭据缺失则关闭，服务照常）
	var runner *lark.Runner
	var syncer *lark.Syncer
	var notifier *lark.Notifier
	larkCfg, err := lark.LoadConfig()
	if err != nil {
		return err
	}
	if larkCfg.Enabled() {
		client := lark.NewSDKClient(larkCfg)
		bot := lark.NewBot(larkCfg, st, rt, reg, domain.RealClock{}, client, logger)
		syncer = bot.Syncer()
		// 重启恢复：按 lark_chats 重建全部卡片同步 worker 与状态通知 worker
		syncer.RestoreAll()
		bot.Notifier().RestoreAll()
		notifier = bot.Notifier()
		runner = lark.NewRunner(larkCfg, bot)
		go func() {
			logger.Info("lark enabled", "domain", larkCfg.BaseURL, "app_id_prefix", idPrefix(larkCfg.AppID))
			logger.Info("lark search module", "enabled", larkCfg.SearchEnabled) // 默认关闭
			if err := runner.Start(ctx); err != nil {
				logger.Error("lark ws stopped", "err", err)
			}
		}()
	} else {
		logger.Info("lark disabled", "reason", "未配置 MUSICGO_LARK_APP_ID / MUSICGO_LARK_APP_SECRET")
	}

	go func() {
		if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			logger.Error("serve", "err", err)
			os.Exit(1)
		}
	}()
	logger.Info("listening", "addr", ln.Addr().String(), "db", *db, "youtube", os.Getenv("YOUTUBE_API_KEY") != "",
		"sources", reg.Names(), "web_dist", statics.Enabled(), "lyrics_cache", *lyricsCache, "content_filter", contentFilter.Enabled())

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop
	logger.Info("shutting down")
	if runner != nil {
		runner.Close()
	}
	if syncer != nil {
		syncer.StopAll()
	}
	if notifier != nil {
		notifier.StopAll()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); !errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return srv.Close() // 还在听歌的连接不会自己结束，直接断开
}

// ---- admin ----

func cmdAdmin(args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("admin 需要 create-user 或 revoke-token")
	}
	sub := args[0]
	fs := flag.NewFlagSet("admin "+sub, flag.ExitOnError)
	_ = fs.String("db", dbPath(), "SQLite 数据库路径")
	_ = fs.String("kind", domain.KindHuman, "用户类型 human|agent")
	_ = fs.String("name", "", "用户名")
	_ = fs.String("token", "", "要吊销的令牌")
	fs.Parse(args[1:])
	// 取值
	db := flagValue(fs, "db")
	kind := flagValue(fs, "kind")
	name := flagValue(fs, "name")
	tokenFlag := flagValue(fs, "token")

	st, err := store.Open(db)
	if err != nil {
		return err
	}
	defer st.Close()
	ctx := context.Background()

	switch sub {
	case "create-user":
		if name == "" {
			return fmt.Errorf("缺少 --name")
		}
		if kind != domain.KindHuman && kind != domain.KindAgent {
			return fmt.Errorf("--kind 只能是 human 或 agent")
		}
		contentFilter, err := filter.LoadFromEnv(os.Getenv, nil)
		if err != nil {
			return fmt.Errorf("内容拦截初始化失败: %w", err)
		}
		if contentFilter.Check(ctx, "username", name) {
			return fmt.Errorf("%s: %s", filter.CodeContentBlocked, filter.BlockedMessage)
		}
		u := store.User{ID: domain.NewID("u_"), Kind: kind, Name: name, CreatedAt: time.Now().UTC()}
		if err := st.CreateUser(ctx, u); err != nil {
			return err
		}
		raw := domain.NewToken()
		if err := st.CreateToken(ctx, store.Token{ID: domain.NewID("tk_"), UserID: u.ID, Hash: domain.HashToken(raw), Name: "cli", CreatedAt: time.Now().UTC()}); err != nil {
			return err
		}
		fmt.Printf("用户创建成功。\nuser_id: %s\nkind:    %s\nname:    %s\n令牌（只显示这一次，请妥善保存）:\n  %s\n", u.ID, u.Kind, u.Name, raw)
		return nil
	case "revoke-token":
		if tokenFlag == "" {
			return fmt.Errorf("缺少 --token")
		}
		ok, err := st.RevokeToken(ctx, tokenFlag)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("令牌不存在或已吊销")
		}
		fmt.Println("令牌已吊销。")
		return nil
	default:
		return fmt.Errorf("未知 admin 命令 %q", args[0])
	}
}

// ---- 客户端 ----

type client struct {
	server string
	token  string
	http   *http.Client
}

func newClient(fs *flag.FlagSet) *client {
	c := &client{http: &http.Client{Timeout: 15 * time.Second}}
	c.server = envOr("MUSICGO_SERVER", "http://127.0.0.1:8870")
	c.token = os.Getenv("MUSICGO_TOKEN")
	if fs != nil {
		fs.Visit(func(f *flag.Flag) {
			switch f.Name {
			case "server":
				c.server = f.Value.String()
			case "token":
				c.token = f.Value.String()
			}
		})
	}
	return c
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// sourceURL：AGPL 13 要求的源码地址，支持 MUSICGO_SOURCE_URL 与 MUSICGO_URL 两个变量名。
func sourceURL() string {
	if v := os.Getenv("MUSICGO_SOURCE_URL"); v != "" {
		return v
	}
	return os.Getenv("MUSICGO_URL")
}

func idPrefix(id string) string {
	if len(id) > 4 {
		return id[:4] + "…"
	}
	return id
}

func envPort() int {
	if s := os.Getenv("MUSICGO_PORT"); s != "" {
		if n, err := strconv.Atoi(s); err == nil && n > 0 && n < 65536 {
			return n
		}
	}
	return defaultPort
}

func (c *client) do(method, path string, body any) (map[string]any, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = strings.NewReader(string(b))
	}
	req, err := http.NewRequest(method, c.server+"/v1"+path, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	var out map[string]any
	json.Unmarshal(data, &out)
	if resp.StatusCode >= 400 {
		if out != nil {
			if e, ok := out["error"].(map[string]any); ok {
				return nil, fmt.Errorf("[%v] %v", e["code"], e["message"])
			}
		}
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	return out, nil
}

func clientFlags() *flag.FlagSet {
	fs := flag.NewFlagSet("client", flag.ExitOnError)
	fs.String("server", "", "服务器地址")
	fs.String("token", "", "令牌")
	return fs
}

// flagValue 取 flag 的当前值（含默认值；未设置时为默认值字符串）。
func flagValue(fs *flag.FlagSet, name string) string {
	v := ""
	fs.VisitAll(func(f *flag.Flag) {
		if f.Name == name {
			v = f.Value.String()
		}
	})
	return v
}

func cmdClient(group string, args []string) error {
	// 子命令是无前缀的第一参；没有子命令的组（live/search/me）直接进入 flag 解析
	key := group
	rest := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		key = group + " " + args[0]
		rest = args[1:]
	}

	fs := clientFlags()
	switch key {
	case "me":
		_ = fs.Parse(rest)
		c := newClient(fs)
		out, err := c.do("GET", "/me", nil)
		if err != nil {
			return err
		}
		return printJSON(out)
	case "room create":
		name := fs.String("name", "", "房间名")
		_ = fs.Parse(rest)
		if *name == "" {
			return fmt.Errorf("缺少 --name")
		}
		c := newClient(fs)
		out, err := c.do("POST", "/rooms", map[string]any{"name": *name})
		if err != nil {
			return err
		}
		room, _ := out["room"].(map[string]any)
		fmt.Printf("房间已创建：%v\n", room["id"])
		fmt.Printf("邀请码：%v（owner/admin 可随时查看）\n", room["invite_code"])
		fmt.Printf("加入：musicgo room join --room %v --code %v\n", room["id"], room["invite_code"])
		return nil
	case "room join":
		room := fs.String("room", "", "房间 ID")
		code := fs.String("code", "", "邀请码")
		_ = fs.Parse(rest)
		if *room == "" || *code == "" {
			return fmt.Errorf("缺少 --room 或 --code")
		}
		c := newClient(fs)
		out, err := c.do("POST", "/rooms/"+*room+"/join", map[string]any{"invite_code": *code})
		if err != nil {
			return err
		}
		fmt.Printf("已加入房间 %v（already_member=%v）\n", *room, out["already_member"])
		return nil
	case "room bind-code":
		room := fs.String("room", "", "房间 ID")
		_ = fs.Parse(rest)
		if *room == "" {
			return fmt.Errorf("缺少 --room")
		}
		c := newClient(fs)
		out, err := c.do("POST", "/rooms/"+*room+"/lark-bind-code", nil)
		if err != nil {
			return err
		}
		fmt.Printf("飞书绑定码：%v\n有效期至 %v\n10 分钟内在飞书群里 @机器人 发送：绑定 %v\n", out["code"], out["expires_at"], out["code"])
		return nil
	case "room info":
		room := fs.String("room", "", "房间 ID")
		_ = fs.Parse(rest)
		c := newClient(fs)
		out, err := c.do("GET", "/rooms/"+*room, nil)
		if err != nil {
			return err
		}
		return printRoom(out["room"])
	case "queue add":
		room := fs.String("room", "", "房间 ID")
		url := fs.String("url", "", "音源链接")
		src := fs.String("source", "", "音源名")
		trackID := fs.String("track-id", "", "音源内曲目 ID")
		behalf := fs.String("on-behalf-of", "", "代替某人（仅展示）")
		idem := fs.String("idempotency-key", "", "幂等键")
		_ = fs.Parse(rest)
		if *room == "" {
			return fmt.Errorf("缺少 --room")
		}
		if *url == "" && (*src == "" || *trackID == "") {
			return fmt.Errorf("需要 --url 或 --source + --track-id")
		}
		c := newClient(fs)
		body := map[string]any{}
		if *url != "" {
			body["url"] = *url
		} else {
			body["source"] = *src
			body["track_id"] = *trackID
		}
		if *behalf != "" {
			body["on_behalf_of"] = *behalf
		}
		req, err := http.NewRequest("POST", c.server+"/v1/rooms/"+*room+"/queue", mustReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+c.token)
		req.Header.Set("Content-Type", "application/json")
		if *idem != "" {
			req.Header.Set("Idempotency-Key", *idem)
		}
		resp, err := c.http.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		data, _ := io.ReadAll(resp.Body)
		var out map[string]any
		json.Unmarshal(data, &out)
		if resp.StatusCode >= 400 {
			return errFromJSON(out, resp.StatusCode, data)
		}
		entry, _ := out["entry"].(map[string]any)
		track, _ := entry["track"].(map[string]any)
		fmt.Printf("已点歌：%v — %v（entry %v）\n", track["title"], track["artist"], entry["id"])
		return nil
	case "queue list":
		room := fs.String("room", "", "房间 ID")
		_ = fs.Parse(rest)
		c := newClient(fs)
		out, err := c.do("GET", "/rooms/"+*room+"/queue", nil)
		if err != nil {
			return err
		}
		entries, _ := out["entries"].([]any)
		if len(entries) == 0 {
			fmt.Println("（队列为空）")
			return nil
		}
		for i, e := range entries {
			m, _ := e.(map[string]any)
			t, _ := m["track"].(map[string]any)
			fmt.Printf("%2d. %v — %v（点歌人 %v）\n", i+1, t["title"], t["artist"], m["requested_by"])
		}
		return nil
	case "playback skip":
		room := fs.String("room", "", "房间 ID")
		entry := fs.String("entry", "", "当前条目 ID")
		_ = fs.Parse(rest)
		if *room == "" || *entry == "" {
			return fmt.Errorf("缺少 --room 或 --entry")
		}
		c := newClient(fs)
		_, err := c.do("POST", "/rooms/"+*room+"/playback/skip", map[string]any{"entry_id": *entry})
		if err != nil {
			return err
		}
		fmt.Println("已切歌。")
		return nil
	case "search":
		room := fs.String("source", "fake", "音源")
		q := fs.String("q", "", "关键词")
		_ = fs.Parse(rest)
		if *q == "" {
			return fmt.Errorf("缺少 --q")
		}
		c := newClient(fs)
		out, err := c.do("GET", "/tracks/search?source="+*room+"&q="+queryEscape(*q)+"&limit=10", nil)
		if err != nil {
			return err
		}
		tracks, _ := out["tracks"].([]any)
		for i, t := range tracks {
			m, _ := t.(map[string]any)
			fmt.Printf("%2d. %v — %v [%v:%v] %v\n", i+1, m["title"], m["artist"], m["source"], m["source_id"], m["url"])
		}
		return nil
	case "live":
		room := fs.String("room", "", "房间 ID")
		_ = fs.Parse(rest)
		if *room == "" {
			return fmt.Errorf("缺少 --room")
		}
		c := newClient(fs)
		return c.live(*room)
	default:
		return fmt.Errorf("未知命令 %q", key)
	}
}

func (c *client) live(roomID string) error {
	wsURL := strings.Replace(c.server, "http://", "ws://", 1) + "/v1/rooms/" + roomID + "/ws?token=" + queryEscape(c.token)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		return err
	}
	defer conn.CloseNow()
	fmt.Println("已连接，实时事件（Ctrl-C 退出）：")
	for {
		_, data, err := conn.Read(context.Background())
		if err != nil {
			return err
		}
		var m map[string]any
		if err := json.Unmarshal(data, &m); err != nil {
			continue
		}
		switch m["type"] {
		case "hello":
			continue
		case "snapshot":
			state, _ := m["state"].(map[string]any)
			_ = printRoom(state)
		default:
			fmt.Println(string(data))
		}
	}
}

// ---- 输出辅助 ----

var roomTmpl = template.Must(template.New("room").Parse(`房间 {{.id}}（{{.name}}） revision={{.revision}}
在线：{{.online}}
播放：{{.playback.status}} entry={{.playback.entry_id}} 进度={{.playback.position_sec}}s
队列（{{len .queue}} 首）：
{{range .queue}}  - {{.track.title}} — {{.track.artist}}（{{.requested_by}}）
{{end}}`))

func printRoom(v any) error {
	m, ok := v.(map[string]any)
	if !ok {
		return printJSON(v)
	}
	return roomTmpl.Execute(os.Stdout, m)
}

func printJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

func mustReader(v any) io.Reader {
	b, _ := json.Marshal(v)
	return strings.NewReader(string(b))
}

func errFromJSON(out map[string]any, status int, data []byte) error {
	if out != nil {
		if e, ok := out["error"].(map[string]any); ok {
			return fmt.Errorf("[%v] %v", e["code"], e["message"])
		}
	}
	return fmt.Errorf("HTTP %d: %s", status, strings.TrimSpace(string(data)))
}

func queryEscape(s string) string {
	return strings.ReplaceAll(s, " ", "%20")
}

var _ = sort.Strings
