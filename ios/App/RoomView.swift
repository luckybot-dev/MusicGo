import MusicGoKit
import SwiftUI

struct RoomView: View {
    let session: RoomSession
    let onLeave: () -> Void

    @State private var artwork = Artwork()
    @State private var isSearching = false
    @State private var isPlayerOpen = false
    @State private var isConfirmingLeave = false
    @Namespace private var transition

    private var current: QueueEntry? { session.endedReason == nil ? session.room?.playback.entry : nil }

    var body: some View {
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
                    queue(room)
                } else {
                    ProgressView("正在连接…")
                }
            }
            .navigationTitle(session.room?.name ?? "MusicGo")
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
            .safeAreaInset(edge: .bottom) {
                if let current {
                    MiniPlayer(session: session, entry: current, artwork: artwork) { isPlayerOpen = true }
                        .matchedTransitionSource(id: "player", in: transition)
                        .padding(.horizontal, 12)
                        .padding(.bottom, 6)
                        .frame(maxWidth: 560)
                }
            }
        }
        .sheet(isPresented: $isSearching) { SearchView(client: session.client) }
        .fullScreenCover(isPresented: $isPlayerOpen) {
            PlayerView(session: session, artwork: artwork)
                .navigationTransition(.zoom(sourceID: "player", in: transition))
        }
        .confirmationDialog("退出后要重新粘贴进入链接", isPresented: $isConfirmingLeave, titleVisibility: .visible) {
            Button("退出", role: .destructive, action: onLeave)
        }
        .noticeAlert(session, isActive: !isPlayerOpen)
        .task { session.start() }
        .task(id: current?.track.cover) { await artwork.load(current?.track.cover) }
    }

    private func queue(_ room: Room) -> some View {
        List {
            Section {
                ForEach(room.queue) { entry in
                    TrackRow(track: entry.track, detail: "\(room.memberName(entry.requestedBy)) 点的")
                }
            } header: {
                HStack {
                    Text("待播 \(room.queue.count) 首")
                    Spacer()
                    Label(
                        session.isLive ? "\(room.online.count) 人在听" : "正在重新连接…",
                        systemImage: session.isLive ? "person.2.fill" : "wifi.exclamationmark")
                }
            }
        }
        .listStyle(.plain)
        .overlay {
            if room.queue.isEmpty {
                ContentUnavailableView(
                    room.playback.entry == nil ? "现在没有在放歌" : "后面还没有歌", systemImage: "music.note.list",
                    description: Text("点右上角的 + 点一首"))
            }
        }
    }
}

struct TrackRow: View {
    let track: Track
    let detail: String

    var body: some View {
        HStack(spacing: 12) {
            CoverView(url: track.cover).frame(width: 48, height: 48)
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

private struct CoverView: View {
    let url: URL?

    var body: some View {
        // 先占住方形，图片再大也只能填满它。
        Color(.systemGray5)
            .overlay {
                AsyncImage(url: url) { image in
                    image.resizable().scaledToFill()
                } placeholder: {
                    Image(systemName: "music.note").foregroundStyle(.secondary)
                }
            }
            .clipShape(.rect(cornerRadius: 7))
            .accessibilityHidden(true)
    }
}
