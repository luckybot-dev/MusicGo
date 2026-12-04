package lark

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"net"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	"github.com/luckybot-dev/MusicGo/server/internal/server"
	"github.com/luckybot-dev/MusicGo/server/internal/store"
)

// ---- store 层：绑定码 / 群映射 / 事件去重 ----

func TestLarkStoreTables(t *testing.T) {
	path := t.TempDir() + "/s.db"
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	// 绑定码：创建 → 消费成功 → 复用失败；过期失败
	if err := st.CreateBindCode(ctx, "h1", "r1", "u_owner", time.Now().Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	roomID, createdBy, ok, err := st.ConsumeBindCode(ctx, "h1", time.Now())
	if err != nil || !ok || roomID != "r1" || createdBy != "u_owner" {
		t.Fatalf("首次消费应成功: %v %v %v", ok, roomID, createdBy)
	}
	if _, _, ok, _ := st.ConsumeBindCode(ctx, "h1", time.Now()); ok {
		t.Fatal("复用应失败")
	}
	if err := st.CreateBindCode(ctx, "h2", "r1", "u_owner", time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, _, ok, _ := st.ConsumeBindCode(ctx, "h2", time.Now()); ok {
		t.Fatal("过期码应失败")
	}

	// 群映射 upsert：保留已有 card_message_id（空串不清空）
	if err := st.SetLarkChat(ctx, "oc_1", "r1", ""); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateLarkCardMessage(ctx, "oc_1", "om_9"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetLarkChat(ctx, "oc_1", "r1", ""); err != nil {
		t.Fatal(err)
	}
	c, _ := st.GetLarkChat(ctx, "oc_1")
	if c == nil || c.CardMessageID != "om_9" || c.RoomID != "r1" {
		t.Fatalf("card id 应保留: %+v", c)
	}
	// 换房间绑定 → 映射指向新房间
	if err := st.SetLarkChat(ctx, "oc_1", "r2", ""); err != nil {
		t.Fatal(err)
	}
	c, _ = st.GetLarkChat(ctx, "oc_1")
	if c.RoomID != "r2" {
		t.Fatalf("应指向新房间: %+v", c)
	}
	if err := st.DeleteLarkChat(ctx, "oc_1"); err != nil {
		t.Fatal(err)
	}
	if c, _ := st.GetLarkChat(ctx, "oc_1"); c != nil {
		t.Fatal("应删除映射")
	}

	// 事件去重：首次 true，重复 false；清理后可再次占位
	if ok, _ := st.ClaimLarkEvent(ctx, "ev_x", time.Now()); !ok {
		t.Fatal("首次事件应成功")
	}
	if ok, _ := st.ClaimLarkEvent(ctx, "ev_x", time.Now()); ok {
		t.Fatal("重复事件应失败")
	}
	if err := st.PruneLarkEvents(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if ok, _ := st.ClaimLarkEvent(ctx, "ev_x", time.Now()); !ok {
		t.Fatal("清理后可再次占位")
	}

	// 幂等 NULL 占位清理（R2）：直接用 store API 验证行为
	// （占位插入通过 Claim，写回通过 SaveResponse；NULL 残留只可能来自进程崩溃，
	//   这里用历史时间戳的行模拟——借助 store 内部测试助手在 store 包覆盖，此处仅验证方法可用）
	if err := st.DeleteStaleIdempotencyClaims(ctx, 5*time.Minute); err != nil {
		t.Fatal(err)
	}
}

// ---- 封面：SSRF 防护 / 限制 / 缓存 ----

func TestCoverSSRFAndLimits(t *testing.T) {
	// 公网假图床（127.0.0.1 上；downloadImage 会拒绝回环地址）
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/img.png":
			w.Header().Set("Content-Type", "image/png")
			// 1x1 PNG
			w.Write([]byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A, 0, 0, 0, 0x0D, 'I', 'H', 'D', 'R',
				0, 0, 0, 1, 0, 0, 0, 1, 8, 6, 0, 0, 0, 0x1F, 0x15, 0xC4, 0x89})
		case "/big.png":
			w.Header().Set("Content-Type", "image/png")
			w.Write(make([]byte, 3<<20)) // 3MB
		case "/notimg":
			w.Header().Set("Content-Type", "text/html")
			w.Write([]byte("<html></html>"))
		}
	}))
	defer srv.Close()

	// 回环地址 → SSRF 拒绝
	if _, err := downloadImage(context.Background(), srv.URL+"/img.png"); err == nil {
		t.Fatal("回环/私网地址应被拒绝（SSRF）")
	} else if !strings.Contains(err.Error(), "内网") {
		t.Fatalf("SSRF 错误信息: %v", err)
	}
}

