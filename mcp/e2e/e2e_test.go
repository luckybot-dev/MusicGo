package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type safeBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *safeBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *safeBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type user struct {
	ID    string
	Token string
	Kind  string
	Name  string
}

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Dir(filepath.Dir(file))
}

// serverSource 返回要编译的服务端源码目录：默认是仓库里的 server/，
// 也可以用 MUSICGO_SERVER_DIR 指定。
func serverSource(t *testing.T) string {
	t.Helper()
	dir := os.Getenv("MUSICGO_SERVER_DIR")
	if dir == "" {
		dir = filepath.Join(repoRoot(t), "..", "server")
	}
	if _, err := os.Stat(filepath.Join(dir, "go.mod")); err != nil {
		t.Fatalf("没有找到服务端源码 %s：%v", dir, err)
	}
	return dir
}

func build(t *testing.T, dir, pkg, out string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "build", "-trimpath", "-o", out, pkg)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOFLAGS=-mod=readonly")
	if raw, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("构建 %s（%s）失败：%v\n%s", pkg, dir, err, raw)
	}
}

func createUser(t *testing.T, serverBin, db, kind, name string) user {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, serverBin, "admin", "create-user", "--kind", kind, "--name", name, "--db", db)
	raw, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("创建用户 %s 失败：%v\n%s", name, err, raw)
	}
	userRE := regexp.MustCompile(`user_id:\s*(u_[0-9a-zA-Z]+)`)
	tokenRE := regexp.MustCompile(`mgt_[0-9a-zA-Z]+`)
	uid := userRE.FindStringSubmatch(string(raw))
	tok := tokenRE.FindString(string(raw))
	if len(uid) < 2 || tok == "" {
		t.Fatalf("无法从 create-user 输出解析用户/令牌：\n%s", raw)
	}
	return user{ID: uid[1], Token: tok, Kind: kind, Name: name}
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("寻找空闲端口：%v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

type serverProc struct {
	cmd     *exec.Cmd
	done    chan struct{}
	exitErr error
	stdout  *safeBuffer
	stderr  *safeBuffer
	url     string
}

func startServer(t *testing.T, serverBin, db string, port int) *serverProc {
	t.Helper()
	cmd := exec.Command(serverBin, "serve", "--addr", "127.0.0.1", "--port", strconv.Itoa(port), "--db", db)
	cmd.Env = os.Environ()
	stdout, stderr := &safeBuffer{}, &safeBuffer{}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("启动服务端：%v", err)
	}
	sp := &serverProc{
		cmd: cmd, done: make(chan struct{}), stdout: stdout, stderr: stderr,
		url: fmt.Sprintf("http://127.0.0.1:%d", port),
	}
	go func() {
		sp.exitErr = cmd.Wait()
		close(sp.done)
	}()
	t.Cleanup(func() {
		select {
		case <-sp.done:
			return
		default:
		}
		_ = cmd.Process.Signal(os.Interrupt)
		select {
		case <-sp.done:
		case <-time.After(5 * time.Second):
			_ = cmd.Process.Kill()
			<-sp.done
		}
	})

	deadline := time.Now().Add(15 * time.Second)
	client := &http.Client{Timeout: time.Second}
	for time.Now().Before(deadline) {
		select {
		case <-sp.done:
			t.Fatalf("服务端提前退出：%v\nstdout:\n%s\nstderr:\n%s", sp.exitErr, stdout.String(), stderr.String())
		default:
		}
		resp, err := client.Get(sp.url + "/v1/time")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return sp
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("服务端在 15 秒内未就绪\nstdout:\n%s\nstderr:\n%s", stdout.String(), stderr.String())
	return nil
}

func apiClient() *http.Client { return &http.Client{Timeout: 10 * time.Second} }

func apiRequest(t *testing.T, method, url, token string, body any) (int, map[string]any) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		rdr = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, url, rdr)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := apiClient().Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	var out map[string]any
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("decode response %s %s: %v\n%s", method, url, err, raw)
		}
	}
	return resp.StatusCode, out
}

