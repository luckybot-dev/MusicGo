// 布局改写自 AppleMusicStylePlayer 的 CompactNowPlaying.swift
// Copyright (c) 2025 Alexey Vorobyov，MIT 许可，全文见本目录的 NOTICE.md。

import MusicGoKit
import SwiftUI

/// 列表底部的播放条，点开是完整的播放页。
struct MiniPlayer: View {
    let session: RoomSession
    let entry: QueueEntry
    let onExpand: () -> Void

    var body: some View {
        HStack(spacing: 12) {
            Button(action: onExpand) {
                HStack(spacing: 12) {
                    ArtworkImage(image: session.artwork.image, cornerRadius: 7).frame(width: 40, height: 40)
                    VStack(alignment: .leading, spacing: 1) {
                        Text(entry.track.title).font(.subheadline.weight(.semibold))
                        Text(detail).font(.caption).foregroundStyle(.secondary)
                    }
                    .lineLimit(1)
                    Spacer(minLength: 0)
                }
                .contentShape(.rect)
            }
            .buttonStyle(.plain)
            .accessibilityElement(children: .ignore)
            .accessibilityLabel(entry.track.title)
            .accessibilityHint("打开播放页")
            .accessibilityAddTraits(.isButton)
            .accessibilityIdentifier("mini-player")

            Button(
                session.player.isListening ? "本机静音" : "在本机播放",
                systemImage: session.player.isListening ? "speaker.wave.2.fill" : "speaker.slash.fill"
            ) { session.player.isListening.toggle() }
            .labelStyle(.iconOnly)
            .frame(width: 44, height: 44)
            .tint(.primary)
        }
        .padding(.leading, 8)
        .padding(.trailing, 4)
        .frame(height: 56)
        .background(.thickMaterial, in: .rect(cornerRadius: 14))
        .shadow(color: .black.opacity(0.15), radius: 8, y: 2)
    }

    private var detail: String {
        switch session.player.state {
        case .playing, .idle: entry.track.artist
        case .video: "打开播放页观看"
        default: session.player.state.text
        }
    }
}

struct ArtworkImage: View {
    let image: UIImage?
    let cornerRadius: CGFloat

    var body: some View {
        Color(.systemGray4)
            .aspectRatio(1, contentMode: .fit)
            .overlay {
                if let image {
                    Image(uiImage: image).resizable().scaledToFill()
                } else {
                    GeometryReader { proxy in
                        Image(systemName: "music.note")
                            .font(.system(size: proxy.size.width * 0.35))
                            .foregroundStyle(.secondary)
                            .frame(maxWidth: .infinity, maxHeight: .infinity)
                    }
                }
            }
            .clipShape(.rect(cornerRadius: cornerRadius, style: .continuous))
            .accessibilityHidden(true)
    }
}

extension RoomPlayer.State {
    var text: String {
        switch self {
        case .idle: "没有在播放"
        case .loading: "正在加载…"
        case .playing: "正在本机播放"
        case .paused: "已暂停"
        case .off: "本机已静音"
        case .video: "视频只在播放页打开时播放"
        case .unsupported: "这首歌不能在 App 里播放"
        case .failed(let reason): reason
        }
    }
}