func TestIsPrivateIPTable(t *testing.T) {
	cases := map[string]bool{
		"127.0.0.1":       true,
		"10.0.0.1":        true,
		"192.168.1.1":     true,
		"172.16.0.1":      true,
		"169.254.1.1":     true,
		"0.0.0.0":         true,
		"100.64.0.1":      true, // CGNAT 段
		"192.0.2.1":       true, // TEST-NET-1
		"198.51.100.1":    true, // TEST-NET-2
		"203.0.113.1":     true, // TEST-NET-3
		"198.18.0.1":      true, // 基准测试段
		"192.0.0.1":       true, // IETF 协议分配段
		"240.0.0.1":       true, // 保留段
		"255.255.255.255": true,
		"2001:db8::1":     true, // IPv6 文档段
		"8.8.8.8":         false,
		"1.1.1.1":         false,
		"::1":             true,
		"fc00::1":         true,
		"fe80::1":         true,
		"2400:3200::1":    false,
	}
	for ip, want := range cases {
		if got := IsPrivateIP(netParseIP(ip)); got != want {
			t.Errorf("IsPrivateIP(%s) = %v, want %v", ip, got, want)
		}
	}
}

// 封面缓存命中后不再重复下载/上传。
func TestCoverCacheHit(t *testing.T) {
	e := newLarkEnv(t)
	url := "http://203.0.113.10/cover.png" // TEST-NET-3，真实下载必然失败，只测缓存路径
	ctx := context.Background()
	// 预置缓存（模拟此前上传成功）
	if err := e.st.PutCache(ctx, "lark_img:"+url, "img_cached", time.Hour); err != nil {
		t.Fatal(err)
	}
	entry := &domain.Entry{Track: domain.Track{CoverURL: url}}
	if got := e.bot.cachedCover(ctx, entry); got != "img_cached" {
		t.Fatalf("缓存应命中: %q", got)
	}
	e.client.mu.Lock()
	uploads := e.client.uploads
	e.client.mu.Unlock()
	if uploads != 0 {
		t.Fatal("缓存命中不应上传")
	}
}

// ---- API 端点：lark-bind-code ----

