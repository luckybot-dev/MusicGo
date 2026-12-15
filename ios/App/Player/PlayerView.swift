// 布局改写自 AppleMusicStylePlayer 的 RegularNowPlaying.swift、PlayerControls.swift 和 PlayerButtons.swift
// Copyright (c) 2025 Alexey Vorobyov，MIT 许可，全文见本目录的 NOTICE.md。

import MusicGoKit
import SwiftUI

/// 完整的播放页：封面、歌词或队列，下面是控制。
struct PlayerView: View {
    let session: RoomSession

    private enum Panel {
        case artwork, lyrics, queue
    }

    @Environment(\.dismiss) private var dismiss
    @State private var panel = Panel.artwork
    /// 打开页面后才创建：里面有一个较重的原生视图，不能每次刷新都新建。
    @State private var lyrics: LyricsModel?
    @State private var isFindingAnother = false

    private var artwork: Artwork { session.artwork }

    var body: some View {
        ZStack {
            ArtworkBackground(colors: artwork.colors).ignoresSafeArea()
            if let room = session.room, let entry = room.playback.entry {
                GeometryReader { proxy in
                    // iPad 横屏：左边播放，右边歌词或队列。
                    if proxy.size.width > proxy.size.height, proxy.size.width > 800 {
                        wide(room, entry)
                    } else {
                        narrow(room, entry).frame(maxWidth: .infinity)
                    }
                }
            }
        }
        .foregroundStyle(.white)
        .environment(\.colorScheme, .dark)
        .onAppear { lyrics = lyrics ?? LyricsModel(session: session) }
        .onChange(of: session.room?.playback.entry == nil) { _, isIdle in
            if isIdle { dismiss() }
        }
        .sheet(isPresented: $isFindingAnother) {
            if let track = session.room?.playback.entry?.track {
                SearchView(session: session, initialQuery: "\(track.title) \(track.artist)", initialSource: track.source)
            }
        }
        .noticeAlert(session, isActive: !isFindingAnother)
        .toast(session)
    }

    private func narrow(_ room: Room, _ entry: QueueEntry) -> some View {
        VStack(spacing: 0) {
            closeButton
            VStack(spacing: 12) {
                // 视频必须看得见，所以看歌词和队列时也留在上面。
                if entry.track.youTubeID != nil || panel == .artwork { media(room, entry) }
                if panel != .artwork { side(room, entry) }
            }
            .transition(.opacity)
            .padding(.vertical, 12)
            controls(room, entry, showsThumbnail: panel != .artwork && entry.track.youTubeID == nil)
        }
        .padding(.horizontal, 28)
        .padding(.bottom, 12)
        .frame(maxWidth: 560)
    }

    private func wide(_ room: Room, _ entry: QueueEntry) -> some View {
        HStack(spacing: 48) {
            VStack(spacing: 0) {
                closeButton
                media(room, entry).padding(.vertical, 12)
                controls(room, entry, showsThumbnail: false)
            }
            .frame(maxWidth: 480)
            side(room, entry).frame(maxWidth: .infinity)
        }
        .padding(.horizontal, 48)
        .padding(.vertical, 12)
    }

    private var closeButton: some View {
        Button("收起", systemImage: "chevron.compact.down") { dismiss() }
            .labelStyle(.iconOnly)
            .font(.title.weight(.semibold))
            .foregroundStyle(.white.opacity(0.6))
            .frame(width: 80, height: 36)
            .accessibilityIdentifier("close-player")
    }

    @ViewBuilder private func media(_ room: Room, _ entry: QueueEntry) -> some View {
        if let videoID = entry.track.youTubeID {
            YouTubeView(session: session, entry: entry, videoID: videoID) { isFindingAnother = true }
                .frame(maxHeight: panel == .artwork ? .infinity : nil)
        } else {
            // 暂停时封面缩小。
            ArtworkImage(image: artwork.image, cornerRadius: 12)
                .shadow(color: .black.opacity(0.3), radius: 16, y: 10)
                .scaleEffect(room.playback.status == .playing ? 1 : 0.8)
                .animation(.smooth, value: room.playback.status)
                .frame(maxHeight: .infinity)
        }
    }

    @ViewBuilder private func side(_ room: Room, _ entry: QueueEntry) -> some View {
        if panel == .queue {
            queue(room)
        } else if let lyrics {
            LyricsPanel(session: session, model: lyrics, entry: entry)
        }
    }

