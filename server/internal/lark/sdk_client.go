package lark

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	lark "github.com/larksuite/oapi-sdk-go/v3"
	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
)

// SDKClient 是 Client 的生产实现：封装官方 oapi-sdk-go/v3（REST 部分）。
// 长连接部分见 ws.go（事件接入由 SDK 的 larkws 完成）。
type SDKClient struct {
	cli *lark.Client
}

func NewSDKClient(cfg Config) *SDKClient {
	opts := []lark.ClientOptionFunc{lark.WithOpenBaseUrl(cfg.BaseURL)}
	cli := lark.NewClient(cfg.AppID, cfg.AppSecret, opts...)
	return &SDKClient{cli: cli}
}

// apiErr 把 SDK 错误规整为 lark 包的错误语义（RetryableError / ErrCardMessageGone）。
func classify(err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	if strings.Contains(msg, "99991400") || strings.Contains(msg, "too many") {
		return &RetryableError{Err: err, RetryAfter: 2 * time.Second}
	}
	if strings.Contains(msg, "CARD_MESSAGE_NOT_EXIST") || strings.Contains(msg, "MESSAGE_NOT_EXIST") ||
		strings.Contains(msg, "not exist") || strings.Contains(msg, "无权操作此消息") {
		return ErrCardMessageGone
	}
	return err
}

func classifyRespErr(success bool, code int, msg string) error {
	if success {
		return nil
	}
	err := fmt.Errorf("lark api %d: %s", code, msg)
	if code == 99991400 {
		return &RetryableError{Err: err, RetryAfter: 2 * time.Second}
	}
	if code == 230002 || code == 230001 { // 卡片/消息不存在或已撤回
		return ErrCardMessageGone
	}
	return err
}

func (c *SDKClient) SendCard(ctx context.Context, chatID string, card map[string]any) (string, error) {
	content, err := json.Marshal(card)
	if err != nil {
		return "", err
	}
	resp, err := c.cli.Im.V1.Message.Create(ctx,
		larkim.NewCreateMessageReqBuilder().
			ReceiveIdType("chat_id").
			Body(larkim.NewCreateMessageReqBodyBuilder().
				ReceiveId(chatID).
				MsgType("interactive").
				Content(string(content)).
				Build()).
			Build())
	if err != nil {
		return "", classify(err)
	}
	if err := classifyRespErr(resp.Success(), resp.Code, resp.Msg); err != nil {
		return "", err
	}
	if resp.Data != nil && resp.Data.MessageId != nil {
		return *resp.Data.MessageId, nil
	}
	return "", fmt.Errorf("send card: no message_id in response")
}

// SendText 发送纯文本（群通知、真人回复）。正文统一经 atEscape：
// 来自歌名/用户名/搜索词的 at 标签会被失效（否则歌名可 @所有人）。
func (c *SDKClient) SendText(ctx context.Context, chatID, text string) error {
	content, _ := json.Marshal(map[string]any{"text": atEscape(text)})
	resp, err := c.cli.Im.V1.Message.Create(ctx,
		larkim.NewCreateMessageReqBuilder().
			ReceiveIdType("chat_id").
			Body(larkim.NewCreateMessageReqBodyBuilder().
				ReceiveId(chatID).
				MsgType("text").
				Content(string(content)).
				Build()).
			Build())
	if err != nil {
		return classify(err)
	}
	return classifyRespErr(resp.Success(), resp.Code, resp.Msg)
}

func (c *SDKClient) PatchCard(ctx context.Context, messageID string, card map[string]any) error {
	content, err := json.Marshal(card)
	if err != nil {
		return err
	}
	resp, err := c.cli.Im.V1.Message.Patch(ctx,
		larkim.NewPatchMessageReqBuilder().
			MessageId(messageID).
			Body(larkim.NewPatchMessageReqBodyBuilder().
				Content(string(content)).
				Build()).
			Build())
	if err != nil {
		return classify(err)
	}
	return classifyRespErr(resp.Success(), resp.Code, resp.Msg)
}

