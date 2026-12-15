import MusicGoKit
import SwiftUI
import UIKit

/// 最近播放：按时间排，或者按一场一场听歌分开。一场可以存成歌单或导出。
struct HistoryView: View {
    let session: RoomSession

    private enum Mode: Hashable {
        case timeline, sessions
    }

    @State private var mode = Mode.timeline
    @State private var sessions: [ListeningSession]?
    @State private var picking: ListeningSession?

    var body: some View {
        List {
            Picker("显示方式", selection: $mode) {
                Text("时间线").tag(Mode.timeline)
                Text("按场次").tag(Mode.sessions)
            }
            .pickerStyle(.segmented)
            .listRowSeparator(.hidden)
            if let room = session.room {
                if mode == .timeline { timeline(room) } else { listening() }
            }
        }
        .listStyle(.plain)
        .overlay {
            if mode == .timeline, session.room?.history.isEmpty != false {
                ContentUnavailableView("还没有放过歌", systemImage: "clock")
            } else if mode == .sessions, sessions?.isEmpty == true {
                ContentUnavailableView("还没有放过歌", systemImage: "clock")
            } else if mode == .sessions, sessions == nil {
                ProgressView("正在按场次整理…")
            }
        }
        .task(id: TaskKey(mode: mode, played: session.room?.history.first?.entryId)) {
            if mode == .sessions { await loadSessions() }
        }
        .refreshable { if mode == .sessions { await loadSessions() } }
        .sheet(item: $picking) { picked in
            SessionPicker(session: session, sessions: sessions ?? [], start: picked)
        }
        .navigationTitle("最近播放")
    }

    private struct TaskKey: Equatable {
        let mode: Mode
        let played: String?
    }

    @ViewBuilder private func timeline(_ room: Room) -> some View {
        ForEach(room.history.prefix(20)) { item in
            TrackRow(track: item.track, detail: room.requester(item.requestedBy, onBehalfOf: item.onBehalfOf)) {
                TrackMenu(
                    session: session, track: item.track, entryID: item.entryId,
                    requester: room.requesterName(item.requestedBy, onBehalfOf: item.onBehalfOf))
            }
        }
    }

    @ViewBuilder private func listening() -> some View {
        ForEach(sessions ?? []) { listened in
            Section {
                ForEach(listened.items) { item in
                    TrackRow(
                        track: item.track,
                        detail: [item.requester, item.setId == nil ? "" : "DJ 段落"].filter { !$0.isEmpty }.joined(separator: " · ")
                    ) {
                        TrackMenu(
                            session: session, track: item.track, entryID: item.entryId, requester: item.requester,
                            cleanQuery: item.cleanQuery)
                    }
                }
            } header: {
                HStack {
                    VStack(alignment: .leading, spacing: 2) {
                        Text(listened.title).font(.headline)
                        Text(listened.summary).font(.caption)
                    }
                    Spacer()
                    Button("存歌单 / 导出", systemImage: "text.badge.plus") { picking = listened }
                        .font(.footnote)
                        .buttonStyle(.bordered)
                        .accessibilityIdentifier("pick-session")
                }
            }
        }
    }

    private func loadSessions() async {
        do {
            sessions = try await session.client.listeningSessions()
        } catch is CancellationError {
        } catch {
            if sessions == nil { sessions = [] }
            session.notice = error.localizedDescription
        }
    }
}

extension ListeningSession {
    /// 「今天 20:10–22:30」「12/3 20:10 起 · 进行中」
    var title: String {
        let calendar = Calendar.current
        let day = calendar.isDateInToday(startedAt) ? "今天" : startedAt.formatted(.dateTime.month(.defaultDigits).day())
        let start = startedAt.formatted(.dateTime.hour(.twoDigits(amPM: .omitted)).minute(.twoDigits))
        let end = endedAt.formatted(.dateTime.hour(.twoDigits(amPM: .omitted)).minute(.twoDigits))
        return ongoing ? "\(day) \(start) 起 · 进行中" : "\(day) \(start)–\(end)"
    }

    var summary: String {
        let sets = djSets?.count ?? 0
        return "共 \(trackCount) 首" + (sets > 0 ? " · 含 \(sets) 个 DJ 段落" : "")
    }
}

/// 从一场里挑歌，存成歌单或导出。可以把更早的一场也并进来。
private struct SessionPicker: View {
    let session: RoomSession
    let sessions: [ListeningSession]