    private func controls(_ room: Room, _ entry: QueueEntry, showsThumbnail: Bool) -> some View {
        VStack(spacing: 0) {
            info(room, entry, showsThumbnail: showsThumbnail)
            TimelineView(.periodic(from: .now, by: 0.5)) { _ in
                ElasticSlider(
                    position: session.position, duration: room.playback.durationSec,
                    onSeek: session.canControl && room.playback.durationSec != nil
                        ? { target in Task { await session.seek(to: target) } } : nil)
            }
            .padding(.top, 18)
            buttons(room).padding(.vertical, 14)
            footer(room)
        }
    }

    private func info(_ room: Room, _ entry: QueueEntry, showsThumbnail: Bool) -> some View {
        HStack(spacing: 12) {
            if showsThumbnail {
                ArtworkImage(image: artwork.image, cornerRadius: 8).frame(width: 52, height: 52)
            }
            VStack(alignment: .leading, spacing: 3) {
                MarqueeText(entry.track.title)
                    .font(.title3.bold())
                    .accessibilityIdentifier("now-playing-title")
                Text("\(entry.track.artist) · \(room.requester(entry.requestedBy, onBehalfOf: entry.onBehalfOf))")
                    .lineLimit(1)
                    .foregroundStyle(.white.opacity(0.65))
            }
            Spacer(minLength: 0)
            let requester = room.requesterName(entry.requestedBy, onBehalfOf: entry.onBehalfOf)
            FavoriteButton(session: session, track: entry.track, entryID: entry.id, requester: requester)
                .labelStyle(.iconOnly)
                .font(.title3)
                .frame(width: 40, height: 40)
            TrackMenu(session: session, track: entry.track, entryID: entry.id, requester: requester, showsFavorite: false)
                .font(.title3)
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

            if session.canSkip {
                Button("切歌", systemImage: "forward.fill") {
                    Task { await session.skip() }
                }
                .font(.title)
                .frame(maxWidth: .infinity)
                .accessibilityIdentifier("skip")
            }

            voteButton(room.votes)
                .frame(maxWidth: .infinity)
        }
        .labelStyle(.iconOnly)
        .buttonStyle(PlayerButtonStyle())
        .frame(height: 68)
    }

    /// 举手投票切歌，谁都能投。外圈按票数填满，自己投过后手变成实心。
    private func voteButton(_ votes: Votes) -> some View {
        let hasVoted = session.hasVoted
        let share = min(1, Double(votes.count) / Double(max(1, votes.threshold)))
        return Button(hasVoted ? "已投票切歌" : "投票切歌", systemImage: hasVoted ? "hand.raised.fill" : "hand.raised") {
            Task { await session.voteSkip() }
        }
        .font(.title2)
        .contentTransition(.symbolEffect(.replace))
        .background {
            if votes.count > 0 {
                ZStack {
                    Circle().stroke(.white.opacity(0.2), lineWidth: 2)
                    Circle().trim(from: 0, to: share)
                        .stroke(.white, style: StrokeStyle(lineWidth: 2, lineCap: .round))
                        .rotationEffect(.degrees(-90))
                }
                .padding(6)
                .animation(.smooth, value: share)
            }
        }
        .accessibilityValue("\(votes.count) / \(votes.threshold) 票")
        .accessibilityIdentifier("vote-skip")
    }

    private func footer(_ room: Room) -> some View {
        HStack {
            panelButton(.lyrics, "歌词", "quote.bubble")
            Text(status(room))
                .font(.caption)
                .foregroundStyle(.white.opacity(0.65))
                .multilineTextAlignment(.center)
                .frame(maxWidth: .infinity)
                .accessibilityIdentifier("player-state")
            panelButton(.queue, "待播", "list.bullet")
        }
    }

    private func status(_ room: Room) -> String {
        if !session.isLive { return "正在重新连接…" }
        if room.votes.count > 0 { return "切歌投票 \(room.votes.count) / \(room.votes.threshold)" }
        return session.player.state.text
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
        List {
            Section {
                QueueRows(session: session, room: room)
                    .listRowBackground(Color.clear)
                    .listRowInsets(EdgeInsets(top: 7, leading: 0, bottom: 7, trailing: 0))
                    .listRowSeparator(.hidden)
            } header: {
                Text("待播 \(room.queue.count) 首").font(.headline).foregroundStyle(.white)
                    .listRowInsets(EdgeInsets())
            }
        }
        .listStyle(.plain)
        .scrollContentBackground(.hidden)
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
