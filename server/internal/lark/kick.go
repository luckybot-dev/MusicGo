package lark

import (
	"context"
	"fmt"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	"github.com/luckybot-dev/MusicGo/server/internal/server"
)

// cmdKick：踢 <名字/@/u_id>（仅房主）。移出成员并撤下其待播；不是封禁，对方再发指令会重新入房。
func (b *Bot) cmdKick(ctx context.Context, m GroupMessage, roomID, rest string) {
	human := isHuman(m.SenderType)
	user := b.resolveMember(ctx, m.ChatID, roomID, m.OpenID, human, true)
	if user == nil {
		return
	}
	fail := func(code, reason string) {
		if human {
			b.reply(ctx, m.ChatID, reason+"。")
		} else {
			b.replyBot(ctx, m, botERR(code, reason, "发送「帮助」查看用法"))
		}
		b.logCmd(m, "kick", code)
	}
	refs := b.mentionRefs(ctx, m)
	var (
		events    []domain.Event
		targetErr string
		name      string
		removed   int
	)
	err := b.rt.Mutate(roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
		id, why := pickMember(r, relevantMentions(r, refs), rest)
		if id == "" {
			targetErr = why
			return nil, nil
		}
		if mem := r.Members[id]; mem != nil {
			name = mem.Name
		}
		evts, err := r.Kick(r.Actor(user.ID), id, b.clock.Now())
		events = evts
		for _, ev := range evts {
			removed += len(strSliceOf(ev.Payload["removed_entry_ids"]))
		}
		return evts, err
	})
	if targetErr != "" {
		fail("not_found", targetErr)
		return
	}
	if err != nil {
		fail(domainErrCode(err), domainErrText(err, "只有房主可以踢人"))
		return
	}
	text := fmt.Sprintf("已把「%s」移出房间", ptTruncate(name, 30))
	if removed > 0 {
		text += fmt.Sprintf("，撤下其待播 %d 首", removed)
	}
	if human {
		b.reply(ctx, m.ChatID, text+"。")
	} else {
		b.replyBot(ctx, m, botOK("kick", text))
	}
	b.notifyMutating(ctx, m, roomID, events)
	b.logCmd(m, "kick", "ok")
}
