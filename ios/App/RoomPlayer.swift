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
        /// 由播放页里的 YouTube 播放器播放。
        case video
        case unsupported
        case failed(String)
    }

    private(set) var state = State.idle
    /// 本机是否出声。不影响房间里的其他人。
    var isListening = true {
        didSet {
            // 用户要求播放，就不管有没有被别的声音打断了。
            if isListening { isInterrupted = false }
            update()
        }
    }

    /// 锁屏或耳机上按了「下一首」。
    @ObservationIgnored var onNext: (() -> Void)?
    /// 锁屏或耳机上按了「播放」。
    @ObservationIgnored var onPlay: (() -> Void)?
    /// 锁屏上拖了进度。
    @ObservationIgnored var onSeek: ((TimeInterval) -> Void)?
    /// 服务端给不出音频，或音频放不了。网络不通不算。
    @ObservationIgnored var onUnplayable: ((String) -> Void)?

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
    /// 别的 App 或来电占用了声音。
    @ObservationIgnored private var isInterrupted = false
    @ObservationIgnored private var cover: UIImage?
    @ObservationIgnored private var alignedAt = Date.distantPast
    @ObservationIgnored private let silence = try? AVAudioPlayer(data: RoomPlayer.silentWAV)
    @ObservationIgnored private var hasSession = false
    @ObservationIgnored private var retrySessionAt: Date?
    @ObservationIgnored private var idleSince = Date.distantPast
    @ObservationIgnored private var isAwaitingSong = false

    private static let maxTries = 3
    /// 与房间差多少秒才校准，以及两次校准至少隔多久。
    private static let maxDrift = 1.8
    private static let alignInterval = 5.0
    /// 歌放完后，在后台等下一首多久。
    private static let maxIdle: TimeInterval = 30 * 60

    init(client: APIClient) {
        self.client = client
    }

    /// 耳朵实际听到的进度。没有在出声时为 nil。
    var heardPosition: TimeInterval? {
        guard state == .playing, !hasEnded, player.timeControlStatus == .playing else { return nil }
        return player.currentTime().seconds
    }

    func setCover(_ image: UIImage?) {
        cover = image
        updateNowPlaying()
    }

    func follow(_ playback: Playback, clock: PlaybackClock, canSkip: Bool, canControl: Bool) {
        activate()
        let remote = MPRemoteCommandCenter.shared()
        remote.nextTrackCommand.isEnabled = canSkip && playback.entry != nil
        remote.changePlaybackPositionCommand.isEnabled = canControl && playback.durationSec != nil
        let changedEntry = playback.entry?.id != self.playback?.entry?.id
        let jumped = playback.basePositionSec != self.playback?.basePositionSec
        let started = playback.status == .playing && (changedEntry || self.playback?.status != .playing)
        if playback.entry == nil, self.playback?.entry != nil { idleSince = Date() }
        if started { resumeIfQuiet() }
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
        remote.togglePlayPauseCommand.removeTarget(nil)
        remote.nextTrackCommand.removeTarget(nil)
        remote.changePlaybackPositionCommand.removeTarget(nil)
        playback = nil
        idleSince = .distantPast
        cover = nil
        load()
        update()
        hasSession = false
        try? AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation)
    }

    /// 网络恢复后，再试一次刚才没放成的歌。
    func retry() {
        guard failure != nil else { return }
        tries = 0
        load()
        update()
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
                let refusal = error as? APIError
                // 刚好切歌了，新的状态马上就到。
                guard refusal?.code != "stale_entry" else { return }
                failed(error, retry: refusal?.isRefusal != true)
            }
        }
    }

    private func failed(_ error: Error?, retry: Bool) {
        if retry, tries < Self.maxTries {
            load()
            return
        }
        player.replaceCurrentItem(with: nil)
        failure = error?.localizedDescription ?? "音频无法播放"
        if !(error is URLError), let entry = playback?.entry { onUnplayable?(entry.id) }
    }

    private func align() {
        guard let playback, let item = player.currentItem, item.status == .readyToPlay else { return }
        alignedAt = Date()
        let target = clock.position(of: playback)
        let tolerance = CMTime(seconds: 0.1, preferredTimescale: 600)
        player.seek(
            to: CMTime(seconds: target, preferredTimescale: 600), toleranceBefore: tolerance, toleranceAfter: tolerance)
    }

    /// 让播放器符合房间状态。每半秒执行一次，状态变化时也会执行。
    private func update() {
        if let retrySessionAt, Date() >= retrySessionAt {
            self.retrySessionAt = nil
            resumeIfQuiet()
        }
        let next = advance()
        keepAwakeBetweenSongs()
        guard next != state else { return }
        state = next
        updateNowPlaying()
    }

    /// 没有声音时，后台的 App 几秒后就会被挂起，接不上下一首。
    /// 换歌、加载和等人点歌时放一段无声音频，让 App 继续运行。
    private func keepAwakeBetweenSongs() {
        let isLoading = playback?.status == .playing && playback?.entry?.track.isStreamable == true
            && failure == nil && (hasEnded || player.timeControlStatus != .playing)
        // 只有刚才在放歌才等，免得一打开空房间就停掉别的 App 的声音。
        let isAwaiting = playback != nil && playback?.entry == nil && hasSession
            && Date().timeIntervalSince(idleSince) < Self.maxIdle
        let isNeeded = isListening && !isInterrupted && (isLoading || isAwaiting)
        if isNeeded, silence?.isPlaying == false {
            if takeSession() { silence?.play() }
        } else if !isNeeded, silence?.isPlaying == true {
            silence?.pause()
        }
        if isAwaitingSong != (isNeeded && isAwaiting) {
            isAwaitingSong.toggle()
            updateNowPlaying()
        }
    }

    /// 一秒钟的无声音频：8 kHz、单声道、16 位。
    private static let silentWAV: Data = {
        func bytes<T: FixedWidthInteger>(_ value: T) -> Data { withUnsafeBytes(of: value.littleEndian) { Data($0) } }
        let length: UInt32 = 16000
        var wav = Data("RIFF".utf8)
        wav += bytes(36 + length)
        wav += Data("WAVEfmt ".utf8)
        wav += bytes(UInt32(16))
        wav += bytes(UInt16(1))  // PCM
        wav += bytes(UInt16(1))
        wav += bytes(UInt32(8000))
        wav += bytes(length)
        wav += bytes(UInt16(2))
        wav += bytes(UInt16(16))
        wav += Data("data".utf8)
        wav += bytes(length)
        wav += Data(count: Int(length))
        return wav
    }()

    /// 取得系统的声音输出。拿不到（如正在通话）就当作被打断，过几秒再试。
    private func takeSession() -> Bool {
        do {
            let session = AVAudioSession.sharedInstance()
            try session.setCategory(.playback)
            try session.setActive(true)
            hasSession = true
            retrySessionAt = nil
            return true
        } catch {
            isInterrupted = true
            retrySessionAt = Date().addingTimeInterval(5)
            return false
        }
    }

    /// 「打断已结束」的通知不一定会来。回到 App 或开始放新歌时，只要没有别的声音就接着放。
    private func resumeIfQuiet() {
        guard isInterrupted, !AVAudioSession.sharedInstance().isOtherAudioPlaying else { return }
        isInterrupted = false
    }

    private func advance() -> State {
        guard let playback, let entry = playback.entry else { return .idle }
        guard entry.track.isStreamable else { return entry.track.youTubeID == nil ? .unsupported : .video }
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
            guard takeSession() else { return .paused }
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
        silence?.numberOfLoops = -1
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
                // App 被挂起过，回来时系统会补发一次「打断开始」，但永远没有对应的「结束」。这时没有别人占用声音。
                let wasSuspended = note.userInfo?[AVAudioSessionInterruptionReasonKey] as? UInt == 1
                MainActor.assumeIsolated {
                    guard let self else { return }
                    if began { self.hasSession = false }
                    self.isInterrupted = began && !wasSuspended
                    self.update()
                }
            },
            center.addObserver(forName: UIApplication.didBecomeActiveNotification, object: nil, queue: .main) {
                [weak self] _ in
                MainActor.assumeIsolated {
                    self?.resumeIfQuiet()
                    self?.update()
                }
            },
            // 系统的音频服务重启后，原来的播放内容都作废了。
            center.addObserver(forName: AVAudioSession.mediaServicesWereResetNotification, object: nil, queue: .main) {
                [weak self] _ in
                MainActor.assumeIsolated {
                    self?.hasSession = false
                    self?.tries = 0
                    self?.load()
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
            Task { @MainActor in self?.play() }
            return .success
        }
        remote.togglePlayPauseCommand.addTarget { @Sendable [weak self] _ in
            Task { @MainActor in
                guard let self else { return }
                if self.state == .playing { self.isListening = false } else { self.play() }
            }
            return .success
        }
        remote.changePlaybackPositionCommand.addTarget { @Sendable [weak self] event in
            guard let position = (event as? MPChangePlaybackPositionCommandEvent)?.positionTime else {
                return .commandFailed
            }
            Task { @MainActor in self?.onSeek?(position) }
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

    private func play() {
        isListening = true
        onPlay?()
    }

    private func updateNowPlaying() {
        let center = MPNowPlayingInfoCenter.default()
        guard let playback, let track = playback.entry?.track, track.isStreamable else {
            center.nowPlayingInfo = isAwaitingSong ? [MPMediaItemPropertyTitle: "等人点下一首"] : nil
            return
        }
        var info: [String: Any] = [
            MPMediaItemPropertyTitle: track.title,
            MPMediaItemPropertyArtist: track.artist,
            MPNowPlayingInfoPropertyElapsedPlaybackTime: clock.position(of: playback),
            MPNowPlayingInfoPropertyPlaybackRate: state == .playing ? 1.0 : 0.0,
        ]
        info[MPMediaItemPropertyPlaybackDuration] = playback.durationSec
        info[MPMediaItemPropertyArtwork] = cover.map(Self.artwork)
        center.nowPlayingInfo = info
    }

    /// 系统在别的线程上取图，所以闭包不能属于主线程。
    private nonisolated static func artwork(_ image: UIImage) -> MPMediaItemArtwork {
        MPMediaItemArtwork(boundsSize: image.size) { @Sendable _ in image }
    }
}
