package lark

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	"github.com/luckybot-dev/MusicGo/server/internal/server"
	"github.com/luckybot-dev/MusicGo/server/internal/source"
	fakesrc "github.com/luckybot-dev/MusicGo/server/internal/source/fake"
	youtubesrc "github.com/luckybot-dev/MusicGo/server/internal/source/youtube"
	"github.com/luckybot-dev/MusicGo/server/internal/store"
)

// ---- 假飞书客户端 ----

type sentCard struct {
	chatID string
	card   map[string]any
	msgID  string
}

type sentText struct {
	chatID  string
	text    string
	mention string // 非空表示该条开头 @ 了这个 open_id
}

// sentDM 记录一条仅本人可见的临时卡片：text = 标题 + 换行 + 按钮链接。
type sentDM struct {
	chatID string
	openID string
	text   string
	card   map[string]any
}

type patchRec struct {
	msgID string
	card  map[string]any
}

type fakeClient struct {
	cardErr        error // SendCard 的失败
	mu             sync.Mutex
	cards          []sentCard
	texts          []sentText
	dms            []sentDM
	dmErr          error // 非空：临时卡片一律发不出去（不可重试）
	patches        []patchRec
	patchErrs      map[string][]error // msgID → 错误队列（每次尝试弹出队首；空=成功）
	patchAttempts  map[string]int     // msgID → PatchCard 总尝试次数（含失败）
	botNames       map[string]string  // BotName 注入（open_id → 名字）
	dmFail         int                // 前 N 次 DM 失败（可重试错误）
	panicNextText  bool               // 下一次 SendText panic（测 panic 恢复）
	mentionErrOnce bool               // 下一次 SendTextWithMention panic（测 @ 回复失败兜底）
	slowMention    time.Duration      // 非零：SendTextWithMention 阻塞该时长后返回错误（慢失败）
	nextID         int
	uploads        int
}

func newFakeClient() *fakeClient {
	return &fakeClient{patchErrs: map[string][]error{}, patchAttempts: map[string]int{}, botNames: map[string]string{}, nextID: 1000}
}

// cardV2Allowed 官方 JSON 2.0 各组件合法字段表（依据 lark-cards-v2.md §1.3 enum 表
// 与 feishu-cards/card-json-v2-components 文档逐组件核对；2.0 不认的字段一律拒绝，
// 防止“mode 之类旧字段”再漏过——假飞书按 schema 校验）。
var cardV2Allowed = map[string]map[string]bool{
	"root":       {"schema": true, "config": true, "header": true, "body": true},
	"config":     {"update_multi": true, "enable_forward": true},
	"header":     {"title": true, "template": true, "subtitle": true, "ud_icon": true},
	"title":      {"tag": true, "content": true},
	"subtitle":   {"tag": true, "content": true},
	"body":       {"elements": true},
	"hr":         {"tag": true, "element_id": true, "margin": true},
	"markdown":   {"tag": true, "element_id": true, "content": true, "text_size": true, "text_align": true, "margin": true, "icon": true, "color": true},
	"img":        {"tag": true, "element_id": true, "img_key": true, "alt": true, "title": true, "corner_radius": true, "scale_type": true, "size": true, "transparent": true, "preview": true, "margin": true, "custom_width": true, "compact_width": true, "sizing": true},
	"column_set": {"tag": true, "element_id": true, "flex_mode": true, "horizontal_spacing": true, "horizontal_align": true, "vertical_align": true, "columns": true, "margin": true, "background_style": true},
	"column":     {"tag": true, "element_id": true, "width": true, "weight": true, "vertical_align": true, "elements": true, "background_style": true},
	"button":     {"tag": true, "element_id": true, "name": true, "text": true, "type": true, "size": true, "width": true, "behaviors": true, "disabled": true, "margin": true, "form_action_type": true, "icon": true},
	"behaviors":  {"type": true, "value": true, "default_url": true, "android_url": true, "ios_url": true, "pc_url": true},
	"input":      {"tag": true, "element_id": true, "name": true, "input_type": true, "width": true, "max_length": true, "required": true, "placeholder": true, "margin": true, "label": true, "value": true},
	"form":       {"tag": true, "element_id": true, "name": true, "elements": true},
	"plain_text": {"tag": true, "content": true},
	"lark_md":    {"tag": true, "content": true},
}

// validateCardV2 校验卡片 JSON 2.0 字段合法性（假飞书防线：拒绝文档外字段）。
func validateCardV2(card map[string]any) error {
	return validateV2Node("root", card, "card")
}

