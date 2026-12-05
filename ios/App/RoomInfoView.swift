import MusicGoKit
import SwiftUI
import UIKit

/// 房间信息：投票、邀请、成员、设置、最近播放。能做什么由服务端的权限决定。
struct RoomInfoView: View {
    let session: RoomSession
    let onLeave: () -> Void

    private enum Confirmation: Identifiable {
        case resetInvite, leave
        case transfer(Member), kick(Member)

        var id: String {
            switch self {
            case .resetInvite: "reset"
            case .leave: "leave"
            case .transfer(let member): "transfer-\(member.id)"
            case .kick(let member): "kick-\(member.id)"
            }
        }
    }

    @Environment(\.dismiss) private var dismiss
    @State private var confirmation: Confirmation?
    @State private var hasCopied = false

    private var isOwner: Bool { session.me.flatMap { session.room?.isOwner($0.id) } ?? false }

    var body: some View {
        NavigationStack {
            List {
                if let room = session.room {
                    votes(room)
                    if let code = room.inviteCode { invite(room, code) }
                    members(room)
                    Section {
                        NavigationLink("房间设置") { RoomSettingsView(session: session, room: room, canEdit: isOwner) }
                        NavigationLink("最近播放") { HistoryView(room: room) }
                    }
                }
                Section {
                    Button("退出房间", role: .destructive) { confirmation = .leave }
                } footer: {
                    Link("源码 · AGPL-3.0", destination: sourceURL).font(.footnote)
                }
            }
            .navigationTitle(session.room?.name ?? "房间")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .confirmationAction) { Button("完成") { dismiss() } }
            }
            .alert(
                confirmation.map(title) ?? "", isPresented: Binding(
                    get: { confirmation != nil }, set: { if !$0 { confirmation = nil } }),
                presenting: confirmation
            ) { item in
                Button("取消", role: .cancel) {}
                Button(action(item), role: .destructive) { confirm(item) }
            } message: {
                Text(message($0))
            }
        }
        .noticeAlert(session)
    }

    private var sourceURL: URL {
        session.room?.sourceUrl.flatMap { URL(string: $0) } ?? URL(string: "https://github.com/luckybot-dev/MusicGo")!
    }

    private func votes(_ room: Room) -> some View {
        Section("切歌投票") {
            LabeledContent("当前这首", value: "\(room.votes.count) / \(room.votes.threshold) 票")
            if !room.votes.voters.isEmpty {
                Text(room.votes.voters.map(room.memberName).joined(separator: "、"))
                    .font(.footnote)
                    .foregroundStyle(.secondary)
            }
        }
    }

    private func invite(_ room: Room, _ code: String) -> some View {
        Section {
            LabeledContent("邀请码") { Text(code).monospaced().textSelection(.enabled) }
            Button(hasCopied ? "已复制" : "复制邀请码", systemImage: hasCopied ? "checkmark" : "doc.on.doc") {
                UIPasteboard.general.string = code
                hasCopied = true
            }
            if isOwner {
                Button("重置邀请码", systemImage: "arrow.clockwise") { confirmation = .resetInvite }
            }
        } header: {
            Text("邀请")
        } footer: {
            Text("房间号：\(room.id)").textSelection(.enabled)
        }
    }

    private func members(_ room: Room) -> some View {
        Section("成员（在线 \(room.online.count) / \(room.members.count)）") {
            ForEach(room.members) { member in
                HStack {
                    VStack(alignment: .leading, spacing: 2) {
                        Text(member.name + (member.id == session.me?.id ? "（我）" : ""))
                        Text(detail(member, isOnline: room.online.contains(member.id)))
                            .font(.footnote)
                            .foregroundStyle(.secondary)
                    }
                    Spacer()
                    if isOwner, member.role != .owner { actions(member) }
                }
            }
        }
    }

    private func detail(_ member: Member, isOnline: Bool) -> String {
        let role =
            switch member.role {
            case .owner: "房主"
            case .admin: "管理员"
            case .member: "成员"
            }
        return [role, member.kind == .agent ? "AI" : nil, isOnline ? "在听" : "离线"].compactMap { $0 }.joined(separator: " · ")
    }

    private func actions(_ member: Member) -> some View {
        Menu("管理\(member.name)", systemImage: "ellipsis.circle") {
            Button(
                member.role == .admin ? "取消管理员" : "设为管理员",
                systemImage: member.role == .admin ? "person.badge.minus" : "person.badge.shield.checkmark"
            ) {
                perform { try await $0.setRole(member.role == .admin ? .member : .admin, of: member.id) }
            }
            Button("转让房主", systemImage: "crown") { confirmation = .transfer(member) }
            Button("移出房间", systemImage: "person.slash", role: .destructive) { confirmation = .kick(member) }
        }
        .labelStyle(.iconOnly)
    }

    // MARK: 确认

    private func title(_ item: Confirmation) -> String {
        switch item {
        case .resetInvite: "重置邀请码？"
        case .leave: "退出房间？"
        case .transfer(let member): "把房主转让给\(member.name)？"
        case .kick(let member): "把\(member.name)移出房间？"
        }
    }

    private func message(_ item: Confirmation) -> String {
        switch item {
        case .resetInvite: "原来的邀请码会失效。"
        case .leave: "只清除本机的登录，再进来要重新粘贴进入链接。"
        case .transfer: "你会变成管理员，自己不能撤销。"
        case .kick: "TA 点的待播歌曲也会一起移除。"
        }
    }

    private func action(_ item: Confirmation) -> String {
        switch item {
        case .resetInvite: "重置"
        case .leave: "退出"
        case .transfer: "转让"
        case .kick: "移出"
        }
    }

    private func confirm(_ item: Confirmation) {
        switch item {
        case .leave: onLeave()
        case .transfer(let member): perform { try await $0.transferOwner(to: member.id) }
        case .kick(let member): perform { try await $0.kick(member.id) }
        case .resetInvite:
            hasCopied = false
            perform { try await $0.resetInvite() }
        }
    }

    private func perform(_ action: @escaping @Sendable (APIClient) async throws -> Void) {
        let client = session.client
        Task { await session.perform { try await action(client) } }
    }
}

