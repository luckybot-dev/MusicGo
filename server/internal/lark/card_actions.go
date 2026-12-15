package lark

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	"github.com/luckybot-dev/MusicGo/server/internal/filter"
	"github.com/luckybot-dev/MusicGo/server/internal/lyrics"
	"github.com/luckybot-dev/MusicGo/server/internal/server"
	"github.com/luckybot-dev/MusicGo/server/internal/store"
)

// 控制卡接线：真人空 @ 出卡、回调路由。
// 渲染是纯函数（control_card.go 的 BuildControlCard）；本文件负责：
//   - 真人空 @ /「正在播放」→ 发控制卡并记为活跃卡；未绑定群发引导卡
//   - 卡片回调路由，以及回调后 Syncer 签名同步（防重复 PATCH）
//
// 控制卡全群共享，不放个人内容：搜索结果另发仅搜索者可见的卡片（sendSearchCard）。

// ===== 真人空 @ /「正在播放」：发控制卡 =====

// cmdControlCard 真人空 @ 或「正在播放」：已绑定发控制卡并记为活跃卡；未绑定发引导卡。
func (b *Bot) cmdControlCard(ctx context.Context, m GroupMessage, roomID string) {
	if roomID == "" {
		if _, err := b.client.SendCard(ctx, m.ChatID, buildUnboundCard()); err != nil {
			b.log.Error("send unbound card", "chat", chatIDSafe(m.ChatID), "err", err)
			b.reply(ctx, m.ChatID, "本群还没有绑定点歌房间，请房主在本群发送「绑定 绑定码」。")
		}
		b.logCmd(m, "控制卡", "unbound")
		return
	}
	user := b.resolveMember(ctx, m.ChatID, roomID, m.OpenID, isHuman(m.SenderType), true)
	if user == nil {
		b.reply(ctx, m.ChatID, "身份创建失败，请稍后再试。")
		return
	}
	if err := b.sendControlCard(ctx, m.ChatID, roomID); err != nil {
		if errors.Is(err, errRoomNotFound) {
			b.reply(ctx, m.ChatID, "房间不存在或已解绑。")
		} else {
			b.reply(ctx, m.ChatID, "卡片发送失败，请稍后再试。")
		}
		b.logCmd(m, "控制卡", "failed")
		return
	}
	b.logCmd(m, "控制卡", "ok")
}

// sendControlCard 发一张新的控制卡并记为该群的活跃卡片，之后的更新都写到它上面。
func (b *Bot) sendControlCard(ctx context.Context, chatID, roomID string) error {
	defer b.syncer.lockChat(chatID)()
	card, sig, err := b.buildControlCardFor(ctx, chatID, roomID)
	if err != nil {
		return err
	}
	msgID, err := b.client.SendCard(withPreSanitized(ctx), chatID, card)
	if err != nil {
		b.log.Error("send control card", "chat", chatIDSafe(chatID), "err", err)
		return err
	}
	if err := b.st.UpdateLarkCardMessage(context.Background(), chatID, msgID); err != nil {
		b.log.Error("record card message", "err", err)
		return nil // 卡片已经发出，只是之后不会自动更新
	}
	b.syncer.RecordCardSync(chatID, roomID, sig)
	return nil
}

// buildUnboundCard 未绑定群的引导卡（设计稿 1.1.B 文案）。
func buildUnboundCard() map[string]any {
	return map[string]any{
		"schema": "2.0",
		"config": map[string]any{"update_multi": true},
		"header": map[string]any{
			"title":    map[string]any{"tag": "plain_text", "content": "MusicGo 尚未绑定点歌房间"},
			"template": "grey",
		},
		"body": map[string]any{"elements": []any{
			map[string]any{"tag": "markdown", "content": strings.Join([]string{
				"当前飞书群还没有绑定 MusicGo 点歌房间。请由**房主**完成绑定：",
				"1. 在网页大屏或服务器上生成绑定码（10 分钟内有效）：`musicgo room bind-code --room <房间ID>`",
				"2. 在本群发送：@MusicGo 绑定 绑定码",
				"",
				"绑定完成后，@我 即可打开点歌控制卡。",
			}, "\n")},
			map[string]any{
				"tag":       "markdown",
				"text_size": "notation",
				"content":   "<font color='grey'>仅房间房主可绑定；绑定后群成员即可点歌与投票切歌</font>",
			},
		}},
	}
}

