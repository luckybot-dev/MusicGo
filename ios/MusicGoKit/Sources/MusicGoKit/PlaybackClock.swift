import Foundation

/// 按服务器时钟推算房间的播放进度。
public struct PlaybackClock: Sendable, Equatable {
    /// 服务器时间减本机时间，单位秒。
    public let offset: TimeInterval

    public init(offset: TimeInterval = 0) {
        self.offset = offset
    }

    /// 用一次 `/v1/time` 的往返校准，取收发时刻的中点。
    public init(sent: Date, received: Date, serverUnixMs: Double) {
        let midpoint = (sent.timeIntervalSince1970 + received.timeIntervalSince1970) / 2
        offset = serverUnixMs / 1000 - midpoint
    }

    public func position(of playback: Playback, at now: Date = Date()) -> TimeInterval {
        let position: TimeInterval
        switch playback.status {
        case .idle: return 0
        case .paused: position = playback.basePositionSec
        case .playing:
            if let base = playback.baseAt {
                position = playback.basePositionSec + max(0, now.timeIntervalSince(base) + offset)
            } else {
                position = playback.positionSec
            }
        }
        return min(max(0, position), playback.durationSec ?? .infinity)
    }
}

public func formatTime(_ seconds: TimeInterval?) -> String {
    guard let seconds, seconds.isFinite, seconds >= 0 else { return "--:--" }
    let total = Int(seconds)
    func pad(_ n: Int) -> String { n < 10 ? "0\(n)" : "\(n)" }
    return total >= 3600
        ? "\(total / 3600):\(pad(total / 60 % 60)):\(pad(total % 60))"
        : "\(total / 60):\(pad(total % 60))"
}