func validateV2Node(kind string, node map[string]any, path string) error {
	allowed, ok := cardV2Allowed[kind]
	if !ok {
		return nil // 未知组件类型不拦（新组件由真实飞书验收）
	}
	for k, v := range node {
		if !allowed[k] {
			return fmt.Errorf("假飞书拒绝 JSON 2.0 非法字段 %q（%s.%s）——对照官方文档", k, path, k)
		}
		switch k {
		case "header", "config", "body", "title", "subtitle", "text", "alt", "placeholder":
			if m, ok := v.(map[string]any); ok {
				childKind := k
				if k == "text" || k == "alt" || k == "placeholder" {
					childKind = "plain_text"
				}
				if err := validateV2Node(childKind, m, path+"."+k); err != nil {
					return err
				}
			}
		case "elements", "columns":
			if arr, ok := v.([]any); ok {
				for i, el := range arr {
					if m, ok := el.(map[string]any); ok {
						tag, _ := m["tag"].(string)
						if err := validateV2Node(tag, m, fmt.Sprintf("%s.%s[%d]", path, k, i)); err != nil {
							return err
						}
					}
				}
			}
		case "behaviors":
			if arr, ok := v.([]any); ok {
				for i, el := range arr {
					if m, ok := el.(map[string]any); ok {
						if err := validateV2Node("behaviors", m, fmt.Sprintf("%s.behaviors[%d]", path, i)); err != nil {
							return err
						}
					}
				}
			}
		}
	}
	return nil
}

func fmtIndex(i int) string { return fmt.Sprintf("[%d]", i) }

func (f *fakeClient) SendCard(_ context.Context, chatID string, card map[string]any) (string, error) {
	if err := validateCardV2(card); err != nil {
		return "", err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.cardErr != nil {
		return "", f.cardErr
	}
	f.nextID++
	id := "om_" + itoa(f.nextID)
	f.cards = append(f.cards, sentCard{chatID, card, id})
	return id, nil
}

func (f *fakeClient) SendText(_ context.Context, chatID, text string) error {
	f.mu.Lock()
	if f.panicNextText {
		f.panicNextText = false
		f.mu.Unlock()
		panic("fake send text boom")
	}
	defer f.mu.Unlock()
	f.texts = append(f.texts, sentText{chatID: chatID, text: text})
	return nil
}

func (f *fakeClient) PatchCard(ctx context.Context, messageID string, card map[string]any) error {
	if err := validateCardV2(card); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.patchAttempts[messageID]++
	if errs := f.patchErrs[messageID]; len(errs) > 0 {
		err := errs[0]
		f.patchErrs[messageID] = errs[1:]
		return err
	}
	f.patches = append(f.patches, patchRec{messageID, card})
	return nil
}

func (f *fakeClient) attempts(msgID string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.patchAttempts[msgID]
}

func (f *fakeClient) SendEphemeralCard(_ context.Context, chatID, openID string, card map[string]any) error {
	if err := validateCardV2(card); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.dmErr != nil {
		return f.dmErr
	}
	if f.dmFail > 0 {
		f.dmFail--
		return &RetryableError{Err: errFakeNet, RetryAfter: 10 * time.Millisecond}
	}
	title := ""
	if h, ok := card["header"].(map[string]any); ok {
		if t, ok := h["title"].(map[string]any); ok {
			title, _ = t["content"].(string)
		}
	}
	link := ""
	if body, ok := card["body"].(map[string]any); ok {
		els, _ := body["elements"].([]any)
		for _, el := range els {
			m, _ := el.(map[string]any)
			bs, _ := m["behaviors"].([]any)
			for _, bh := range bs {
				bm, _ := bh.(map[string]any)
				if bm["type"] == "open_url" {
					link, _ = bm["default_url"].(string)
				}
			}
		}
	}
	f.dms = append(f.dms, sentDM{chatID, openID, title + "\n" + link, card})
	return nil
}

var errFakeNet = errNet()

func (f *fakeClient) BotInfo(_ context.Context) (string, string, error) {
	return "ou_self_bot", "MusicGo", nil
}

func (f *fakeClient) ChatMemberName(_ context.Context, chatID, openID string) (string, error) {
	return f.BotNameByChat(_ctx(), chatID, openID)
}

func _ctx() context.Context { return context.Background() }

func (f *fakeClient) BotNameByChat(_ context.Context, chatID, openID string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if n, ok := f.botNames[chatID+"|"+openID]; ok {
		return n, nil
	}
	if n, ok := f.botNames[openID]; ok { // 简便注入：不带群前缀也认
		return n, nil
	}
	return "", fmt.Errorf("fake: no bot name for %s", openIDSuffix(openID))
}

// SendTextWithMention 模拟真实飞书行为：只认 <at user_id="..."> 语法；
// 字面 @_user_1 占位算没有 @（mention 留空，旧写法测试会失败）。
func (f *fakeClient) SendTextWithMention(_ context.Context, chatID, text, mentionOpenID string) error {
	f.mu.Lock()
	slow := f.slowMention
	f.mu.Unlock()
	if slow > 0 {
		time.Sleep(slow)
	}
	f.mu.Lock()
	if f.mentionErrOnce {
		f.mentionErrOnce = false
		f.mu.Unlock()
		return fmt.Errorf("fake mention failure")
	}
	defer f.mu.Unlock()
	// 真实行为：SDKClient 会把 text 包装成 "<at user_id=\"ou_x\"></at> 正文" 再发送；
	// fake 在这里构造同样的最终 content，再解析 <at> 标签（只有真标签才算 @）。
	finalText := fmt.Sprintf("<at user_id=\"%s\"></at> %s", atEscape(mentionOpenID), atEscape(text))
	mentioned := parseAtTarget(finalText)
	if mentioned != mentionOpenID {
		mentioned = "" // @ 被正文转义破坏或指向他人：按真实飞书行为记为没有 @（或指向被注入者）
	}
	f.texts = append(f.texts, sentText{chatID: chatID, text: text, mention: mentioned})
	return nil
}

// atTagRe 解析文本里的 <at user_id="..."> 标签（真实飞书行为）。
var atTagRe = regexp.MustCompile(`<at user_id="([^"]+)"`)

func parseAtTarget(text string) string {
	if m := atTagRe.FindStringSubmatch(text); m != nil {
		return m[1]
	}
	return ""
}

func (f *fakeClient) UploadImage(_ context.Context, data []byte) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.uploads++
	return "img_key_" + itoa(f.uploads), nil
}

