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
//	DJ <名字或@某人> [时长]  指定 DJ（仅房主/管理员），时长如 2小时、90分钟、1天，默认 2 小时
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

func isDJEndWord(s string) bool {
	switch strings.ToLower(s) {
	case "下台", "结束", "撤销", "取消", "end", "stop", "off":
		return true
	}
	return false
}

// djTarget 在房间成员里找名字；mentions（消息里 @ 到的人名）优先。
// 返回 user_id；找不到或重名时返回给用户看的说明。
func djTarget(r *domain.Room, mentions []string, text string) (string, string) {
	cands := append([]string{}, mentions...)
	if text = strings.TrimSpace(strings.TrimPrefix(text, "@")); text != "" {
		cands = append(cands, text)
	}
	for _, name := range cands {
		var ids []string
		for _, uid := range r.MemberOrder {
			if m := r.Members[uid]; m != nil && strings.EqualFold(strings.TrimSpace(m.Name), strings.TrimSpace(name)) {
				ids = append(ids, uid)
			}
		}
		switch len(ids) {
		case 1:
			return ids[0], ""
		case 0:
			continue
		default:
			return "", fmt.Sprintf("房间里有 %d 个成员叫「%s」，请在网页上指定 DJ", len(ids), name)
		}
	}
	if len(cands) == 0 {
		return "", "请写上要当 DJ 的成员名字"
	}
	return "", fmt.Sprintf("房间里没有叫「%s」的成员（对方要先在房间里点过歌或加入过房间）", cands[len(cands)-1])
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
	// 本机器人的名字在不知道自己 open_id 时也可能混在 Mentions 里：只保留房间成员
	var mentions []string
	_ = b.rt.Read(roomID, func(r *domain.Room, _ server.Live) {
		for _, name := range m.Mentions {
			if id, _ := djTarget(r, []string{name}, ""); id != "" {
				mentions = append(mentions, name)
			}
		}
	})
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
			id, why := djTarget(r, mentions, nameText)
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
			_, evts, err = r.GrantDJ(r.Actor(user.ID), target, d, 0, b.clock.Now())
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