// buildControlCardFor 供 Syncer 按群渲染，返回卡与内容签名。
func (b *Bot) buildControlCardFor(ctx context.Context, chatID, roomID string) (map[string]any, string, error) {
	reply := b.buildControlReply(ctx, chatID, roomID)
	if reply.Card == nil {
		return nil, "", errRoomNotFound
	}
	return reply.Card, reply.sig, nil
}

// buildControlReply 构建当前房间的控制卡。
func (b *Bot) buildControlReply(ctx context.Context, chatID, roomID string) CardReply {
	var snap *server.Snapshot
	err := b.rt.Read(roomID, func(r *domain.Room, live server.Live) {
		s := server.BuildSnapshot(r, live, b.clock.Now(), false)
		snap = &s
	})
	if err != nil || snap == nil {
		return toastErr("房间不存在或已解绑")
	}
	imgKey := ""
	if snap.Playback.Entry != nil {
		imgKey = b.cachedCover(ctx, snap.Playback.Entry)
		if imgKey == "" && snap.Playback.Entry.Track.CoverURL != "" {
			coverURL := snap.Playback.Entry.Track.CoverURL
			go func() {
				if b.prefetchCover(coverURL) {
					b.syncer.Kick(roomID) // 把封面补到卡片上
				}
			}()
		}
	}
	data := ControlCardData{
		Snapshot:       sanitizeSnapshotForLark(ctx, b.checker(), *snap),
		ImgKey:         imgKey,
		Now:            b.clock.Now(),
		SearchDisabled: !b.cfg.SearchEnabled,
	}
	return CardReply{Card: BuildControlCard(data), sig: cardSignature(data)}
}

// refreshReply 返回提示和最新的控制卡，随回调应答立即刷新被点的那张卡。
func (b *Bot) refreshReply(ctx context.Context, a CardActionInput, roomID, toastText, toastType string) CardReply {
	reply := b.buildControlReply(ctx, a.ChatID, roomID)
	reply.Toast = Toast{Type: toastType, Content: toastText}
	return reply
}

// replyDelivered 在应答送出后调用：被点的是活跃卡片时，它已经是最新内容。
func (b *Bot) replyDelivered(a CardActionInput, reply CardReply) {
	if reply.Card == nil || a.MessageID == "" {
		return
	}
	chat, err := b.st.GetLarkChat(b.baseCtx, a.ChatID)
	if err == nil && chat != nil && chat.CardMessageID == a.MessageID {
		b.syncer.RecordCardSync(a.ChatID, chat.RoomID, reply.sig)
		// 生成应答之后房间可能又变了，而那次更新也许已经先写到卡片上、又被这个应答
		// 盖掉。再核对一次；没变就不会发出更新。
		b.syncer.Kick(chat.RoomID)
	}
}

// replyLate 处理没赶上应答时限的结果：应答里只说了“正在处理”，这里给出下文。
// 成功的操作有群通知；卡片内容由同步器补上；其余的 @ 点击者说明。
func (b *Bot) replyLate(a CardActionInput, reply CardReply) {
	ctx, cancel := context.WithTimeout(b.baseCtx, 10*time.Second)
	defer cancel()
	if reply.Card != nil {
		if chat, err := b.st.GetLarkChat(ctx, a.ChatID); err == nil && chat != nil {
			b.syncer.Kick(chat.RoomID)
		}
	}
	text := reply.Toast.Content
	switch {
	case reply.Toast.Type == "error" || reply.Toast.Type == "warning":
		text = "操作未完成：" + text
	case reply.Toast.Type == "info" && reply.Card == nil:
	default:
		return
	}
	if err := b.client.SendTextWithMention(ctx, a.ChatID, atEscape(text), a.OpenID); err != nil {
		b.log.Error("late card reply", "chat", chatIDSafe(a.ChatID), "err", err)
	}
}