func envWith(overrides map[string]string, unset ...string) []string {
	drop := map[string]bool{}
	for k := range overrides {
		drop[k] = true
	}
	for _, k := range unset {
		drop[k] = true
	}
	env := make([]string, 0, len(os.Environ())+len(overrides))
	for _, kv := range os.Environ() {
		key := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			key = kv[:i]
		}
		if drop[key] {
			continue
		}
		env = append(env, kv)
	}
	for k, v := range overrides {
		env = append(env, k+"="+v)
	}
	return env
}

type mcpSession struct {
	cs     *mcp.ClientSession
	stderr *safeBuffer
}

func connectMCP(t *testing.T, bin string, env []string) *mcpSession {
	t.Helper()
	stderr := &safeBuffer{}
	cmd := exec.Command(bin)
	cmd.Env = env
	cmd.Stderr = stderr
	transport := &mcp.CommandTransport{Command: cmd}
	client := mcp.NewClient(&mcp.Implementation{Name: "musicgo-e2e-client", Version: "0"}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cs, err := client.Connect(ctx, transport, nil)
	if err != nil {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		}
		t.Fatalf("连接 musicgo-mcp（stdio）失败：%v\nstderr:\n%s", err, stderr.String())
	}
	t.Cleanup(func() { _ = cs.Close() })
	return &mcpSession{cs: cs, stderr: stderr}
}

type bearerTransport string

func (token bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(token))
	return http.DefaultTransport.RoundTrip(r)
}

// connectRemote 连接服务端自带的 MCP 入口。
func connectRemote(t *testing.T, endpoint, token string) *mcpSession {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "musicgo-e2e-client", Version: "0"}, nil)
	cs, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint: endpoint, HTTPClient: &http.Client{Transport: bearerTransport(token)},
	}, nil)
	if err != nil {
		t.Fatalf("连接 %s 失败：%v", endpoint, err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return &mcpSession{cs: cs, stderr: &safeBuffer{}}
}

func callMCP(t *testing.T, s *mcpSession, name string, args map[string]any) (map[string]any, bool, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	res, err := s.cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("CallTool(%s) 协议错误：%v", name, err)
	}
	var text strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			text.WriteString(tc.Text)
		}
	}
	out := text.String()
	if res.IsError {
		return nil, true, out
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(out), &m); err != nil {
		t.Fatalf("CallTool(%s) 返回内容不是 JSON：%v\n%s", name, err, out)
	}
	return m, false, out
}

func mustCall(t *testing.T, s *mcpSession, name string, args map[string]any) map[string]any {
	t.Helper()
	out, isErr, text := callMCP(t, s, name, args)
	if isErr {
		t.Fatalf("%s 返回 IsError=true：%s", name, text)
	}
	return out
}

func mustError(t *testing.T, s *mcpSession, name string, args map[string]any) string {
	t.Helper()
	_, isErr, text := callMCP(t, s, name, args)
	if !isErr {
		t.Fatalf("%s 应当返回 IsError=true，实际成功：%s", name, text)
	}
	return text
}

func str(m map[string]any, keys ...string) string {
	var cur any = m
	for _, k := range keys {
		obj, ok := cur.(map[string]any)
		if !ok {
			return ""
		}
		cur = obj[k]
	}
	s, _ := cur.(string)
	return s
}

func num(m map[string]any, keys ...string) float64 {
	var cur any = m
	for _, k := range keys {
		obj, ok := cur.(map[string]any)
		if !ok {
			return 0
		}
		cur = obj[k]
	}
	f, _ := cur.(float64)
	return f
}

func boolean(m map[string]any, keys ...string) bool {
	var cur any = m
	for _, k := range keys {
		obj, ok := cur.(map[string]any)
		if !ok {
			return false
		}
		cur = obj[k]
	}
	b, _ := cur.(bool)
	return b
}

func arr(m map[string]any, key string) []any {
	a, _ := m[key].([]any)
	return a
}