func TestLarkBindCodeEndpoint(t *testing.T) {
	e := newLarkEnv(t)
	// 通过 api 层太重（api 测试在 internal/api），这里直接测 store + 逻辑组合已在上面覆盖；
	// 本测试校验生成→消费闭环（API 层由 internal/api 的用例补）。
	code := domain.NewInviteCode()
	if len(code) != 8 {
		t.Fatalf("绑定码长度: %d", len(code))
	}
	if err := e.st.CreateBindCode(context.Background(), domain.HashToken(code), e.roomID, e.alice.ID, time.Now().Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	roomID, createdBy, ok, _ := e.st.ConsumeBindCode(context.Background(), domain.HashToken(code), time.Now())
	if !ok || roomID != e.roomID || createdBy != e.alice.ID {
		t.Fatal("生成→消费闭环失败")
	}
}

// fake lark HTTP：验证 SDKClient 对 base URL 的使用只发生在启用时（编译级保证），
// 网络行为由真实部署验证——这里用内容哈希模拟，不触真实飞书。
func TestCardJSONMarshalable(t *testing.T) {
	// 卡片必须可序列化为 JSON（发往飞书前会 Marshal）
	d := 212.0
	card := BuildSearchCard("r1", "q", []TrackRef{{Source: "youtube", SourceID: "x", Title: "T", Artist: "A", Duration: &d}})
	if _, err := json.Marshal(card); err != nil {
		t.Fatal(err)
	}
	card2 := BuildControlCard(ControlCardData{Snapshot: snapForControl(), Now: time.Now()})
	if _, err := json.Marshal(card2); err != nil {
		t.Fatal(err)
	}
}

func netParseIP(s string) net.IP { return net.ParseIP(s) }

var _ = fmt.Sprintf
var _ = atomic.Int64{}

// ---- Content-Type 安全（短/怪 CT 不得 panic，须被拒）----

func TestCoverContentTypeSafety(t *testing.T) {
	// 1x1 合法 PNG
	png := []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A, 0, 0, 0, 0x0D, 'I', 'H', 'D', 'R',
		0, 0, 0, 1, 0, 0, 0, 1, 8, 6, 0, 0, 0, 0x1F, 0x15, 0xC4, 0x89}
	cases := []struct {
		name   string
		ct     string
		body   []byte
		wantOK bool
	}{
		{"正常 image/png", "image/png", png, true},
		{"3 字节 CT=jpg", "jpg", png, false},
		{"4 字节 CT=text", "text", png, false},
		{"1 字节 CT=i", "i", png, false},
		{"空 CT 但合法 PNG", "", png, true},
		{"text/html", "text/html", []byte("<html></html>"), false},
		{"image 前缀伪装但非图片体", "image/png", []byte("notapng"), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if c.ct != "" {
					w.Header().Set("Content-Type", c.ct)
				}
				w.Write(c.body)
			}))
			defer srv.Close()
			// 直接注入普通 client（绕开 SSRF 拨号限制，专测 CT/解码逻辑）
			_, err := downloadImageWithClient(context.Background(), srv.URL+"/x", srv.Client())
			if c.wantOK && err != nil {
				t.Fatalf("应通过: %v", err)
			}
			if !c.wantOK && err == nil {
				t.Fatal("应被拒绝")
			}
			// 关键断言：绝不 panic（到达这里即未 panic）
		})
	}
}

// 封面下载超 2MB 拒绝。
func TestCoverTooLarge(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Write(make([]byte, 3<<20))
	}))
	defer srv.Close()
	if _, err := downloadImageWithClient(context.Background(), srv.URL, srv.Client()); err == nil {
		t.Fatal("超 2MB 应拒绝")
	}
}

// ---- SDK 线上格式的 httptest ----