    @Environment(\.dismiss) private var dismiss
    @State private var items: [ListeningSession.Item]
    @State private var chosen: Set<String>
    /// 已经并进来的最早一场在 `sessions` 里的位置。
    @State private var oldest: Int
    @State private var name: String
    @State private var isBusy = false
    @State private var sharedFile: SharedFile?

    init(session: RoomSession, sessions: [ListeningSession], start: ListeningSession) {
        self.session = session
        self.sessions = sessions
        _items = State(initialValue: start.items)
        _chosen = State(initialValue: Set(start.items.map(\.entryId)))
        _oldest = State(initialValue: sessions.firstIndex { $0.id == start.id } ?? 0)
        let roomName = session.room?.name ?? "MusicGo"
        _name = State(initialValue: "\(roomName) · \(start.startedAt.formatted(.dateTime.month(.defaultDigits).day()))")
    }

    private var chosenIDs: [String] { items.map(\.entryId).filter(chosen.contains) }
    private var trimmedName: String { name.trimmingCharacters(in: .whitespaces) }

    var body: some View {
        NavigationStack {
            List {
                Section {
                    TextField("歌单名称", text: $name).accessibilityIdentifier("session-playlist-name")
                } footer: {
                    Text("会存成你的自建歌单，不影响房间。")
                }
                Section {
                    Button("导出 CSV（Spotify 迁移）", systemImage: "square.and.arrow.up") { export(.csv) }
                    Button("复制纯文本", systemImage: "doc.on.doc") { export(.txt) }
                    Button("导出 JSON", systemImage: "curlybraces") { export(.json) }
                    if oldest + 1 < sessions.count {
                        Button("并入上一场", systemImage: "arrow.triangle.merge", action: mergeOlder)
                    }
                }
                .disabled(isBusy || chosen.isEmpty)
                Section("已选 \(chosen.count) / \(items.count) 首") {
                    ForEach(items) { item in
                        let isChosen = chosen.contains(item.entryId)
                        Button {
                            if isChosen { chosen.remove(item.entryId) } else { chosen.insert(item.entryId) }
                        } label: {
                            HStack {
                                Image(systemName: isChosen ? "checkmark.circle.fill" : "circle")
                                    .foregroundStyle(isChosen ? Color.accentColor : .secondary)
                                VStack(alignment: .leading) {
                                    Text(item.track.title).lineLimit(1)
                                    Text([item.track.artist, item.requester].filter { !$0.isEmpty }.joined(separator: " · "))
                                        .font(.footnote)
                                        .foregroundStyle(.secondary)
                                        .lineLimit(1)
                                }
                            }
                        }
                        .tint(.primary)
                        .accessibilityAddTraits(isChosen ? .isSelected : [])
                    }
                }
            }
            .navigationTitle("存歌单 / 导出")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) { Button("取消") { dismiss() } }
                ToolbarItem(placement: .confirmationAction) {
                    Button("存为歌单", action: save)
                        .disabled(isBusy || chosen.isEmpty || trimmedName.isEmpty)
                        .accessibilityIdentifier("save-session-playlist")
                }
            }
            .sheet(item: $sharedFile) { ShareSheet(file: $0).ignoresSafeArea() }
        }
        .noticeAlert(session)
        .toast(session)
    }

    private func mergeOlder() {
        let older = sessions[oldest + 1]
        let known = Set(items.map(\.entryId))
        items = older.items.filter { !known.contains($0.entryId) } + items
        chosen.formUnion(older.items.map(\.entryId))
        oldest += 1
    }

    private func save() {
        let name = String(trimmedName.prefix(60))
        let ids = chosenIDs
        let client = session.client
        isBusy = true
        Task {
            defer { isBusy = false }
            var added = 0
            let saved = await session.perform {
                added = try await client.createPlaylist(name: name, fromHistory: ids).added
            }
            guard saved else { return }
            session.show("已存为歌单「\(name)」，共 \(added) 首")
            session.libraryChanged()
            dismiss()
        }
    }

    private func export(_ format: ExportFormat) {
        let ids = chosenIDs
        let client = session.client
        isBusy = true
        Task {
            defer { isBusy = false }
            var exported: ExportedFile?
            guard await session.perform({ exported = try await client.exportHistory(ids, format: format) }),
                let exported
            else { return }
            if format == .txt {
                UIPasteboard.general.string = exported.text
                session.show("已复制，可以粘贴到网易云或 Soundiiz 导入")
            } else {
                do {
                    sharedFile = try SharedFile(exported)
                } catch {
                    session.notice = error.localizedDescription
                }
            }
        }
    }
}