// SendEphemeralCard 在群内发一条仅指定用户可见的临时卡片（POST /open-apis/ephemeral/v1/send）。
// 请求体中 card 必须为 JSON 对象（非字符串），msg_type 固定为 "interactive"。
func (c *SDKClient) SendEphemeralCard(ctx context.Context, chatID, openID string, card map[string]any) error {
	payload := map[string]any{
		"chat_id":  chatID,
		"open_id":  openID,
		"msg_type": "interactive",
		"card":     card,
	}
	resp, err := c.cli.Post(ctx, "/open-apis/ephemeral/v1/send", payload, larkcore.AccessTokenTypeTenant)
	if err != nil {
		return classify(err)
	}
	var res struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	parsed := json.Unmarshal(resp.RawBody, &res) == nil
	if resp.StatusCode == http.StatusTooManyRequests || (parsed && res.Code == 99991400) {
		return &RetryableError{
			Err:        fmt.Errorf("ephemeral send http %d code %d: %s", resp.StatusCode, res.Code, res.Msg),
			RetryAfter: 2 * time.Second,
		}
	}
	if resp.StatusCode >= 500 {
		return &RetryableError{Err: fmt.Errorf("ephemeral send http %d", resp.StatusCode), RetryAfter: 2 * time.Second}
	}
	if parsed && res.Code != 0 {
		return fmt.Errorf("lark api %d: %s", res.Code, res.Msg)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("ephemeral send http %d", resp.StatusCode)
	}
	if !parsed {
		return fmt.Errorf("ephemeral send: invalid json response")
	}
	return nil
}

func (c *SDKClient) UploadImage(ctx context.Context, data []byte) (string, error) {
	resp, err := c.cli.Im.V1.Image.Create(ctx,
		larkim.NewCreateImageReqBuilder().
			Body(larkim.NewCreateImageReqBodyBuilder().
				ImageType("message").
				Image(strings.NewReader(string(data))).
				Build()).
			Build())
	if err != nil {
		return "", classify(err)
	}
	if err := classifyRespErr(resp.Success(), resp.Code, resp.Msg); err != nil {
		return "", err
	}
	if resp.Data != nil && resp.Data.ImageKey != nil {
		return *resp.Data.ImageKey, nil
	}
	return "", fmt.Errorf("upload image: no image_key in response")
}