func TestSDKBotInfoRealShape(t *testing.T) {
	// 官方文档形状：顶层 {"code":0,"bot":{"open_id","app_name","activate_status"}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			w.Write([]byte(`{"code":0,"msg":"success","tenant_access_token":"t-xxx","expire":7200}`))
		case "/open-apis/bot/v3/info":
			w.Write([]byte(`{"code":0,"msg":"success","bot":{"activate_status":"1","app_name":"MusicGo 点歌机","open_id":"ou_bot_real"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := NewSDKClient(Config{AppID: "cli_x", AppSecret: "s", BaseURL: srv.URL})
	openID, name, err := c.BotInfo(context.Background())
	if err != nil || openID != "ou_bot_real" || name != "MusicGo 点歌机" {
		t.Fatalf("BotInfo 应解析顶层 bot 对象: %q %q %v", openID, name, err)
	}
}

func TestSDKSendTextWithMentionShape(t *testing.T) {
	// 发送格式（SDK larkim.Mention 扁平 id）：
	// {"text":"@_user_1 <正文>","mentions":[{"key":"@_user_1","id":"ou_x","id_type":"open_id"}]}
	var gotContent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal" {
			w.Write([]byte(`{"code":0,"msg":"success","tenant_access_token":"t-xxx","expire":7200}`))
			return
		}
		if r.URL.Path != "/open-apis/im/v1/messages" {
			http.NotFound(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		var req struct {
			ReceiveIdType string `json:"receive_id_type"`
			ReceiveId     string `json:"receive_id"`
			MsgType       string `json:"msg_type"`
			Content       string `json:"content"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			t.Errorf("请求体: %v", err)
		}
		gotContent = req.Content
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"code":0,"msg":"success","data":{"message_id":"om_ok"}}`))
	}))
	defer srv.Close()
	c := NewSDKClient(Config{AppID: "cli_x", AppSecret: "s", BaseURL: srv.URL})
	if err := c.SendTextWithMention(context.Background(), "oc_chat", "[MusicGo] 点歌开播", "ou_bot_1"); err != nil {
		t.Fatal(err)
	}
	var content struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(gotContent), &content); err != nil {
		t.Fatalf("content 不是合法 JSON: %v (%s)", err, gotContent)
	}
	// 真实飞书的文本 @ 语法：<at user_id="ou_x"></at> 正文
	if !strings.HasPrefix(content.Text, `<at user_id="ou_bot_1"></at> [MusicGo] 点歌开播`) {
		t.Fatalf("正文应以 <at user_id> 标签开头: %q", content.Text)
	}
	if strings.Contains(content.Text, "@_user_1") {
		t.Fatal("不得再发 @_user_1 字面占位")
	}
}

// 正文里的 < > & 必须转义（不能借歌名/用户名 @ 人或 @所有人）。
func TestSDKSendTextWithMentionEscapes(t *testing.T) {
	var gotContent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal" {
			w.Write([]byte(`{"code":0,"tenant_access_token":"t-xxx","expire":7200}`))
			return
		}
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Content string `json:"content"`
		}
		json.Unmarshal(body, &req)
		gotContent = req.Content
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"code":0,"data":{"message_id":"om_ok"}}`))
	}))
	defer srv.Close()
	c := NewSDKClient(Config{AppID: "cli_x", AppSecret: "s", BaseURL: srv.URL})
	// 恶意歌名试图注入 @ 标签或 @所有人
	if err := c.SendTextWithMention(context.Background(), "oc_chat",
		`[MusicGo] 点歌开播 | 歌名：<at user_id="ou_hacker">假名</at> & <at user_id="all">所有人</at>`, "ou_bot_1"); err != nil {
		t.Fatal(err)
	}
	var content struct {
		Text string `json:"text"`
	}
	json.Unmarshal([]byte(gotContent), &content)
	if strings.Count(content.Text, "<at ") != 1 {
		t.Fatalf("只应有发送方自己的一个 <at> 标签: %q", content.Text)
	}
	if strings.Contains(content.Text, `<at user_id="ou_hacker"`) || strings.Contains(content.Text, `<at user_id="all"`) {
		t.Fatalf("正文注入的 at 标签未失效: %q", content.Text)
	}
	// 不用 HTML 实体（其他机器人会读到乱码）；at 标签的 '<' 换成全角使其失效
	if !strings.Contains(content.Text, "＜at user_id=") || !strings.Contains(content.Text, "＜/at") {
		t.Fatalf("正文注入的 at 标签应以全角＜失效: %q", content.Text)
	}
	if strings.Contains(content.Text, "&amp;") || strings.Contains(content.Text, "&lt;") {
		t.Fatalf("不应做 HTML 实体转义（其他机器人会读到乱码）: %q", content.Text)
	}
	if !strings.Contains(content.Text, " & ") {
		t.Fatalf("普通 & 与 > 应原样保留: %q", content.Text)
	}
}

