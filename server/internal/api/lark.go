package api

import (
	"net/http"
	"time"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	"github.com/luckybot-dev/MusicGo/server/internal/server"
	"github.com/luckybot-dev/MusicGo/server/internal/store"
)

// larkBindCodeTTL 绑定码有效期（群主生成后 10 分钟内到群里 @机器人 绑定 <码>）。
const larkBindCodeTTL = 10 * time.Minute

// handleLarkBindCode 生成一次性飞书绑定码（仅 owner；代码原文只回一次，库里只存哈希）。
func (a *App) handleLarkBindCode(w http.ResponseWriter, r *http.Request, u *store.User) {
	isOwner := false
	err := a.rt.Read(roomID(r), func(rd *domain.Room, _ server.Live) {
		if m := rd.Member(u.ID); m != nil && m.Role == domain.RoleOwner {
			isOwner = true
		}
	})
	if err != nil {
		writeDomainError(w, err)
		return
	}
	if !isOwner {
		writeError(w, "forbidden", "只有房主可以生成飞书绑定码", nil)
		return
	}
	code := domain.NewInviteCode() // 高熵易读字母数字
	expires := a.clock.Now().Add(larkBindCodeTTL)
	if err := a.st.CreateBindCode(r.Context(), domain.HashToken(code), roomID(r), u.ID, expires); err != nil {
		writeError(w, "internal", "生成绑定码失败", nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"code":       code,
		"expires_at": expires,
		"usage":      "10 分钟内在飞书群里 @机器人 发送「绑定 " + code + "」",
	})
}