// ===== 卡片回调路由 =====

// cardActionName：value.action 优先，表单按钮名兜底（btn_form_play）。
func cardActionName(a CardActionInput) string {
	if v, ok := a.Value["action"].(string); ok && v != "" {
		return v
	}
	if a.ActionName == "btn_form_play" {
		return ControlActionPlayForm // 表单提交以按钮 name 识别
	}
	return a.ActionName
}

func stringFormValue(fv map[string]any, key string) string {
	if fv == nil {
		return ""
	}
	if v, ok := fv[key].(string); ok {
		return v
	}
	return ""
}

func toastSuccess(s string) CardReply { return CardReply{Toast: Toast{Type: "success", Content: s}} }

// findMyLatestPending 找点击者队尾最近一条待播；minePlaying 表示正在播的是本人点的。
func (b *Bot) findMyLatestPending(roomID, userID string) (entryID, title string, minePlaying bool) {
	_ = b.rt.Read(roomID, func(r *domain.Room, _ server.Live) {
		for i := len(r.Queue) - 1; i >= 0; i-- {
			if r.Queue[i].RequestedBy == userID {
				entryID = r.Queue[i].ID
				title = r.Queue[i].Track.Title
				break
			}
		}
		if r.Current != nil && r.Current.RequestedBy == userID {
			minePlaying = true
			if title == "" {
				title = r.Current.Track.Title
			}
		}
	})
	return
}

// ===== 领域操作包装（卡片路径复用） =====

func (b *Bot) enqueueForNotify(roomID string, user *store.User, track domain.Track) ([]domain.Event, error) {
	var events []domain.Event
	err := b.rt.Mutate(roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
		_, evts, err := r.Enqueue(r.Actor(user.ID), track, "", b.clock.Now())
		events = evts
		return evts, err
	})
	return events, err
}

func (b *Bot) retractAs(roomID string, user *store.User, entryID string) ([]domain.Event, error) {
	var events []domain.Event
	err := b.rt.Mutate(roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
		evts, err := r.Retract(r.Actor(user.ID), entryID, b.clock.Now())
		events = evts
		return evts, err
	})
	return events, err
}

func (b *Bot) skipAs(roomID string, user *store.User, entryID string) ([]domain.Event, error) {
	var events []domain.Event
	err := b.rt.Mutate(roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
		evts, err := r.Skip(r.Actor(user.ID), entryID, b.clock.Now())
		events = evts
		return evts, err
	})
	return events, err
}

func (b *Bot) pauseResumeAs(roomID string, user *store.User, pause bool) error {
	err := b.rt.Mutate(roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
		if pause {
			return r.Pause(r.Actor(user.ID), b.clock.Now())
		}
		return r.Resume(r.Actor(user.ID), b.clock.Now())
	})
	return err
}

// ===== OnCardAction =====