// BotInfo 拉取自己（本应用机器人）的 open_id 与名字。
func (c *SDKClient) BotInfo(ctx context.Context) (string, string, error) {
	resp, err := c.cli.Get(ctx, "/open-apis/bot/v3/info", nil, larkcore.AccessTokenTypeTenant)
	if err != nil {
		return "", "", classify(err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("bot info http %d", resp.StatusCode)
	}
	// 官方文档：响应为顶层 {"code":0,"bot":{"open_id","app_name","activate_status"}}（非 data 包装）
	var info struct {
		Code int `json:"code"`
		Bot  struct {
			OpenID  string `json:"open_id"`
			AppName string `json:"app_name"`
		} `json:"bot"`
	}
	if err := json.Unmarshal(resp.RawBody, &info); err != nil {
		return "", "", err
	}
	if info.Bot.OpenID == "" {
		return "", "", fmt.Errorf("bot info: no open_id in response")
	}
	return info.Bot.OpenID, info.Bot.AppName, nil
}

// BotNameByChat 按 GET /im/v1/chats/:chat_id/members/bots 解析机器人显示名。
// 应用身份；需 im:chat.members:read（未开返回 99991672 → 明确错误由调用方兜底）。
func (c *SDKClient) BotNameByChat(ctx context.Context, chatID, openID string) (string, error) {
	resp, err := c.cli.Get(ctx, "/open-apis/im/v1/chats/"+chatID+"/members/bots", nil, larkcore.AccessTokenTypeTenant)
	if err != nil {
		return "", classify(err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("chat bots http %d", resp.StatusCode)
	}
	var data struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			Items []struct {
				BotID   string `json:"bot_id"`
				BotName string `json:"bot_name"`
			} `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(resp.RawBody, &data); err != nil {
		return "", err
	}
	if data.Code != 0 {
		return "", fmt.Errorf("chat bots api %d: %s", data.Code, data.Msg)
	}
	for _, it := range data.Data.Items {
		if it.BotID == openID && it.BotName != "" {
			return it.BotName, nil
		}
	}
	return "", fmt.Errorf("bot %s not in chat member list", openIDSuffix(openID))
}

// ChatMemberName 拉取群成员名单解析真人显示名（翻页，最多 5 页 ×100）。
func (c *SDKClient) ChatMemberName(ctx context.Context, chatID, openID string) (string, error) {
	pageToken := ""
	for page := 0; page < 5; page++ {
		path := "/open-apis/im/v1/chats/" + chatID + "/members?member_id_type=open_id&page_size=100"
		if pageToken != "" {
			path += "&page_token=" + pageToken
		}
		resp, err := c.cli.Get(ctx, path, nil, larkcore.AccessTokenTypeTenant)
		if err != nil {
			return "", classify(err)
		}
		if resp.StatusCode != http.StatusOK {
			return "", fmt.Errorf("chat members http %d", resp.StatusCode)
		}
		var data struct {
			Code int `json:"code"`
			Data struct {
				Items []struct {
					MemberID string `json:"member_id"`
					Name     string `json:"name"`
				} `json:"items"`
				HasMore bool   `json:"has_more"`
				Token   string `json:"page_token"`
			} `json:"data"`
		}
		if err := json.Unmarshal(resp.RawBody, &data); err != nil {
			return "", err
		}
		if data.Code != 0 {
			return "", fmt.Errorf("chat members api %d", data.Code)
		}
		for _, it := range data.Data.Items {
			if it.MemberID == openID && it.Name != "" {
				return it.Name, nil
			}
		}
		if !data.Data.HasMore {
			break
		}
		pageToken = data.Data.Token
	}
	return "", fmt.Errorf("member %s not in chat list page", openIDSuffix(openID))
}

// SendTextWithMention 发送开头 @ mentionOpenID 的文本。
// 真实飞书的文本 @ 语法是 <at user_id="ou_xxx">名字</at>（mentions 字段仅收消息时由
// 飞书回填，发送时不认 @_user_1 占位——真群实测字面显示且 mentions 为 null）。
// 正文里来自歌名/用户名/搜索词的 <、>、& 一律转义，防止借内容 @ 别人或 @所有人。
func (c *SDKClient) SendTextWithMention(ctx context.Context, chatID, text, mentionOpenID string) error {
	content, _ := json.Marshal(map[string]any{
		"text": fmt.Sprintf("<at user_id=\"%s\"></at> %s",
			atEscape(mentionOpenID), atEscape(text)),
	})
	resp, err := c.cli.Im.V1.Message.Create(ctx,
		larkim.NewCreateMessageReqBuilder().
			ReceiveIdType("chat_id").
			Body(larkim.NewCreateMessageReqBodyBuilder().
				ReceiveId(chatID).
				MsgType("text").
				Content(string(content)).
				Build()).
			Build())
	if err != nil {
		return classify(err)
	}
	return classifyRespErr(resp.Success(), resp.Code, resp.Msg)
}

// atTagPattern 匹配 at 标签的开头（<at 或 </at，不分大小写）。
var atTagPattern = regexp.MustCompile(`(?i)<(/?at)`)

// atEscape 使正文中可能出现的 at 标签失效：
// '<at' 与 '</at'（不分大小写）的 '<' 换成全角'＜'，飞书不再解析为 @；
// 其余字符（包括 &、>、单独的 <）原样保留——真飞书文本消息不解析 HTML 实体，
// &amp; 会被其他机器人原样读出。
func atEscape(s string) string {
	return atTagPattern.ReplaceAllString(s, "＜$1")
}

var _ Client = (*SDKClient)(nil)
var _ = larkcore.LogLevelDebug
