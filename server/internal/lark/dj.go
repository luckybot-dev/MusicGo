package lark

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	"github.com/luckybot-dev/MusicGo/server/internal/server"
)

// DJ 指令：
//
//	DJ                     查看当前 DJ
//	DJ <名字/@/u_id> [时长]  指定 DJ（仅房主/管理员），时长如 2小时、90分钟、1天，默认 2 小时；
//	                       已有人值班时是交接：现任 DJ 下台，段落照常播完
//	DJ 加 <名字> [时长]      与现任 DJ 同时值班
//	DJ 下台 [名字或@某人]    结束 DJ（不写名字表示自己下台；撤别人需房主/管理员）

const djDefaultDuration = 2 * time.Hour

var djDurationRe = regexp.MustCompile(`^(\d+(?:\.\d+)?)\s*(h|hr|hours?|小时|个小时|钟头|m|min|mins|minutes?|分钟|分|d|days?|天)?$`)

// parseDJDuration 解析时长；不是时长返回 false。
func parseDJDuration(s string) (time.Duration, bool) {
	m := djDurationRe.FindStringSubmatch(strings.ToLower(strings.TrimSpace(s)))
	if m == nil {
		return 0, false
	}
	n, err := strconv.ParseFloat(m[1], 64)
	if err != nil || n <= 0 {
		return 0, false
	}
	unit := time.Hour
	switch m[2] {
	case "m", "min", "mins", "minute", "minutes", "分钟", "分":
		unit = time.Minute
	case "d", "day", "days", "天":
		unit = 24 * time.Hour
	}
	return time.Duration(n * float64(unit)), true
}

func isCoDJWord(s string) bool {
	switch strings.ToLower(s) {
	case "加", "添加", "增加", "add", "co":
		return true
	}
	return false
}

func isDJEndWord(s string) bool {
	switch strings.ToLower(s) {
	case "下台", "结束", "撤销", "取消", "end", "stop", "off":
		return true
	}
	return false
}

// memberRef 是一次「指人」：@某人（带 open_id）或文本里写的名字 / user_id。
type memberRef struct {
	name   string
	userID string // 由 open_id 或 u_ 前缀直接得到的 user_id
}

// mentionRefs 把消息里 @ 到的人转成 memberRef：open_id 能对上已注册用户的直接带上 user_id。
func (b *Bot) mentionRefs(ctx context.Context, m GroupMessage) []memberRef {
	refs := make([]memberRef, 0, len(m.Mentions))
	for i, name := range m.Mentions {
		ref := memberRef{name: name}
		if i < len(m.mentionIDs) && m.mentionIDs[i] != "" {
			if u, _ := b.st.UserByIdentity(ctx, "feishu", m.mentionIDs[i]); u != nil {
				ref.userID = u.ID
			}
		}
		refs = append(refs, ref)
	}
	return refs
}

// membersNamed 返回名字匹配的成员 user_id（按入房顺序）。
func membersNamed(r *domain.Room, name string) []string {
	var ids []string
	name = strings.TrimSpace(name)
	for _, uid := range r.MemberOrder {
		if m := r.Members[uid]; m != nil && strings.EqualFold(strings.TrimSpace(m.Name), name) {
			ids = append(ids, uid)
		}
	}
	return ids
}

// relevantMentions 只保留指向房间成员的 @（去掉 @ 本机器人、@ 群里不在房间的人）。
func relevantMentions(r *domain.Room, refs []memberRef) []memberRef {
	var out []memberRef
	for _, ref := range refs {
		if (ref.userID != "" && r.Members[ref.userID] != nil) || len(membersNamed(r, ref.name)) > 0 {
			out = append(out, ref)
		}
	}
	return out
}