func errNet() (e error) { e = &netErr{}; return }

type netErr struct{}

func (*netErr) Error() string { return "fake network error" }

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	s := ""
	for n > 0 {
		s = string(rune('0'+n%10)) + s
		n /= 10
	}
	return s
}

// searchCardsTo 返回某人在某群收到的、仅本人可见的搜索结果卡。
func (f *fakeClient) searchCardsTo(chatID, openID string) []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []map[string]any
	for _, d := range f.dms {
		if d.chatID == chatID && d.openID == openID && strings.HasPrefix(d.text, "点歌搜索：") {
			out = append(out, d.card)
		}
	}
	return out
}

// cardsTo 返回发到某群的全部卡片。
func (f *fakeClient) cardsTo(chatID string) []sentCard {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []sentCard
	for _, c := range f.cards {
		if c.chatID == chatID {
			out = append(out, c)
		}
	}
	return out
}

func (f *fakeClient) textsRaw(chatID string) []sentText {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []sentText
	for _, t := range f.texts {
		if t.chatID == chatID {
			out = append(out, t)
		}
	}
	return out
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func (f *fakeClient) textsToRaw(chatID string) []sentText {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []sentText
	for _, t := range f.texts {
		if t.chatID == chatID {
			out = append(out, t)
		}
	}
	return out
}

func (f *fakeClient) textsTo(chatID string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []string{}
	for _, t := range f.texts {
		if t.chatID == chatID {
			out = append(out, t.text)
		}
	}
	return out
}

func (f *fakeClient) lastText(chatID string) string {
	ts := f.textsTo(chatID)
	if len(ts) == 0 {
		return ""
	}
	return ts[len(ts)-1]
}

func (f *fakeClient) patchCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.patches)
}

func (f *fakeClient) cardCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.cards)
}

// ---- 测试环境 ----

type larkEnv struct {
	t      *testing.T
	st     *store.Store
	rt     *server.Runtime
	reg    *source.Registry
	bot    *Bot
	client *fakeClient
	alice  *store.User // human owner
	bob    *store.User // human member
	roomID string
	dbPath string
}

func newLarkEnv(t *testing.T, mods ...func(*Config)) *larkEnv {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "lark.db")
	return newLarkEnvAt(t, dbPath, mods...)
}