// OnCardAction 处理卡片回调（按钮与表单）。权限一律以回调 operator 解析的用户交
// domain 裁决；共享卡内容与点击者无关（ControlCardData.Operator 不参与渲染）。
// 变更成功后的群通知由 notifier 统一广播（卡片点击者所在群同样收到）。
func (b *Bot) OnCardAction(ctx context.Context, a CardActionInput) (reply CardReply) {
	start := time.Now()
	defer func() {
		reply = sanitizeCardReply(ctx, b.checker(), reply)
		// 卡片点击日志（群截断、动作、结果码、耗时；不含链接/关键词/令牌/完整 open_id）
		b.log.Info("card action",
			"chat", chatIDSafe(a.ChatID),
			"action", b.safeCardActionLog(ctx, a),
			"result_code", replyResultCode(reply),
			"elapsed_ms", time.Since(start).Milliseconds(),
		)
	}()
	// 去重：优先 EventID；缺失回退组合键（含 form 值，防连击重复提交）
	eventKey := "card:" + a.EventID
	if a.EventID == "" {
		val, _ := json.Marshal(a.Value)
		fv, _ := json.Marshal(a.FormValue)
		eventKey = "cardc:" + a.ChatID + "|" + a.OpenID + "|" + string(val) + "|" + string(fv)
	}
	if !b.claimEvent(ctx, eventKey) {
		return toastInfo("已处理")
	}

	if a.Value == nil {
		a.Value = map[string]any{}
	}
	action := cardActionName(a)
	roomID, _ := a.Value["room_id"].(string)
	entryID, _ := a.Value["entry_id"].(string)
	srcName, _ := a.Value["source"].(string)
	sourceID, _ := a.Value["source_id"].(string)

	bound, _ := b.st.GetLarkChat(ctx, a.ChatID)
	if bound == nil {
		return toastErr("当前群未绑定有效的点歌房间")
	}
	if roomID == "" {
		roomID = bound.RoomID // 表单回调可能不带 room_id，按群绑定反查
	}
	if roomID != bound.RoomID {
		return toastErr("当前群未绑定有效的点歌房间")
	}

	b.correctKind(ctx, a.ChatID, a.OpenID, false)

	switch action {

	case ControlActionVoteSkip:
		user := b.resolveMember(ctx, a.ChatID, roomID, a.OpenID, true, true)
		if user == nil {
			return toastErr("身份创建失败，请稍后再试")
		}
		if b.currentEntryID(roomID) == "" {
			return toastWarn("当前没有正在播放的歌曲") // 空房准确提示
		}
		if entryID == "" {
			entryID = b.currentEntryID(roomID)
		}
		var events []domain.Event
		res, err := b.voteSkip(roomID, user, entryID, &events)
		if err != nil {
			var de *domain.Error
			if errors.As(err, &de) && de.Code == domain.CodeStaleEntry {
				// #7：卡片已过期 → 刷新卡（不再撒"已刷新"却无 card）
				return b.refreshReply(ctx, a, roomID, "当前歌曲已切换，卡片已刷新", "warning")
			}
			return voteSkipToastErr(err)
		}
		if res.Skipped {
			b.notifier.Ensure(roomID)
			return toastSuccess("投票已达门槛，正在切歌")
		}
		if res.Counted {
			return toastInfo(fmt.Sprintf("已投票（当前 %d/%d）", res.Count, res.Threshold))
		}
		return toastInfo(fmt.Sprintf("你已投过票（当前 %d/%d）", res.Count, res.Threshold))

	case ControlActionSkip:
		user := b.resolveMember(ctx, a.ChatID, roomID, a.OpenID, true, true)
		if user == nil {
			return toastErr("身份创建失败，请稍后再试")
		}
		if entryID == "" {
			entryID = b.currentEntryID(roomID)
		}
		if _, err := b.skipAs(roomID, user, entryID); err != nil {
			var de *domain.Error
			if errors.As(err, &de) {
				switch de.Code {
				case domain.CodeForbidden:
					return toastWarn("只有房主、管理员或点歌人可以切歌，其他人请用投票切歌")
				case domain.CodeStaleEntry:
					return b.refreshReply(ctx, a, roomID, "歌曲已切换，卡片已刷新", "warning")
				}
			}
			return toastErr("操作失败，请稍后再试")
		}
		b.notifier.Ensure(roomID)
		return b.refreshReply(ctx, a, roomID, "已切歌", "success")

	case ControlActionPause, ControlActionResume:
		user := b.resolveMember(ctx, a.ChatID, roomID, a.OpenID, true, true)
		if user == nil {
			return toastErr("身份创建失败，请稍后再试")
		}
		if err := b.pauseResumeAs(roomID, user, action == ControlActionPause); err != nil {
			var de *domain.Error
			if errors.As(err, &de) {
				switch de.Code {
				case domain.CodeForbidden:
					return toastWarn("只有房主或管理员可以暂停或继续播放")
				case domain.CodeInvalidRequest:
					return toastWarn("当前没有正在播放的歌曲")
				}
			}
			return toastErr("操作失败，请稍后再试")
		}
		b.notifier.Ensure(roomID)
		if action == ControlActionPause {
			return toastSuccess("已暂停播放")
		}
		return toastSuccess("已继续播放")

	case ControlActionEnqueueTrack:
		// 搜索关闭时旧搜索卡片上的点歌按钮统一提示未开启、不执行（整条路径不存在）
		if !b.cfg.SearchEnabled {
			return toastWarn("群里没有开启搜索，请直接发歌曲链接，或用大屏搜索")
		}
		user := b.resolveMember(ctx, a.ChatID, roomID, a.OpenID, true, true)
		if user == nil {
			return toastErr("身份创建失败，请稍后再试")
		}
		src, ok := b.reg.ByName(srcName)
		if !ok {
			return toastErr("音源不存在")
		}
		track, err := src.ResolveID(ctx, sourceID)
		if err != nil {
			if domainErrCode(err) == filter.CodeContentBlocked {
				return toastWarn(filter.BlockedMessage)
			}
			return toastWarn("该曲目不支持内嵌播放或已失效")
		}
		if b.checker().Check(ctx, "card_enqueue", track.Title, track.Artist) {
			return toastWarn(filter.BlockedMessage)
		}
		if _, err := b.enqueueForNotify(roomID, user, track); err != nil {
			return cardEnqueueToast(err, b.safeExternal(ctx, track.Title))
		}
		b.notifier.Ensure(roomID)
		// 只给提示、不换卡片：搜索结果留着，还能接着点。
		return toastSuccess("已加入「" + ptTruncate(b.safeExternal(ctx, track.Title), 30) + "」")

	case ControlActionPlayForm:
		query := strings.TrimSpace(stringFormValue(a.FormValue, "query"))
		if query == "" {
			return toastWarn("请输入歌名关键词，或粘贴歌曲链接")
		}
		user := b.resolveMember(ctx, a.ChatID, roomID, a.OpenID, true, true)
		if user == nil {
			return toastErr("身份创建失败，请稍后再试")
		}
		// 纯数字且本人有未过期编号列表 → 视为选择
		if n, err := strconv.Atoi(query); err == nil && n >= 1 {
			if sel := b.validSelection(a.ChatID, a.OpenID); sel != nil && n <= len(sel.tracks) {
				track := sel.tracks[n-1]
				if b.checker().Check(ctx, "card_pick", track.Title, track.Artist) {
					return toastWarn(filter.BlockedMessage)
				}
				if _, err := b.enqueueForNotify(roomID, user, track); err != nil {
					return cardEnqueueToast(err, b.safeExternal(ctx, track.Title))
				}
				b.notifier.Ensure(roomID)
				return b.refreshReply(ctx, a, roomID, "已加入「"+ptTruncate(b.safeExternal(ctx, track.Title), 30)+"」", "success")
			}
		}
		if isURL(query) {
			urlSrc, ok := b.reg.ForURL(query)
			if !ok {
				return toastWarn("没有音源能识别该链接")
			}
			track, err := urlSrc.Resolve(ctx, query)
			if err != nil {
				if domainErrCode(err) == filter.CodeContentBlocked {
					return toastWarn(filter.BlockedMessage)
				}
				return toastWarn("链接解析失败：曲目不支持内嵌或已失效")
			}
			if b.checker().Check(ctx, "card_enqueue", track.Title, track.Artist) {
				return toastWarn(filter.BlockedMessage)
			}
			if _, err := b.enqueueForNotify(roomID, user, track); err != nil {
				return cardEnqueueToast(err, b.safeExternal(ctx, track.Title))
			}
			b.notifier.Ensure(roomID)
			return b.refreshReply(ctx, a, roomID, "已加入「"+ptTruncate(b.safeExternal(ctx, track.Title), 30)+"」", "success")
		}
		// 关键词：搜索关闭时表单只收链接（整条搜索路径不存在）
		if !b.cfg.SearchEnabled {
			return toastWarn("群里没有开启搜索，请直接发歌曲链接，或用大屏搜索")
		}
		// 搜索（限流 + 音源回落），结果发给搜索者本人
		if ok, retry := b.lim.Allow(user.ID); !ok {
			return toastWarn(fmt.Sprintf("搜索太频繁，请 %d 秒后再试", retry))
		}
		tracks, err := b.search(ctx, query)
		if err != nil {
			b.logCmd(GroupMessage{ChatID: a.ChatID}, "表单搜索", domainErrCode(err))
			if domainErrCode(err) == filter.CodeContentBlocked {
				return toastWarn(filter.BlockedMessage)
			}
			return toastWarn("搜索暂时出错，请稍后再试")
		}
		if len(tracks) == 0 {
			return toastWarn("未找到相关曲目，换个关键词试试")
		}
		b.saveSelection(a.ChatID, a.OpenID, roomID, query, tracks)
		if err := b.sendSearchCard(ctx, a.ChatID, a.OpenID, roomID, query, tracks); err != nil {
			return toastErr("搜索结果发送失败，请稍后再试")
		}
		return b.refreshReply(ctx, a, roomID,
			fmt.Sprintf("找到 %d 首，结果已发到群里（仅你可见）", len(tracks)), "info")

	case ControlActionRetractMine:
		user := b.resolveMember(ctx, a.ChatID, roomID, a.OpenID, true, true)
		if user == nil {
			return toastErr("身份创建失败，请稍后再试")
		}
		entryID, title, minePlaying := b.findMyLatestPending(roomID, user.ID)
		safeTitle := b.safeExternal(ctx, title)
		if entryID == "" {
			if minePlaying {
				return toastWarn("你点的《" + ptTruncate(safeTitle, 30) + "》正在播放，不能撤回，请用「切歌」")
			}
			return toastInfo("你当前没有待播的歌曲")
		}
		if _, err := b.retractAs(roomID, user, entryID); err != nil {
			return toastErr("撤回失败，请稍后再试")
		}
		b.notifier.Ensure(roomID)
		return b.refreshReply(ctx, a, roomID, "已撤回《"+ptTruncate(safeTitle, 30)+"》", "success")

	case ControlActionFavoriteCurrent:
		user := b.resolveMember(ctx, a.ChatID, roomID, a.OpenID, true, true)
		if user == nil {
			return toastErr("身份创建失败，请稍后再试")
		}
		added, title, errCode := b.favoriteRoomEntry(ctx, roomID, entryID, user)
		switch errCode {
		case "idle":
			return toastWarn("当前没有正在播放的歌曲")
		case "not_found":
			return toastWarn("未找到对应的歌曲记录")
		case "blocked":
			return toastWarn(filter.BlockedMessage)
		case "limit":
			return toastWarn("你的收藏曲目已达上限")
		case "err":
			return toastErr("收藏失败，请稍后再试")
		}
		safeTitle := ptTruncate(b.safeExternal(ctx, title), 30)
		if added {
			return toastSuccess("已收藏《" + safeTitle + "》")
		}
		return toastInfo("《" + safeTitle + "》已在你的收藏中")

	case ControlActionRefresh, ControlActionCloseSearch:
		return b.refreshReply(ctx, a, roomID, "已刷新", "info")

	case ControlActionOpenScreen:
		m := GroupMessage{ChatID: a.ChatID, OpenID: a.OpenID, SenderType: "user"}
		ok, msg := b.openScreen(ctx, m, roomID)
		if !ok {
			return toastErr(msg)
		}
		return toastSuccess(msg)

	default:
		return toastWarn("未知操作")
	}
}