// pickMember 在房间成员里找要操作的人：@ 优先（open_id 精确匹配，其次名字），
// 然后是文本里的 user_id 或名字。重名时返回说明，让用户改写 user_id。
func pickMember(r *domain.Room, mentions []memberRef, text string) (string, string) {
	refs := append([]memberRef{}, mentions...)
	if text = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(text), "@")); text != "" {
		ref := memberRef{name: text}
		if strings.HasPrefix(text, "u_") {
			ref.userID = text
		}
		refs = append(refs, ref)
	}
	if len(refs) == 0 {
		return "", "请写上成员名字、@ 对方，或写 user_id（u_ 开头）"
	}
	for _, ref := range refs {
		if ref.userID != "" && r.Members[ref.userID] != nil {
			return ref.userID, ""
		}
		switch ids := membersNamed(r, ref.name); len(ids) {
		case 0:
			continue
		case 1:
			return ids[0], ""
		default:
			return "", fmt.Sprintf("房间里有 %d 个成员叫「%s」（%s），请改写成 user_id", len(ids), ref.name, strings.Join(ids, "、"))
		}
	}
	last := refs[len(refs)-1]
	if last.userID != "" && last.name == last.userID {
		return "", fmt.Sprintf("房间里没有 user_id 为 %s 的成员", last.userID)
	}
	return "", fmt.Sprintf("房间里没有叫「%s」的成员（对方要先在房间里点过歌或加入过房间）", last.name)
}

func (b *Bot) cmdDJ(ctx context.Context, m GroupMessage, roomID, rest string) {
	human := isHuman(m.SenderType)
	user := b.resolveMember(ctx, m.ChatID, roomID, m.OpenID, human, true)
	if user == nil {
		return
	}
	fail := func(code, reason, next string) {
		if human {
			b.reply(ctx, m.ChatID, reason+"。")
		} else {
			b.replyBot(ctx, m, botERR(code, reason, next))
		}
		b.logCmd(m, "dj", code)
	}

	words := strings.Fields(rest)
	refs := b.mentionRefs(ctx, m)
	var mentions []memberRef
	_ = b.rt.Read(roomID, func(r *domain.Room, _ server.Live) { mentions = relevantMentions(r, refs) })
	// DJ：列出当前 DJ
	if len(words) == 0 && len(mentions) == 0 {
		var lines []string
		_ = b.rt.Read(roomID, func(r *domain.Room, _ server.Live) {
			for _, g := range r.ActiveDJs(b.clock.Now()) {
				name := g.UserID
				if mem := r.Members[g.UserID]; mem != nil {
					name = mem.Name
				}
				lines = append(lines, fmt.Sprintf("%s（到 %s）", ptTruncate(name, 30), g.Until.In(notifyZone).Format("01-02 15:04")))
			}
		})
		text := "当前没有 DJ。房主或管理员可以发送「DJ <名字> 2小时」指定。"
		if len(lines) > 0 {
			text = "当前 DJ：" + strings.Join(lines, "、")
		}
		if human {
			b.reply(ctx, m.ChatID, text)
		} else {
			b.replyBot(ctx, m, botOK("dj", text))
		}
		b.logCmd(m, "dj", "ok")
		return
	}

	end := len(words) > 0 && isDJEndWord(words[0])
	if end {
		words = words[1:]
	}
	// DJ 加 <名字>：与现任 DJ 同时值班；默认是交接
	coDJ := !end && len(words) > 0 && isCoDJWord(words[0])
	if coDJ {
		words = words[1:]
	}
	d := djDefaultDuration
	if !end && len(words) > 0 {
		if v, ok := parseDJDuration(words[len(words)-1]); ok {
			d = v
			words = words[:len(words)-1]
		}
	}
	nameText := strings.Join(words, " ")

	var events []domain.Event
	var targetErr string
	err := b.rt.Mutate(roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
		target := user.ID
		if nameText != "" || len(mentions) > 0 || !end {
			id, why := pickMember(r, mentions, nameText)
			if id == "" {
				targetErr = why
				return nil, nil
			}
			target = id
		}
		var evts []domain.Event
		var err error
		if end {
			evts, err = r.EndDJ(r.Actor(user.ID), target, b.clock.Now())
		} else {
			_, evts, err = r.GrantDJ(r.Actor(user.ID), target, d, 0, coDJ, b.clock.Now())
		}
		events = evts
		return evts, err
	})
	if targetErr != "" {
		fail("not_found", targetErr, "发送「DJ」查看当前 DJ")
		return
	}
	if err != nil {
		forbidden := "只有房主或管理员可以指定 DJ"
		if end {
			forbidden = "只有房主、管理员或 DJ 本人可以结束 DJ"
		}
		fail(domainErrCode(err), domainErrText(err, forbidden), "发送「DJ」查看当前 DJ")
		return
	}
	b.notifyMutating(ctx, m, roomID, events)
	b.logCmd(m, "dj", "ok")
}