func newLarkEnvAt(t *testing.T, dbPath string, mods ...func(*Config)) *larkEnv {
	t.Helper()
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	reg := source.NewRegistry()
	reg.Register(fakesrc.New())
	reg.Register(youtubesrc.New("", "", nil, st))
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	rt, err := server.New(server.Config{DBPath: dbPath, EventKeep: 2000}, st, domain.RealClock{}, reg, logger)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { rt.Close() })
	cfg := Config{
		AppID: "cli_test", AppSecret: "secret", Domain: "feishu",
		BaseURL: ResolveBaseURL("feishu"), WebURL: "http://127.0.0.1:8870",
		CardMinInterval: 50 * time.Millisecond, CardDebounce: 20 * time.Millisecond,
		SearchLimit: 5, SearchPerMinute: 100, BindCodeTTL: 10 * time.Minute,
		SearchEnabled:   true, // 测试环境默认开（生产默认关）；关闭态单独测试
		RetryBackoffs:   []time.Duration{10 * time.Millisecond, 20 * time.Millisecond, 30 * time.Millisecond},
		BotNameCooldown: 50 * time.Millisecond,
	}
	for _, m := range mods {
		m(&cfg)
	}
	client := newFakeClient()
	bot := NewBot(cfg, st, rt, reg, domain.RealClock{}, client, logger)
	t.Cleanup(func() { bot.Syncer().StopAll() })
	e := &larkEnv{t: t, st: st, rt: rt, reg: reg, bot: bot, client: client, dbPath: dbPath}

	// alice：房间房主（human）；bob：成员（human）
	e.alice = e.newUser("alice")
	e.bob = e.newUser("bob")
	e.roomID, _ = e.createRoom("测试房")
	_, _ = e.join(e.bob.ID)
	return e
}

var _ = context.Background

func (e *larkEnv) newUser(name string) *store.User {
	u := store.User{ID: domain.NewID("u_"), Kind: domain.KindHuman, Name: name, CreatedAt: time.Now().UTC()}
	if err := e.st.CreateUser(context.Background(), u); err != nil {
		e.t.Fatal(err)
	}
	return &u
}

func (e *larkEnv) createRoom(name string) (string, error) {
	actor := domain.Actor{UserID: e.alice.ID, Name: e.alice.Name, Kind: e.alice.Kind}
	r, err := e.rt.CreateRoom(actor, name)
	if err != nil {
		return "", err
	}
	return r.ID, nil
}

func (e *larkEnv) join(userID string) (bool, error) {
	var already bool
	var err error
	_ = e.rt.Mutate(e.roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
		u := e.st0(userID)
		al, evts, err2 := r.Join(domain.Actor{UserID: userID, Name: u, Kind: domain.KindHuman}, r.InviteCode, time.Now().UTC())
		already = al
		return evts, err2
	})
	return already, err
}

func (e *larkEnv) st0(userID string) string {
	u, _ := e.st.GetUser(context.Background(), userID)
	if u == nil {
		return userID
	}
	return u.Name
}

// bindChat 模拟房主已生成绑定码并在群内完成绑定。
func (e *larkEnv) bindChat(chatID, ownerOpenID string) string {
	e.t.Helper()
	code := e.newBindCode()
	e.bot.OnMessage(context.Background(), GroupMessage{
		EventID: "ev_bind_" + chatID, ChatID: chatID, OpenID: ownerOpenID, SenderType: "user", Text: "绑定 " + code,
	})
	return code
}

func (e *larkEnv) newBindCode() string {
	e.t.Helper()
	code := domain.NewInviteCode()
	if err := e.st.CreateBindCode(context.Background(), domain.HashToken(code), e.roomID, e.alice.ID, time.Now().UTC().Add(10*time.Minute)); err != nil {
		e.t.Fatal(err)
	}
	return code
}

// waitChatText 轮询等待某群收到包含 sub 的文本（供通知类断言）。
func (e *larkEnv) waitChatText(chatID, sub string, timeout time.Duration) (string, bool) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if last := e.client.lastText(chatID); strings.Contains(last, sub) {
			return last, true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return "", false
}

// textsMentionTo 返回某群 @ 了指定 open_id 的回复（机器人协议断言）。
func (f *fakeClient) textsMentionTo(chatID, openID string) []sentText {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []sentText{}
	for _, t := range f.texts {
		if t.chatID == chatID && t.mention == openID {
			out = append(out, t)
		}
	}
	return out
}