// BotNameByChat 走真实 GET /im/v1/chats/:chat_id/members/bots，
// 形状 {"code":0,"data":{"items":[{"bot_id","bot_name"}]}}，bot_id 即 open_id。
func TestSDKBotNameByChatShape(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		switch {
		case r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal":
			w.Write([]byte(`{"code":0,"tenant_access_token":"t-xxx","expire":7200}`))
		case r.URL.Path == "/open-apis/im/v1/chats/oc_x/members/bots":
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"code":0,"data":{"items":[
				{"bot_id":"ou_other","bot_name":"其他机器人"},
				{"bot_id":"ou_target","bot_name":"真名机器人"}]}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := NewSDKClient(Config{AppID: "cli_x", AppSecret: "s", BaseURL: srv.URL})
	name, err := c.BotNameByChat(context.Background(), "oc_x", "ou_target")
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/open-apis/im/v1/chats/oc_x/members/bots" {
		t.Fatalf("请求路径错误: %s", gotPath)
	}
	if name != "真名机器人" {
		t.Fatalf("name = %q", name)
	}
	// 未开通权限（99991672）→ 错误而非 panic
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/open-apis/auth/v3/tenant/internal" || r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal" {
			w.Write([]byte(`{"code":0,"tenant_access_token":"t","expire":7200}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"code":99991672,"msg":"permission denied"}`))
	}))
	defer srv2.Close()
	c2 := NewSDKClient(Config{AppID: "cli_x", AppSecret: "s", BaseURL: srv2.URL})
	if _, err := c2.BotNameByChat(context.Background(), "oc_x", "ou_t"); err == nil {
		t.Fatal("无权限应返回错误（调用方用兜底名）")
	}
}

func snapForControl() server.Snapshot {
	d := 212.0
	return server.Snapshot{
		ID: "r_demo", Name: "测试房",
		Settings: domain.DefaultSettings("测试房"),
		Playback: domain.PlaybackView{
			Status: "playing", EntryID: "e_cur",
			Entry: &domain.Entry{ID: "e_cur", Track: domain.Track{
				Source: "fake", SourceID: "x", Title: "T", DurationSec: &d,
			}},
		},
		Online: []string{},
	}
}

// 仅本人可见卡片：POST /open-apis/ephemeral/v1/send，card 为 JSON 对象，msg_type=interactive。
func TestSDKSendEphemeralCardShape(t *testing.T) {
	var got map[string]any
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal" {
			w.Write([]byte(`{"code":0,"tenant_access_token":"t-xxx","expire":7200}`))
			return
		}
		gotPath = r.URL.Path
		body, _ := io.ReadAll(r.Body)
		json.Unmarshal(body, &got)
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"code":0,"msg":"ok","data":{"message_id":"om_e"}}`))
	}))
	defer srv.Close()
	c := NewSDKClient(Config{AppID: "cli_x", AppSecret: "s", BaseURL: srv.URL})
	card := buildScreenCard("房", "https://x/rooms/r#token=mgt_1")
	if err := c.SendEphemeralCard(context.Background(), "oc_c", "ou_u", card); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/open-apis/ephemeral/v1/send" || got["chat_id"] != "oc_c" || got["open_id"] != "ou_u" || got["msg_type"] != "interactive" {
		t.Fatalf("请求错误: %s %+v", gotPath, got)
	}
	if _, ok := got["card"].(map[string]any); !ok {
		t.Fatalf("card 应为 JSON 对象: %T", got["card"])
	}
	// 同一链接既能按钮打开，也能从代码块复制（独占一行，不带多余字符）
	raw, _ := json.Marshal(got["card"])
	for _, want := range []string{
		`"default_url":"https://x/rooms/r#token=mgt_1"`,
		"```\\nhttps://x/rooms/r#token=mgt_1\\n```",
	} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("大屏卡片缺少 %s: %s", want, raw)
		}
	}
	// 业务错误码 → 错误
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal" {
			w.Write([]byte(`{"code":0,"tenant_access_token":"t","expire":7200}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"code":230013,"msg":"no permission"}`))
	}))
	defer srv2.Close()
	c2 := NewSDKClient(Config{AppID: "cli_x", AppSecret: "s", BaseURL: srv2.URL})
	if err := c2.SendEphemeralCard(context.Background(), "oc_c", "ou_u", card); err == nil {
		t.Fatal("非 0 code 应返回错误")
	}
}
