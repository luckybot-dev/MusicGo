// 布局改写自 AppleMusicStylePlayer 的 RegularNowPlaying.swift、PlayerControls.swift 和 PlayerButtons.swift
// Copyright (c) 2025 Alexey Vorobyov，MIT 许可，全文见本目录的 NOTICE.md。

import MusicGoKit
import SwiftUI

/// 完整的播放页：封面、歌词或队列，下面是控制。
struct PlayerView: View {
    let session: RoomSession
    let artwork: Artwork

    private enum Panel {
        case artwork, lyrics, queue
    }

    @Environment(\.dismiss) private var dismiss
    @State private var panel = Panel.artwork

    var body: some View {
        ZStack {
            ArtworkBackground(colors: artwork.colors).ignoresSafeArea()
            if let room = session.room, let entry = room.playback.entry {
                content(room, entry)
            }
        }
        .foregroundStyle(.white)
        .environment(\.colorScheme, .dark)
        .onChange(of: session.room?.playback.entry == nil) { _, isIdle in
            if isIdle { dismiss() }
        }
        .noticeAlert(session)
    }

    private func content(_ room: Room, _ entry: QueueEntry) -> some View {
        VStack(spacing: 0) {
            Button("收起", systemImage: "chevron.compact.down") { dismiss() }
                .labelStyle(.iconOnly)
                .font(.title.weight(.semibold))
                .foregroundStyle(.white.opacity(0.6))
                .frame(width: 80, height: 36)
                .accessibilityIdentifier("close-player")

            Group {
                switch panel {
                case .artwork:
                    // 暂停时封面缩小。
                    ArtworkImage(image: artwork.image, cornerRadius: 12)
                        .shadow(color: .black.opacity(0.3), radius: 16, y: 10)
                        .scaleEffect(room.playback.status == .playing ? 1 : 0.8)
                        .animation(.smooth, value: room.playback.status)
                        .frame(maxHeight: .infinity)
                case .lyrics:
                    LyricsView(session: session, entryID: entry.id)
                case .queue:
                    queue(room)
                }
            }
            .transition(.opacity)
            .padding(.vertical, 12)

            info(room, entry)
            TimelineView(.periodic(from: .now, by: 0.5)) { _ in
                ElasticSlider(
                    position: session.position, duration: room.playback.durationSec,
                    onSeek: session.canControl && room.playback.durationSec != nil
                        ? { target in Task { await session.seek(to: target) } } : nil)
            }
            .padding(.top, 18)
            buttons(room).padding(.vertical, 14)
            footer
        }
        .padding(.horizontal, 28)
        .padding(.bottom, 12)
        .frame(maxWidth: 560)
    }

    private func info(_ room: Room, _ entry: QueueEntry) -> some View {
        HStack(spacing: 12) {
            if panel != .artwork {
                ArtworkImage(image: artwork.image, cornerRadius: 8).frame(width: 52, height: 52)
            }
            VStack(alignment: .leading, spacing: 3) {
                MarqueeText(entry.track.title)
                    .font(.title3.bold())
                    .accessibilityIdentifier("now-playing-title")
                Text("\(entry.track.artist) · \(room.memberName(entry.requestedBy)) 点的")
                    .lineLimit(1)
                    .foregroundStyle(.white.opacity(0.65))
            }
        }
    }

    private func buttons(_ room: Room) -> some View {
        let isPaused = room.playback.status == .paused
        return HStack {
            Button(
                session.player.isListening ? "本机静音" : "在本机播放",
                systemImage: session.player.isListening ? "speaker.wave.2.fill" : "speaker.slash.fill"
            ) { session.player.isListening.toggle() }
            .font(.title2)
            .frame(maxWidth: .infinity)

            if session.canControl {
                Button(isPaused ? "继续" : "暂停", systemImage: isPaused ? "play.fill" : "pause.fill") {
                    Task { await session.togglePause() }
                }
                .font(.system(size: 42))
                .contentTransition(.symbolEffect(.replace))
                .frame(maxWidth: .infinity)
                .accessibilityIdentifier("toggle-pause")
            }

            Button(session.canSkip ? "切歌" : "投票切歌", systemImage: session.canSkip ? "forward.fill" : "hand.thumbsdown.fill") {
                Task { await session.skip() }
            }
            .font(session.canSkip ? .title : .title2)
            .frame(maxWidth: .infinity)
            .disabled(!session.canSkip && session.hasVoted)
            .accessibilityIdentifier("skip")
        }
        .labelStyle(.iconOnly)
        .buttonStyle(PlayerButtonStyle())
        .frame(height: 68)
    }

    private var footer: some View {
        HStack {
            panelButton(.lyrics, "歌词", "quote.bubble")
            Text(session.player.state.text)
                .font(.caption)
                .foregroundStyle(.white.opacity(0.65))
                .multilineTextAlignment(.center)
                .frame(maxWidth: .infinity)
                .accessibilityIdentifier("player-state")
            panelButton(.queue, "待播", "list.bullet")
        }
    }

    private func panelButton(_ target: Panel, _ title: String, _ icon: String) -> some View {
        Button(title, systemImage: icon) {
            withAnimation(.smooth(duration: 0.35)) { panel = panel == target ? .artwork : target }
        }
        .labelStyle(.iconOnly)
        .font(.title3)
        .frame(width: 44, height: 44)
        .background(.white.opacity(panel == target ? 0.25 : 0), in: .circle)
        .accessibilityAddTraits(panel == target ? .isSelected : [])
        .accessibilityIdentifier(target == .lyrics ? "show-lyrics" : "show-queue")
    }

    private func queue(_ room: Room) -> some View {
        ScrollView {
            LazyVStack(alignment: .leading, spacing: 14) {
                Text("待播 \(room.queue.count) 首").font(.headline)
                ForEach(room.queue) { entry in
                    TrackRow(track: entry.track, detail: "\(room.memberName(entry.requestedBy)) 点的")
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
        }
        .scrollIndicators(.hidden)
    }
}

/// 按下时缩小，并亮起一圈底色。
private struct PlayerButtonStyle: ButtonStyle {
    @Environment(\.isEnabled) private var isEnabled

    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .frame(width: 68, height: 68)
            .background(.white.opacity(configuration.isPressed ? 0.2 : 0), in: .circle)
            .contentShape(.circle)
            .scaleEffect(configuration.isPressed ? 0.85 : 1)
            .opacity(isEnabled ? 1 : 0.4)
            .animation(.smooth(duration: 0.2), value: configuration.isPressed)
    }
}

extension View {
    /// 一次性提示。播放页盖在房间页上面，两边都要能弹。
    func noticeAlert(_ session: RoomSession, isActive: Bool = true) -> some View {
        alert(
            session.notice ?? "",
            isPresented: Binding(
                get: { isActive && session.notice != nil },
                set: { if !$0 { session.notice = nil } })
        ) {
            Button("好") {}
        }
    }
}
