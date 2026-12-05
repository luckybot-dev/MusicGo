package domain

import "time"

// Join 凭邀请码加入房间。已是成员则幂等返回（不产生事件）。
func (r *Room) Join(a Actor, inviteCode string, now time.Time) (bool, []Event, error) {
	if r.Members[a.UserID] != nil {
		return true, nil, nil
	}
	if inviteCode == "" || inviteCode != r.InviteCode {
		return false, nil, Errf(CodeInviteInvalid, "邀请码无效")
	}
	if strings_Blank(a.Name) {
		return false, nil, Errf(CodeInvalidRequest, "用户名不能为空")
	}
	m := &Member{UserID: a.UserID, Name: a.Name, Kind: a.Kind, Role: RoleMember, JoinedAt: now}
	r.Members[a.UserID] = m
	r.MemberOrder = append(r.MemberOrder, a.UserID)
	return false, []Event{r.emit("member_joined", map[string]any{
		"user_id": a.UserID, "kind": a.Kind, "name": a.Name,
	}, now)}, nil
}

func strings_Blank(s string) bool {
	for _, c := range s {
		if c != ' ' && c != '\t' && c != '\n' && c != '\r' {
			return false
		}
	}
	return true
}

// RenameMember 同步成员显示名（users 表为准）。名字相同或不存在的成员不产生事件。
func (r *Room) RenameMember(userID, name string, now time.Time) []Event {
	m := r.Members[userID]
	if m == nil || m.Name == name {
		return nil
	}
	m.Name = name
	return []Event{r.emit("member_name_changed", map[string]any{
		"user_id": userID, "name": name,
	}, now)}
}

// SetMemberKind 同步成员身份（users 表为准）。身份相同或不存在的成员不产生事件。
func (r *Room) SetMemberKind(userID, kind string, now time.Time) []Event {
	m := r.Members[userID]
	if m == nil || m.Kind == kind {
		return nil
	}
	m.Kind = kind
	return []Event{r.emit("member_kind_changed", map[string]any{
		"user_id": userID, "kind": kind,
	}, now)}
}

// Kick 踢人（owner）。被踢者的 pending 条目一并移出；正在播的条目不受影响。
func (r *Room) Kick(a Actor, targetID string, now time.Time) ([]Event, error) {
	if a.Role != RoleOwner {
		return nil, Errf(CodeForbidden, "只有房主可以踢人")
	}
	if targetID == a.UserID {
		return nil, Errf(CodeInvalidRequest, "不能踢自己；请先转让房间")
	}
	m := r.Members[targetID]
	if m == nil {
		return nil, Errf(CodeNotFound, "该用户不是房间成员")
	}
	delete(r.Members, targetID)
	for i, u := range r.MemberOrder {
		if u == targetID {
			r.MemberOrder = append(r.MemberOrder[:i], r.MemberOrder[i+1:]...)
			break
		}
	}
	// 被踢者的投票不再计入
	delete(r.Votes, targetID)
	delete(r.DJs, targetID)
	removed := []string{}
	q := r.Queue[:0]
	for _, e := range r.Queue {
		if e.RequestedBy == targetID {
			removed = append(removed, e.ID)
			continue
		}
		q = append(q, e)
	}
	r.Queue = q
	return []Event{r.emit("member_kicked", map[string]any{
		"user_id": targetID, "removed_entry_ids": removed,
	}, now)}, nil
}

// SetRole 任免 admin（owner）。
func (r *Room) SetRole(a Actor, targetID, role string, now time.Time) ([]Event, error) {
	if a.Role != RoleOwner {
		return nil, Errf(CodeForbidden, "只有房主可以任免 admin")
	}
	if role != RoleAdmin && role != RoleMember {
		return nil, Errf(CodeInvalidRequest, "role 只能是 admin 或 member")
	}
	if targetID == a.UserID {
		return nil, Errf(CodeInvalidRequest, "不能改变自己的角色；请用转让")
	}
	m := r.Members[targetID]
	if m == nil {
		return nil, Errf(CodeNotFound, "该用户不是房间成员")
	}
	if m.Role == RoleOwner {
		return nil, Errf(CodeInvalidRequest, "不能对房主执行该操作")
	}
	if m.Role == role {
		return nil, nil
	}
	m.Role = role
	return []Event{r.emit("member_role_changed", map[string]any{
		"user_id": targetID, "role": role,
	}, now)}, nil
}

