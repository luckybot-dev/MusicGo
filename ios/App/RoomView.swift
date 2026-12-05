import MusicGoKit
import SwiftUI

struct RoomView: View {
    let session: RoomSession
    let onLeave: () -> Void

    @State private var isSearching = false
    @State private var isConfirmingLeave = false

    var body: some View {
        @Bindable var session = session
        NavigationStack {
            Group {
                if let reason = session.endedReason {
                    ContentUnavailableView {
                        Label("无法进入房间", systemImage: "person.crop.circle.badge.xmark")
                    } description: {
                        Text(reason)
                    } actions: {
                        Button("换一个链接", action: onLeave)
                    }
                } else if let room = session.room {
                    content(room)
                } else {
                    ProgressView("正在连接…")
                }
            }
            .navigationTitle(session.room?.name ?? "MusicGo")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .topBarLeading) {
                    Button("退出", systemImage: "rectangle.portrait.and.arrow.right") { isConfirmingLeave = true }
                }
                ToolbarItem(placement: .topBarTrailing) {
                    Button("点歌", systemImage: "plus") { isSearching = true }
                        .disabled(session.room == nil || session.endedReason != nil)
                        .accessibilityIdentifier("open-search")
                }
            }
        }
        .sheet(isPresented: $isSearching) { SearchView(client: session.client) }
        .confirmationDialog("退出后要重新粘贴进入链接", isPresented: $isConfirmingLeave, titleVisibility: .visible) {
            Button("退出", role: .destructive, action: onLeave)
        }
        .alert(
            session.notice ?? "",
            isPresented: Binding(get: { session.notice != nil }, set: { if !$0 { session.notice = nil } })
        ) {
            Button("好") {}
        }
        .task { session.start() }
    }

    private func content(_ room: Room) -> some View {
        List {
            Section {
                NowPlayingView(session: session, room: room)
                    .frame(maxWidth: .infinity)
                    .listRowBackground(Color.clear)
                    .listRowSeparator(.hidden)
            } header: {
                Label(
                    session.isLive ? "\(room.online.count) 人在听" : "正在重新连接…",
                    systemImage: session.isLive ? "person.2.fill" : "wifi.exclamationmark")
            }
            Section("待播 \(room.queue.count) 首") {
                if room.queue.isEmpty {
                    Text("还没有待播的歌").foregroundStyle(.secondary)
                }
                ForEach(room.queue) { entry in
                    TrackRow(track: entry.track, detail: "\(room.memberName(entry.requestedBy)) 点的")
                }
            }
        }
    }
}

private struct NowPlayingView: View {
    let session: RoomSession
    let room: Room

    var body: some View {
        if let entry = room.playback.entry {
            VStack(spacing: 16) {
                CoverView(url: entry.track.cover)
                    .frame(width: 240, height: 240)
                    .shadow(color: .black.opacity(0.2), radius: 12, y: 6)
                VStack(spacing: 4) {
                    Text(entry.track.title)
                        .font(.title3.bold())
                        .accessibilityIdentifier("now-playing-title")
                    Text(entry.track.artist).foregroundStyle(.secondary)
                    Text("\(room.memberName(entry.requestedBy)) 点的").font(.footnote).foregroundStyle(.secondary)
                }
                .multilineTextAlignment(.center)
                TimelineView(.periodic(from: .now, by: 0.5)) { _ in progress }
                controls
                Label(playerText, systemImage: playerIcon)
                    .font(.footnote)
                    .foregroundStyle(.secondary)
                    .accessibilityIdentifier("player-state")
            }
            .padding(.vertical, 8)
        } else {
            ContentUnavailableView("现在没有在放歌", systemImage: "music.note", description: Text("点右上角的 + 点一首"))
        }
    }

    private var progress: some View {
        let duration = room.playback.durationSec
        return VStack(spacing: 4) {
            ProgressView(value: duration.map { $0 > 0 ? min(1, session.position / $0) : 0 } ?? 0)
            HStack {
                Text(formatTime(session.position))
                Spacer()
                Text(formatTime(duration))
            }
            .font(.caption.monospacedDigit())
            .foregroundStyle(.secondary)
        }
    }

    private var controls: some View {
        HStack(spacing: 32) {
            Button(
                session.player.isListening ? "本机静音" : "在本机播放",
                systemImage: session.player.isListening ? "speaker.wave.2.fill" : "speaker.slash.fill"
            ) { session.player.isListening.toggle() }
            if session.canControl {
                let paused = room.playback.status == .paused
                Button(paused ? "继续" : "暂停", systemImage: paused ? "play.fill" : "pause.fill") {
                    Task { await session.togglePause() }
                }
                .font(.largeTitle)
                .accessibilityIdentifier("toggle-pause")
            }
            Button(session.canSkip ? "切歌" : "投票切歌", systemImage: session.canSkip ? "forward.fill" : "hand.thumbsdown") {
                Task { await session.skip() }
            }
            .disabled(!session.canSkip && session.hasVoted)
            .accessibilityIdentifier("skip")
        }
        .font(.title2)
        .labelStyle(.iconOnly)
        // 列表行里有多个按钮时，默认样式会让整行一起响应。
        .buttonStyle(.borderless)
    }

    private var playerText: String {
        switch session.player.state {
        case .idle: "没有在播放"
        case .loading: "正在加载…"
        case .playing: "正在本机播放"
        case .paused: "已暂停"
        case .off: "本机已静音"
        case .unsupported: "这首歌暂时不能在 App 里播放，请用网页版收听"
        case .failed(let reason): reason
        }
    }

    private var playerIcon: String {
        switch session.player.state {
        case .playing: "waveform"
        case .unsupported, .failed: "exclamationmark.triangle"
        case .off: "speaker.slash"
        default: "music.note"
        }
    }
}

struct TrackRow: View {
    let track: Track
    let detail: String

    var body: some View {
        HStack(spacing: 12) {
            CoverView(url: track.cover).frame(width: 44, height: 44)
            VStack(alignment: .leading, spacing: 2) {
                Text(track.title).lineLimit(1)
                Text([track.artist, detail].filter { !$0.isEmpty }.joined(separator: " · "))
                    .font(.footnote)
                    .foregroundStyle(.secondary)
                    .lineLimit(1)
            }
        }
    }
}

struct CoverView: View {
    let url: URL?

    var body: some View {
        // 先占住方形，图片再大也只能填满它。
        Color(.secondarySystemFill)
            .overlay {
                AsyncImage(url: url) { image in
                    image.resizable().scaledToFill()
                } placeholder: {
                    Image(systemName: "music.note").foregroundStyle(.secondary)
                }
            }
            .clipShape(.rect(cornerRadius: 8))
            .accessibilityHidden(true)
    }
}
