import AVFoundation
import MediaPlayer
import MusicGoKit
import Observation
import UIKit

/// 在本机播放房间里正在放的歌，跟着房间的进度走。
@MainActor @Observable
final class RoomPlayer {
    enum State: Equatable {
        case idle, loading, playing, paused, off
        /// 这首歌的音频不由服务端转发（如 YouTube）。
        case unsupported
        case failed(String)
    }

    private(set) var state = State.idle
    /// 本机是否出声。不影响房间里的其他人。
    var isListening = true {
        didSet { update() }
    }

    /// 锁屏或耳机上按了「下一首」。
    @ObservationIgnored var onNext: (() -> Void)?

    @ObservationIgnored private let client: APIClient
    @ObservationIgnored private let player = AVPlayer()
    @ObservationIgnored private var playback: Playback?
    @ObservationIgnored private var clock = PlaybackClock()
    @ObservationIgnored private var loading: Task<Void, Never>?
    @ObservationIgnored private var ticker: Task<Void, Never>?
    @ObservationIgnored private var observers: [NSObjectProtocol] = []
    @ObservationIgnored private var tries = 0
    @ObservationIgnored private var failure: String?
    @ObservationIgnored private var hasEnded = false
    @ObservationIgnored private var isInterrupted = false
    @ObservationIgnored private var alignedAt = Date.distantPast
    @ObservationIgnored private var backgroundTask = UIBackgroundTaskIdentifier.invalid
    @ObservationIgnored private var usedBackgroundTime = false

    private static let maxTries = 3
    /// 与房间差多少秒才校准，以及两次校准至少隔多久。
    private static let maxDrift = 1.8
    private static let alignInterval = 5.0

    init(client: APIClient) {
        self.client = client
    }

    func follow(_ playback: Playback, clock: PlaybackClock, canSkip: Bool) {
        activate()
        MPRemoteCommandCenter.shared().nextTrackCommand.isEnabled = canSkip && playback.entry != nil
        let changedEntry = playback.entry?.id != self.playback?.entry?.id
        let jumped = playback.basePositionSec != self.playback?.basePositionSec
        self.playback = playback
        self.clock = clock
        if changedEntry {
            tries = 0
            load()
        } else if jumped {
            align()
        }
        update()
        if changedEntry || jumped { updateNowPlaying() }
    }