// TransferOwner 转让房主（owner）。原房主降为 admin。
func (r *Room) TransferOwner(a Actor, targetID string, now time.Time) ([]Event, error) {
	if a.Role != RoleOwner {
		return nil, Errf(CodeForbidden, "只有房主可以转让房间")
	}
	if targetID == a.UserID {
		return nil, Errf(CodeInvalidRequest, "房主已是自己")
	}
	m := r.Members[targetID]
	if m == nil {
		return nil, Errf(CodeNotFound, "目标用户不是房间成员")
	}
	old := r.Members[a.UserID]
	m.Role = RoleOwner
	if old != nil {
		old.Role = RoleAdmin
	}
	return []Event{r.emit("owner_transferred", map[string]any{
		"from_user_id": a.UserID, "to_user_id": targetID,
	}, now)}, nil
}

// ResetInvite 重置邀请码（owner）。新码不进事件（避免广播泄露），成员从快照获取。
func (r *Room) ResetInvite(a Actor, now time.Time) (string, []Event, error) {
	if a.Role != RoleOwner {
		return "", nil, Errf(CodeForbidden, "只有房主可以重置邀请码")
	}
	r.InviteCode = NewInviteCode()
	return r.InviteCode, []Event{r.emit("invite_reset", map[string]any{}, now)}, nil
}

// UpdateSettings 修改设置（owner）。
func (r *Room) UpdateSettings(a Actor, patch SettingsPatch, now time.Time) ([]Event, error) {
	if a.Role != RoleOwner {
		return nil, Errf(CodeForbidden, "只有房主可以修改设置")
	}
	ns, err := r.Settings.Apply(patch)
	if err != nil {
		return nil, err
	}
	r.Settings = ns
	r.Name = ns.Name
	return []Event{r.emit("settings_changed", map[string]any{
		"settings": ns,
	}, now)}, nil
}

// Bindings：绑定外部会话（owner/admin），供以后的飞书接入使用。
func (r *Room) AddBinding(a Actor, provider, externalID string, now time.Time) ([]Event, error) {
	if !a.IsAdmin() {
		return nil, Errf(CodeForbidden, "只有 owner/admin 可以绑定外部会话")
	}
	if provider == "" || externalID == "" {
		return nil, Errf(CodeInvalidRequest, "provider 和 external_id 不能为空")
	}
	for _, b := range r.Bindings {
		if b.Provider == provider && b.ExternalID == externalID {
			return nil, nil // 幂等
		}
	}
	r.Bindings = append(r.Bindings, Binding{Provider: provider, ExternalID: externalID})
	return []Event{r.emit("binding_changed", map[string]any{
		"action": "added", "provider": provider, "external_id": externalID,
	}, now)}, nil
}

func (r *Room) RemoveBinding(a Actor, provider, externalID string, now time.Time) ([]Event, error) {
	if !a.IsAdmin() {
		return nil, Errf(CodeForbidden, "只有 owner/admin 可以解绑外部会话")
	}
	for i, b := range r.Bindings {
		if b.Provider == provider && b.ExternalID == externalID {
			r.Bindings = append(r.Bindings[:i], r.Bindings[i+1:]...)
			return []Event{r.emit("binding_changed", map[string]any{
				"action": "removed", "provider": provider, "external_id": externalID,
			}, now)}, nil
		}
	}
	return nil, Errf(CodeNotFound, "该绑定不存在")
}