// voteSkipToastErr / cardEnqueueToast：卡片回调错误按 domain 错误码给 toast。
func voteSkipToastErr(err error) CardReply {
	var de *domain.Error
	if errors.As(err, &de) {
		switch de.Code {
		case domain.CodeStaleEntry:
			return toastWarn("当前歌曲已切换，卡片已刷新")
		case domain.CodeForbidden:
			return toastWarn("你不是该房间的成员")
		case domain.CodeInvalidRequest:
			return toastWarn("当前没有正在播放的歌曲")
		}
	}
	return toastErr("投票失败，请稍后再试")
}

func cardEnqueueToast(err error, title string) CardReply {
	var de *domain.Error
	if errors.As(err, &de) {
		switch de.Code {
		case domain.CodeContentBlocked:
			return toastWarn(filter.BlockedMessage)
		case domain.CodeDuplicateTrack:
			return toastWarn("《" + ptTruncate(title, 60) + "》已在队列中，无需重复点歌")
		case domain.CodeQueueLimitExceeded:
			if limit, ok := de.Details["limit"].(int); ok {
				return toastWarn(fmt.Sprintf("你的待播歌曲已达上限（%d 首），请稍后再点", limit))
			}
			return toastWarn("你的待播歌曲已达上限，请稍后再点")
		case domain.CodeForbidden:
			return toastWarn("你不是该房间的成员，无法点歌")
		case domain.CodeStaleEntry:
			return toastWarn("当前歌曲已切换，请重试")
		case domain.CodeInvalidRequest:
			return toastErr("该曲目不支持内嵌播放或时长超出限制")
		}
	}
	return toastErr("点歌失败，请稍后再试")
}