private struct RoomSettingsView: View {
    let session: RoomSession
    let canEdit: Bool

    @Environment(\.dismiss) private var dismiss
    @State private var name: String
    @State private var settings: RoomSettings
    @State private var isSaving = false
    private let original: Room

    init(session: RoomSession, room: Room, canEdit: Bool) {
        self.session = session
        self.canEdit = canEdit
        original = room
        _name = State(initialValue: room.name)
        _settings = State(initialValue: room.settings)
    }

    private var trimmedName: String { name.trimmingCharacters(in: .whitespacesAndNewlines) }

    var body: some View {
        Form {
            Section {
                TextField("房间名称", text: $name)
                Picker("播放顺序", selection: $settings.orderMode) {
                    Text("轮流播放").tag(RoomSettings.OrderMode.fair)
                    Text("先点先播").tag(RoomSettings.OrderMode.fifo)
                }
            } footer: {
                Text("轮流播放：大家点的歌穿插着放，不会被一个人占满。")
            }
            Section("切歌") {
                Stepper(
                    "投票达到在线人数的 \(Int((settings.voteRatio * 100).rounded()))%", value: $settings.voteRatio,
                    in: 0.1...1, step: 0.05)
                Stepper(
                    "放完后等 \(settings.autoAdvanceGraceSeconds) 秒再切", value: $settings.autoAdvanceGraceSeconds, in: 0...60)
            }
            Section("每人最多待播") {
                Stepper("成员 \(settings.maxPendingHuman) 首", value: $settings.maxPendingHuman, in: 1...100)
                Stepper("AI \(settings.maxPendingAgent) 首", value: $settings.maxPendingAgent, in: 0...100)
            }
            if !canEdit {
                Text("只有房主能修改。").font(.footnote).foregroundStyle(.secondary)
            }
        }
        .disabled(!canEdit || isSaving)
        .navigationTitle("房间设置")
        .toolbar {
            if canEdit {
                ToolbarItem(placement: .confirmationAction) {
                    Button("保存", action: save)
                        .disabled(
                            isSaving || trimmedName.isEmpty
                                || (trimmedName == original.name && settings == original.settings))
                }
            }
        }
    }

    private func save() {
        isSaving = true
        Task {
            let name = trimmedName
            let settings = settings
            let saved = await session.perform { try await session.client.update(name: name, settings: settings) }
            isSaving = false
            if saved { dismiss() }
        }
    }
}

private struct HistoryView: View {
    let room: Room

    var body: some View {
        List(room.history.prefix(20)) { item in
            TrackRow(track: item.track, detail: room.requester(item.requestedBy, onBehalfOf: item.onBehalfOf))
        }
        .listStyle(.plain)
        .overlay {
            if room.history.isEmpty { ContentUnavailableView("还没有放过歌", systemImage: "clock") }
        }
        .navigationTitle("最近播放")
    }
}
