import MusicGoKit
import SwiftUI

/// 待播队列的各行，放在 List 里用。左滑撤回；房主和管理员可以长按拖动，调整顺序。
struct QueueRows: View {
    let session: RoomSession
    let room: Room

    var body: some View {
        ForEach(room.queue) { entry in
            TrackRow(track: entry.track, detail: room.requester(entry.requestedBy, onBehalfOf: entry.onBehalfOf))
                .swipeActions {
                    if session.canRetract(entry) {
                        Button("撤回", systemImage: "trash", role: .destructive) {
                            Task { await session.retract(entry) }
                        }
                    }
                }
                .accessibilityIdentifier("queue-entry")
        }
        .onMove { move(from: $0, to: $1) }
        .moveDisabled(!session.canControl)
    }

    private func move(from source: IndexSet, to destination: Int) {
        guard let from = source.first else { return }
        let entry = room.queue[from]
        // SwiftUI 给的是移走之前的位置。
        Task { await session.move(entry, to: destination > from ? destination - 1 : destination) }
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
            Spacer(minLength: 0)
            Text(formatTime(track.durationSec))
                .font(.footnote.monospacedDigit())
                .foregroundStyle(.secondary)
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