func wantString(t *testing.T, got, want, label string) {
	t.Helper()
	if got != want {
		t.Fatalf("%s = %q, want %q", label, got, want)
	}
}

func wantContain(t *testing.T, got string, fragments ...string) {
	t.Helper()
	for _, f := range fragments {
		if !strings.Contains(got, f) {
			t.Fatalf("want %q to contain %q", got, f)
		}
	}
}

// TestMCPEndToEnd 启动真实服务端（临时 SQLite、fake 音源、127.0.0.1 空闲端口），
// 通过官方 mcp.Client + CommandTransport 以真实 stdio 驱动 musicgo-mcp 子进程。
func TestMCPEndToEnd(t *testing.T) {
	root := repoRoot(t)
	serverDir := serverSource(t)

	tmp := t.TempDir()
	mcpBin := filepath.Join(tmp, "musicgo-mcp")
	serverBin := filepath.Join(tmp, "musicgo")
	build(t, root, "./cmd/musicgo-mcp", mcpBin)
	build(t, serverDir, "./cmd/musicgo", serverBin)

	db := filepath.Join(tmp, "musicgo-e2e.db")
	owner := createUser(t, serverBin, db, "human", "房主")
	agent := createUser(t, serverBin, db, "agent", "点歌机器人")
	if owner.Token == agent.Token {
		t.Fatal("两个用户的令牌相同")
	}

	port := freePort(t)
	srv := startServer(t, serverBin, db, port)

	status, created := apiRequest(t, http.MethodPost, srv.url+"/v1/rooms", owner.Token, map[string]any{"name": "MCP 端到端房间"})
	if status != http.StatusCreated {
		t.Fatalf("创建房间 HTTP %d: %v", status, created)
	}
	roomID := str(created, "room", "id")
	invite := str(created, "room", "invite_code")
	if roomID == "" || invite == "" {
		t.Fatalf("创建房间响应缺少 id/invite_code：%v", created)
	}
	status, joined := apiRequest(t, http.MethodPost, srv.url+"/v1/rooms/"+roomID+"/join", agent.Token, map[string]any{"invite_code": invite})
	if status != http.StatusOK {
		t.Fatalf("agent 加入房间 HTTP %d: %v", status, joined)
	}

	agentSession := connectMCP(t, mcpBin, envWith(map[string]string{
		"MUSICGO_SERVER": srv.url,
		"MUSICGO_TOKEN":  agent.Token,
	}, "MUSICGO_ROOM_ID"))
	ownerSession := connectMCP(t, mcpBin, envWith(map[string]string{
		"MUSICGO_SERVER":  srv.url,
		"MUSICGO_TOKEN":   owner.Token,
		"MUSICGO_ROOM_ID": roomID,
	}))

	// ---- list_rooms ----
	rooms := mustCall(t, agentSession, "list_rooms", nil)
	if got := len(arr(rooms, "rooms")); got != 1 {
		t.Fatalf("list_rooms 返回 %d 个房间，want 1：%v", got, rooms)
	}
	r0 := arr(rooms, "rooms")[0].(map[string]any)
	wantString(t, str(r0, "id"), roomID, "list_rooms.id")
	wantString(t, str(r0, "room_id"), roomID, "list_rooms.room_id")
	wantString(t, str(r0, "role"), "member", "list_rooms.role")

	// ---- 缺少 room_id 且没有默认房间：用唯一所在的房间 ----
	only := mustCall(t, agentSession, "get_now_playing", map[string]any{})
	wantString(t, str(only, "room", "room_id"), roomID, "唯一房间")

	// ---- 远程入口 /mcp：同一个令牌、同样的身份和权限，不需要本地程序 ----
	remote := connectRemote(t, srv.url+"/mcp", agent.Token)
	viaHTTP := mustCall(t, remote, "get_now_playing", map[string]any{})
	wantString(t, str(viaHTTP, "room", "room_id"), roomID, "/mcp 房间")
	wantString(t, str(viaHTTP, "me", "kind"), "agent", "/mcp 身份")
	added := mustCall(t, remote, "enqueue_track", map[string]any{"url": "fake://track/remote?duration=600"})
	if len(added) == 0 {
		t.Fatal("/mcp 点歌没有返回内容")
	}
	playing := mustCall(t, remote, "get_now_playing", map[string]any{})
	wantContain(t, mustError(t, remote, "pause_playback", map[string]any{}), "[forbidden]")
	mustCall(t, remote, "skip_track", map[string]any{"entry_id": str(playing, "playback", "entry_id")})
	if resp, err := apiClient().Post(srv.url+"/mcp", "application/json", strings.NewReader("{}")); err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("/mcp 没有令牌应当 401：%v %v", resp, err)
	}

	// ---- 空闲房间 ----
	now := mustCall(t, agentSession, "get_now_playing", map[string]any{"room_id": roomID})
	wantString(t, str(now, "room", "room_id"), roomID, "get_now_playing.room.room_id")
	wantString(t, str(now, "playback", "status"), "idle", "get_now_playing.playback.status")
	wantString(t, str(now, "me", "kind"), "agent", "get_now_playing.me.kind")
	wantString(t, str(now, "me", "role"), "member", "get_now_playing.me.role")
	if num(now, "me", "pending_limit") != 2 {
		t.Fatalf("agent pending_limit = %v, want 2", now["me"])
	}
	if boolean(now, "me", "unlimited") {
		t.Fatalf("agent 不应 unlimited=true：%v", now["me"])
	}
	emptyQueue := mustCall(t, agentSession, "get_queue", map[string]any{"room_id": roomID})
	if got := len(arr(emptyQueue, "entries")); got != 0 {
		t.Fatalf("空闲时 get_queue entries = %d, want 0", got)
	}

	// ---- search_tracks ----
	search := mustCall(t, agentSession, "search_tracks", map[string]any{
		"query": "alpha", "source": "fake", "limit": 3,
	})
	if num(search, "count") != 3 || len(arr(search, "tracks")) != 3 {
		t.Fatalf("search_tracks = %v", search)
	}
	firstTrack := arr(search, "tracks")[0].(map[string]any)
	if !boolean(firstTrack, "capabilities", "background_playback") {
		t.Fatalf("fake 音源应声明 background_playback=true：%v", firstTrack)
	}
	searchSourceID := str(firstTrack, "source_id")
	if searchSourceID == "" {
		t.Fatalf("search result missing source_id: %v", firstTrack)
	}

	// ---- 点歌（空闲房间立即开播） ----
	enqA := mustCall(t, agentSession, "enqueue_track", map[string]any{
		"room_id": roomID,
		"url":     "fake://track/agent-a?duration=600&title=Agent+A",
	})
	entryA := str(enqA, "entry_id")
	if entryA == "" || !boolean(enqA, "playing_now") || str(enqA, "playback_status") != "playing" {
		t.Fatalf("enqueue A = %v", enqA)
	}
	wantContain(t, str(enqA, "notice"), "已开始播放")

	now = mustCall(t, agentSession, "get_now_playing", map[string]any{"room_id": roomID})
	wantString(t, str(now, "playback", "entry_id"), entryA, "now playing entry_id")
	wantString(t, str(now, "playback", "track", "title"), "Agent A", "now playing title")
	if !boolean(now, "playback", "is_mine") {
		t.Fatalf("刚点的歌应 is_mine=true：%v", now["playback"])
	}
	if num(now, "votes", "threshold") != 1 {
		t.Fatalf("votes.threshold = %v, want 1", now["votes"])
	}
	if got := len(arr(mustCall(t, agentSession, "get_queue", map[string]any{"room_id": roomID}), "entries")); got != 0 {
		t.Fatalf("正在播放的条目不应出现在 get_queue，got %d", got)
	}
	// 撤回正在播放的条目：服务端返回 stale_entry，文案应引导改用切歌/投票，而不是空找新 entry_id。
	retractPlaying := mustError(t, agentSession, "retract_track", map[string]any{"room_id": roomID, "entry_id": entryA})
	wantContain(t, retractPlaying, "[stale_entry]", entryA, "skip_track", "vote_skip", "正在播放")

	// ---- 代点 + duplicate_track ----
	enqB := mustCall(t, agentSession, "enqueue_track", map[string]any{
		"room_id":      roomID,
		"url":          "fake://track/agent-b?duration=600&title=Agent+B",
		"on_behalf_of": owner.ID,
	})
	entryB := str(enqB, "entry_id")
	if entryB == "" || boolean(enqB, "playing_now") || num(enqB, "queue_position") != 1 {
		t.Fatalf("enqueue B = %v", enqB)
	}
	wantString(t, str(enqB, "on_behalf_of"), owner.ID, "enqueue B on_behalf_of")

	dupText := mustError(t, agentSession, "enqueue_track", map[string]any{
		"room_id": roomID,
		"url":     "fake://track/agent-b?duration=600&title=Agent+B",
	})
	wantContain(t, dupText, "[duplicate_track]", entryB, "get_queue")

	// ---- 上限：agent 默认最多 2 首待播 ----
	enqC := mustCall(t, agentSession, "enqueue_track", map[string]any{
		"room_id": roomID,
		"url":     "fake://track/agent-c?duration=600&title=Agent+C",
	})
	entryC := str(enqC, "entry_id")
	if num(enqC, "queue_position") != 2 {
		t.Fatalf("enqueue C queue_position = %v, want 2", enqC["queue_position"])
	}
	limitText := mustError(t, agentSession, "enqueue_track", map[string]any{
		"room_id": roomID,
		"url":     "fake://track/agent-d?duration=600&title=Agent+D",
	})
	wantContain(t, limitText, "[queue_limit_exceeded]", "最多 2 首", "retract_track", "get_queue")

	// ---- 撤回自己的 vs 他人的 ----
	mustCall(t, agentSession, "retract_track", map[string]any{"room_id": roomID, "entry_id": entryC})
	// 重复撤回同一 entry_id，服务端返回 not_found，文案应先说明可能已撤回/已播完。
	retractAgain := mustError(t, agentSession, "retract_track", map[string]any{"room_id": roomID, "entry_id": entryC})
	wantContain(t, retractAgain, "[not_found]", entryC, "撤回过", "播完", "get_queue")
	q := mustCall(t, agentSession, "get_queue", map[string]any{"room_id": roomID})
	if got := len(arr(q, "entries")); got != 1 {
		t.Fatalf("撤回后 queue entries = %d, want 1", got)
	}
	q0 := arr(q, "entries")[0].(map[string]any)
	if got := str(q0, "entry_id"); got != entryB {
		t.Fatalf("撤回后剩下 %q, want B %q", got, entryB)
	}
	if !boolean(q0, "is_mine") || str(q0, "on_behalf_of") != owner.ID {
		t.Fatalf("get_queue 应标注 B 为本人代点：%v", q0)
	}

	status, ownerEnq := apiRequest(t, http.MethodPost, srv.url+"/v1/rooms/"+roomID+"/queue", owner.Token, map[string]any{
		"url": "fake://track/owner-h?duration=600&title=Owner+H",
	})
	if status != http.StatusOK {
		t.Fatalf("房主点歌 HTTP %d: %v", status, ownerEnq)
	}
	entryH := str(ownerEnq, "entry", "id")
	if entryH == "" {
		t.Fatalf("房主点歌响应缺少 entry.id: %v", ownerEnq)
	}
	retractOther := mustError(t, agentSession, "retract_track", map[string]any{"room_id": roomID, "entry_id": entryH})
	wantContain(t, retractOther, "[forbidden]", "is_mine=true", "get_queue")

	// ---- vote_skip：agent 票不计入 ----
	vote := mustCall(t, agentSession, "vote_skip", map[string]any{"room_id": roomID, "entry_id": entryA})
	if boolean(vote, "counted") || boolean(vote, "skipped") {
		t.Fatalf("agent 投票 counted/skipped = %v/%v, want false/false", vote["counted"], vote["skipped"])
	}
	if num(vote, "threshold") != 1 || num(vote, "count") != 0 {
		t.Fatalf("vote count/threshold = %v/%v, want 0/1", vote["count"], vote["threshold"])
	}
	wantContain(t, str(vote, "notice"), "agent", "不计入", "threshold=1")
	afterVote := mustCall(t, agentSession, "get_now_playing", map[string]any{"room_id": roomID})
	if num(afterVote, "votes", "count") != 0 {
		t.Fatalf("agent 投票不应计入 votes.count：%v", afterVote["votes"])
	}

	// 对还在待播队列里的 entry_id 投票，服务端也返回 stale_entry；
	// 文案须承认条目可能仍在队列，并引导先调 get_now_playing。
	staleText := mustError(t, agentSession, "vote_skip", map[string]any{"room_id": roomID, "entry_id": entryB})
	wantContain(t, staleText, "[stale_entry]", entryB, "不是当前正在播放", "get_now_playing", "get_queue")

	// ---- owner 直接切歌，B（代点）开始播放 ----
	ownerSkipA := mustCall(t, ownerSession, "skip_track", map[string]any{"entry_id": entryA})
	wantString(t, str(ownerSkipA, "playback", "entry_id"), entryB, "owner skip A -> next")

	now = mustCall(t, agentSession, "get_now_playing", map[string]any{"room_id": roomID})
	wantString(t, str(now, "playback", "entry_id"), entryB, "B 播放中")
	if !boolean(now, "playback", "is_mine") {
		t.Fatalf("B 应 is_mine=true：%v", now["playback"])
	}
	wantString(t, str(now, "playback", "on_behalf_of"), owner.ID, "B on_behalf_of in playback")

	q = mustCall(t, agentSession, "get_queue", map[string]any{"room_id": roomID})
	if len(arr(q, "entries")) != 1 || str(arr(q, "entries")[0].(map[string]any), "entry_id") != entryH {
		t.Fatalf("B 播放时 queue = %v, want [H]", q)
	}

	// ---- 切到房主的 H，agent 尝试直接切歌应被拒并指向 vote_skip ----
	mustCall(t, ownerSession, "skip_track", map[string]any{"entry_id": entryB})
	status, history := apiRequest(t, http.MethodGet, srv.url+"/v1/rooms/"+roomID+"/history", owner.Token, nil)
	if status != http.StatusOK {
		t.Fatalf("history HTTP %d: %v", status, history)
	}
	foundHistory := false
	for _, item := range arr(history, "items") {
		obj, _ := item.(map[string]any)
		if str(obj, "entry_id") == entryB {
			foundHistory = true
			wantString(t, str(obj, "on_behalf_of"), owner.ID, "history on_behalf_of")
		}
	}
	if !foundHistory {
		t.Fatalf("history 中找不到 B %s：%v", entryB, history)
	}

	now = mustCall(t, agentSession, "get_now_playing", map[string]any{"room_id": roomID})
	wantString(t, str(now, "playback", "entry_id"), entryH, "now playing H")
	skipOther := mustError(t, agentSession, "skip_track", map[string]any{"room_id": roomID, "entry_id": entryH})
	wantContain(t, skipOther, "[forbidden]", "vote_skip", "owner/admin")

	// ---- 暂停 / 继续：owner 成功，agent 被拒 ----
	paused := mustCall(t, ownerSession, "pause_playback", map[string]any{})
	wantString(t, str(paused, "status"), "paused", "owner pause status")
	agentResume := mustError(t, agentSession, "resume_playback", map[string]any{"room_id": roomID})
	wantContain(t, agentResume, "[forbidden]", "owner", "admin")
	resumed := mustCall(t, ownerSession, "resume_playback", map[string]any{})
	wantString(t, str(resumed, "status"), "playing", "owner resume status")

	mustCall(t, ownerSession, "skip_track", map[string]any{"entry_id": entryH})

	// ---- agent 点自己的歌并通过 search 结果（source+track_id）点歌 ----
	enqF := mustCall(t, agentSession, "enqueue_track", map[string]any{
		"room_id":  roomID,
		"source":   "fake",
		"track_id": searchSourceID,
	})
	entryF := str(enqF, "entry_id")
	if entryF == "" || !boolean(enqF, "playing_now") {
		t.Fatalf("enqueue F = %v", enqF)
	}
	mustCall(t, agentSession, "skip_track", map[string]any{"room_id": roomID, "entry_id": entryF})
	idle := mustCall(t, agentSession, "get_now_playing", map[string]any{"room_id": roomID})
	wantString(t, str(idle, "playback", "status"), "idle", "切完最后一首后状态")

	// ---- agent 无暂停/继续权限（idle 时权限校验仍先返回 forbidden） ----
	agentPause := mustError(t, agentSession, "pause_playback", map[string]any{"room_id": roomID})
	wantContain(t, agentPause, "[forbidden]", "owner", "admin")
	agentResume2 := mustError(t, agentSession, "resume_playback", map[string]any{"room_id": roomID})
	wantContain(t, agentResume2, "[forbidden]", "owner", "admin")

	// ---- owner 用默认房间（MUSICGO_ROOM_ID）调用 ----
	ownerNow := mustCall(t, ownerSession, "get_now_playing", map[string]any{})
	wantString(t, str(ownerNow, "room", "room_id"), roomID, "owner default room")
	wantString(t, str(ownerNow, "me", "role"), "owner", "owner role")
	if !boolean(ownerNow, "me", "unlimited") {
		t.Fatalf("human owner 应 unlimited=true：%v", ownerNow["me"])
	}

	// ---- 收尾：关闭 MCP 子进程并检查 stderr 不含令牌 ----
	_ = agentSession.cs.Close()
	_ = ownerSession.cs.Close()
	for name, session := range map[string]*mcpSession{"agent": agentSession, "owner": ownerSession} {
		logs := session.stderr.String()
		if strings.Contains(logs, agent.Token) || strings.Contains(logs, owner.Token) {
			safe := strings.ReplaceAll(logs, agent.Token, "mgt_[REDACTED]")
			safe = strings.ReplaceAll(safe, owner.Token, "mgt_[REDACTED]")
			t.Fatalf("%s 的 musicgo-mcp stderr 泄漏令牌：\n%s", name, safe)
		}
	}

	// ---- 缺失 MUSICGO_TOKEN 时进程必须报错到 stderr、以非零码退出、stdout 为空 ----
	missingCmd := exec.Command(mcpBin)
	missingCmd.Env = envWith(map[string]string{"MUSICGO_SERVER": srv.url}, "MUSICGO_TOKEN", "MUSICGO_ROOM_ID")
	var missingOut, missingErr bytes.Buffer
	missingCmd.Stdout = &missingOut
	missingCmd.Stderr = &missingErr
	err := missingCmd.Run()
	if err == nil {
		t.Fatal("缺少 MUSICGO_TOKEN 时进程退出码为 0")
	}
	if missingOut.Len() != 0 {
		t.Fatalf("缺少令牌时 stdout 非空（会污染 JSON-RPC）：%q", missingOut.String())
	}
	if !strings.Contains(missingErr.String(), "MUSICGO_TOKEN") {
		t.Fatalf("缺少令牌时 stderr 未说明 MUSICGO_TOKEN：%q", missingErr.String())
	}
}

