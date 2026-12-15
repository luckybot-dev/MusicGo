import MusicGoKit
import SwiftUI

struct RoomView: View {
    let session: RoomSession
    let onLeave: () -> Void

    @Environment(\.scenePhase) private var scenePhase
    @State private var isSearching = false
    @State private var isPlayerOpen = false
    @State private var isShowingInfo = false
    @State private var isShowingLibrary = false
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
                    Button("房间", systemImage: "person.2") { isShowingInfo = true }
                        .accessibilityIdentifier("open-room-info")
                }
                ToolbarItem(placement: .topBarTrailing) {
                    Button("我的收藏", systemImage: "heart") { isShowingLibrary = true }
                        .disabled(session.room == nil || session.endedReason != nil)
                        .accessibilityIdentifier("open-library")
                }
                ToolbarItem(placement: .topBarTrailing) {
                    Button("点歌", systemImage: "plus") { isSearching = true }
                        .disabled(session.room == nil || session.endedReason != nil)
                        .accessibilityIdentifier("open-search")
                }
            }
            .safeAreaInset(edge: .bottom) {
                if let current {
                    MiniPlayer(session: session, entry: current) { isPlayerOpen = true }
                        .matchedTransitionSource(id: "player", in: transition)
                        .padding(.horizontal, 12)
                        .padding(.bottom, 6)
                        .frame(maxWidth: 560)
                }
            }
        }
        .sheet(isPresented: $isSearching) { SearchView(session: session) }
        .sheet(isPresented: $isShowingInfo) { RoomInfoView(session: session, onLeave: onLeave) }
        .sheet(isPresented: $isShowingLibrary) { LibraryView(session: session) }
        .fullScreenCover(isPresented: $isPlayerOpen) {
            PlayerView(session: session)
                .navigationTransition(.zoom(sourceID: "player", in: transition))
        }
        .noticeAlert(session, isActive: !isPlayerOpen && !isShowingInfo && !isSearching && !isShowingLibrary)
        .toast(session)
        .task { session.start() }
        .onChange(of: scenePhase) { _, phase in
            if phase == .active { session.wake() }
        }
    }

    private func queue(_ room: Room) -> some View {
        List {
            Section {
                QueueRows(session: session, room: room)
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