    func stop() {
        ticker?.cancel()
        ticker = nil
        observers.forEach(NotificationCenter.default.removeObserver)
        observers = []
        let remote = MPRemoteCommandCenter.shared()
        remote.playCommand.removeTarget(nil)
        remote.pauseCommand.removeTarget(nil)
        remote.nextTrackCommand.removeTarget(nil)
        playback = nil
        load()
        update()
        try? AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation)
    }

    // MARK: 播放

    private func load() {
        loading?.cancel()
        loading = nil
        player.replaceCurrentItem(with: nil)
        hasEnded = false
        failure = nil
        guard let entry = playback?.entry, entry.track.isStreamable else { return }
        tries += 1
        let wait = tries - 1
        loading = Task {
            do {
                try await Task.sleep(for: .seconds(wait))
                let url = try await client.streamURL(entry.id)
                try Task.checkCancellation()
                player.replaceCurrentItem(with: AVPlayerItem(url: url))
            } catch {
                guard !Task.isCancelled else { return }
                // 服务端明确拒绝的，再试也一样。
                let refused = (error as? APIError).map { (400..<500).contains($0.status) && $0.status != 429 } ?? false
                failed(error, retry: !refused)
            }
        }
    }

    private func failed(_ error: Error?, retry: Bool) {
        if retry, tries < Self.maxTries {
            load()
        } else {
            player.replaceCurrentItem(with: nil)
            failure = error?.localizedDescription ?? "音频无法播放"
        }
    }

    private func align() {
        guard let playback, let item = player.currentItem, item.status == .readyToPlay else { return }
        alignedAt = Date()
        let target = clock.position(of: playback)
        player.seek(to: CMTime(seconds: target, preferredTimescale: 600))
    }

    /// 让播放器符合房间状态。每半秒执行一次，状态变化时也会执行。
    private func update() {
        let next = advance()
        keepAwakeBetweenSongs()
        guard next != state else { return }
        state = next
        updateNowPlaying()
    }

    /// 没有声音时，后台的 App 很快会被挂起。换歌和加载时申请一点时间，好接上下一首。
    private func keepAwakeBetweenSongs() {
        let isSilent = hasEnded || player.timeControlStatus != .playing
        let isWaiting = isListening && !isInterrupted && failure == nil && isSilent
            && playback?.status == .playing && playback?.entry?.track.isStreamable == true
        if !isWaiting {
            endBackgroundTask()
            usedBackgroundTime = false
        } else if backgroundTask == .invalid, !usedBackgroundTime {
            usedBackgroundTime = true
            backgroundTask = UIApplication.shared.beginBackgroundTask(withName: "next-song") { [weak self] in
                MainActor.assumeIsolated { self?.endBackgroundTask() }
            }
        }
    }

    private func endBackgroundTask() {
        guard backgroundTask != .invalid else { return }
        UIApplication.shared.endBackgroundTask(backgroundTask)
        backgroundTask = .invalid
    }

    private func advance() -> State {
        guard let playback, let entry = playback.entry else { return .idle }
        guard entry.track.isStreamable else { return .unsupported }
        if let item = player.currentItem, item.status == .failed {
            failed(item.error, retry: true)
        }
        if let failure { return .failed(failure) }

        guard isListening, playback.status == .playing, !isInterrupted else {
            player.pause()
            return isListening ? .paused : .off
        }
        guard let item = player.currentItem, item.status == .readyToPlay else { return .loading }

        let current = player.currentTime().seconds
        if !hasEnded, item.duration.isNumeric, current >= item.duration.seconds - 0.3 {
            hasEnded = true
            if playback.durationSec == nil {
                Task { try? await client.reportCompleted(entry.id) }
            }
        }
        if hasEnded { return .playing }

        if player.rate == 0 {
            try? AVAudioSession.sharedInstance().setCategory(.playback)
            try? AVAudioSession.sharedInstance().setActive(true)
            align()
            player.play()
        } else if player.timeControlStatus == .playing,
            abs(current - clock.position(of: playback)) >= Self.maxDrift,
            Date().timeIntervalSince(alignedAt) >= Self.alignInterval
        {
            align()
        }
        return player.timeControlStatus == .playing ? .playing : .loading
    }

    // MARK: 系统

    private func activate() {
        guard ticker == nil else { return }
        ticker = Task { [weak self] in
            while !Task.isCancelled {
                try? await Task.sleep(for: .milliseconds(500))
                self?.update()
            }
        }

        let center = NotificationCenter.default
        observers = [
            center.addObserver(forName: AVAudioSession.interruptionNotification, object: nil, queue: .main) {
                [weak self] note in
                let began = note.userInfo?[AVAudioSessionInterruptionTypeKey] as? UInt
                    == AVAudioSession.InterruptionType.began.rawValue
                MainActor.assumeIsolated {
                    self?.isInterrupted = began
                    self?.update()
                }
            },
            // 拔掉耳机后不要改用扬声器继续放。
            center.addObserver(forName: AVAudioSession.routeChangeNotification, object: nil, queue: .main) {
                [weak self] note in
                let unplugged = note.userInfo?[AVAudioSessionRouteChangeReasonKey] as? UInt
                    == AVAudioSession.RouteChangeReason.oldDeviceUnavailable.rawValue
                MainActor.assumeIsolated {
                    if unplugged { self?.isListening = false }
                }
            },
        ]

        // 锁屏上的播放、暂停只管本机，不会让整个房间停下来；「下一首」是切整个房间的歌。
        let remote = MPRemoteCommandCenter.shared()
        remote.playCommand.addTarget { @Sendable [weak self] _ in
            Task { @MainActor in self?.isListening = true }
            return .success
        }
        remote.pauseCommand.addTarget { @Sendable [weak self] _ in
            Task { @MainActor in self?.isListening = false }
            return .success
        }
        remote.nextTrackCommand.addTarget { @Sendable [weak self] _ in
            Task { @MainActor in self?.onNext?() }
            return .success
        }
    }

    private func updateNowPlaying() {
        guard let playback, let track = playback.entry?.track, track.isStreamable else {
            MPNowPlayingInfoCenter.default().nowPlayingInfo = nil
            return
        }
        var info: [String: Any] = [
            MPMediaItemPropertyTitle: track.title,
            MPMediaItemPropertyArtist: track.artist,
            MPNowPlayingInfoPropertyElapsedPlaybackTime: clock.position(of: playback),
            MPNowPlayingInfoPropertyPlaybackRate: state == .playing ? 1.0 : 0.0,
        ]
        info[MPMediaItemPropertyPlaybackDuration] = playback.durationSec
        MPNowPlayingInfoCenter.default().nowPlayingInfo = info
    }
}