// TestMCPEditQueueDJ 覆盖批量编辑：整批原子、dry_run、DJ 段落不被插队、stale_queue。
func TestMCPEditQueueDJ(t *testing.T) {
	root := repoRoot(t)
	serverDir := serverSource(t)
	tmp := t.TempDir()
	mcpBin := filepath.Join(tmp, "musicgo-mcp")
	serverBin := filepath.Join(tmp, "musicgo")
	build(t, root, "./cmd/musicgo-mcp", mcpBin)
	build(t, serverDir, "./cmd/musicgo", serverBin)

	db := filepath.Join(tmp, "musicgo-dj.db")
	owner := createUser(t, serverBin, db, "human", "房主")
	agent := createUser(t, serverBin, db, "agent", "DJ机器人")
	srv := startServer(t, serverBin, db, freePort(t))

	_, created := apiRequest(t, http.MethodPost, srv.url+"/v1/rooms", owner.Token, map[string]any{"name": "DJ 房间"})
	roomID, invite := str(created, "room", "id"), str(created, "room", "invite_code")
	apiRequest(t, http.MethodPost, srv.url+"/v1/rooms/"+roomID+"/join", agent.Token, map[string]any{"invite_code": invite})
	apiRequest(t, http.MethodPost, srv.url+"/v1/rooms/"+roomID+"/queue", owner.Token, map[string]any{"url": "fake://track/now?duration=600"})

	dj := connectRemote(t, srv.url+"/mcp", agent.Token)
	add := func(id, set string) map[string]any {
		op := map[string]any{"op": "add", "url": "fake://track/" + id + "?duration=200"}
		if set != "" {
			op["set"] = set
		}
		return op
	}

	// 不是 DJ：上限 2，三首整批被拒，且不能用 set
	msg := mustError(t, dj, "edit_queue", map[string]any{"ops": []any{add("a", ""), add("b", ""), add("c", "")}})
	wantContain(t, msg, "[batch_rejected]", "queue_limit_exceeded")
	msg = mustError(t, dj, "edit_queue", map[string]any{"ops": []any{add("a", "x")}})
	wantContain(t, msg, "[batch_rejected]", "forbidden")

	// 房主指定 DJ
	status, _ := apiRequest(t, http.MethodPost, srv.url+"/v1/rooms/"+roomID+"/djs", owner.Token, map[string]any{"user_id": agent.ID, "duration_minutes": 60})
	if status != http.StatusOK {
		t.Fatalf("grant DJ HTTP %d", status)
	}
	np := mustCall(t, dj, "get_now_playing", map[string]any{})
	if str(np, "me", "dj", "user_id") != agent.ID || num(np, "me", "pending_limit") != 30 {
		t.Fatalf("应显示 DJ 身份和上限 30: %v", np["me"])
	}
	q := mustCall(t, dj, "get_queue", map[string]any{})
	version := str(q, "queue_version")
	if version == "" {
		t.Fatal("get_queue 应返回 queue_version")
	}

	ops := []any{add("a", "open"), add("b", "open"), add("c", "open")}
	preview := mustCall(t, dj, "edit_queue", map[string]any{"ops": ops, "dry_run": true, "if_queue_version": version})
	if boolean(preview, "applied") || len(arr(preview, "queue")) != 3 {
		t.Fatalf("dry_run 预览不对: %v", preview)
	}
	done := mustCall(t, dj, "edit_queue", map[string]any{"ops": ops, "if_queue_version": version})
	if !boolean(done, "applied") {
		t.Fatalf("应生效: %v", done)
	}
	// 房主再点一首，不会插进段落
	apiRequest(t, http.MethodPost, srv.url+"/v1/rooms/"+roomID+"/queue", owner.Token, map[string]any{"url": "fake://track/x?duration=200"})
	q = mustCall(t, dj, "get_queue", map[string]any{})
	var order []string
	for _, e := range arr(q, "entries") {
		order = append(order, str(e.(map[string]any), "source_id"))
	}
	if strings.Join(order, ",") != "a,b,c,x" {
		t.Fatalf("段落被插队: %v", order)
	}
	// 旧版本号
	wantContain(t, mustError(t, dj, "edit_queue", map[string]any{"ops": []any{add("d", "")}, "if_queue_version": version}), "[stale_queue]")

	// 批量搜索
	res := mustCall(t, dj, "search_tracks", map[string]any{"queries": []string{"one", "two"}, "source": "fake", "limit": 2})
	if len(arr(res, "results")) != 2 {
		t.Fatalf("批量搜索应按关键词分组: %v", res)
	}
}