// replyResultCode：卡片回调的结果码（toast type + 稳定码；不含正文细节）。
func replyResultCode(r CardReply) string {
	code := r.Toast.Type
	if code == "" {
		code = "none"
	}
	return code
}

// displayNameOf 返回成员显示名与类型（快照成员表；找不到时回退 userID）。
func displayNameOf(snap server.Snapshot, userID string) (string, string) {
	for _, m := range snap.Members {
		if m.UserID == userID {
			return m.Name, m.Kind
		}
	}
	return userID, ""
}

// joinLines 逐行拼接（机器人/真人纯文本回复用）。
func joinLines(lines []string) string {
	return strings.Join(lines, "\n")
}

func (b *Bot) favoriteRoomEntry(ctx context.Context, roomID, entryID string, user *store.User) (added bool, title string, errCode string) {
	var in store.PlaylistItemInput
	var found bool
	var idle bool
	err := b.rt.Read(roomID, func(r *domain.Room, _ server.Live) {
		in.RoomID = r.ID
		in.RoomName = r.Name
		targetID := entryID
		if targetID == "" {
			if r.Current == nil {
				idle = true
				return
			}
			targetID = r.Current.ID
		}
		if r.Current != nil && r.Current.ID == targetID {
			found = true
			in.Track = r.Current.Track
			in.RequestedByName = r.Current.OnBehalfOf
			if in.RequestedByName == "" {
				in.RequestedByName, _ = r.Current.RequestedBy, ""
				if m := r.Member(r.Current.RequestedBy); m != nil && m.Name != "" {
					in.RequestedByName = m.Name
				}
			}
			return
		}
		for _, h := range r.History {
			if h.EntryID == targetID {
				found = true
				in.Track = h.Track
				in.RequestedByName = h.OnBehalfOf
				if in.RequestedByName == "" {
					in.RequestedByName = h.RequestedBy
					if m := r.Member(h.RequestedBy); m != nil && m.Name != "" {
						in.RequestedByName = m.Name
					}
				}
				return
			}
		}
	})
	if err != nil {
		return false, "", "err"
	}
	if idle {
		return false, "", "idle"
	}
	if !found {
		return false, "", "not_found"
	}
	if b.checker().Check(ctx, "card_favorite", in.Track.Title, in.Track.Artist) {
		return false, "", "blocked"
	}
	in.CleanQuery = lyrics.BuildCleanQuery(in.Track.Title, in.Track.Artist)
	in.RoomName = filter.SanitizeText(ctx, b.checker(), "room_name", in.RoomName)
	in.RequestedByName = filter.SanitizeText(ctx, b.checker(), "requester", in.RequestedByName)
	added, _, err = b.st.AddFavorite(ctx, user.ID, in, b.clock.Now())
	if err != nil {
		if errors.Is(err, store.ErrPlaylistItemsLimitExceeded) {
			return false, "", "limit"
		}
		return false, "", "err"
	}
	return added, in.Track.Title, ""
}
