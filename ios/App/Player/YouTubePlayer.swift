import MusicGoKit
import SwiftUI
import WebKit

/// YouTube 官方的内嵌播放器。按 YouTube 的规定，视频必须看得见，也不能在后台播放。
@MainActor @Observable
final class YouTubePlayer {
    /// YouTube 给的错误码；-1 表示播放器加载不出来。
    private(set) var errorCode: Int?

    @ObservationIgnored private(set) var webView: WKWebView
    @ObservationIgnored var onEnded: (() -> Void)?
    @ObservationIgnored private let server: URL

    init(server: URL) {
        self.server = server
        let configuration = WKWebViewConfiguration()
        configuration.allowsInlineMediaPlayback = true
        configuration.mediaTypesRequiringUserActionForPlayback = []
        webView = WKWebView(frame: .zero, configuration: configuration)
        webView.isOpaque = false
        webView.backgroundColor = .black
        webView.scrollView.isScrollEnabled = false
        configuration.userContentController.add(Receiver(self), name: "player")
        reload()
    }

    func reload() {
        errorCode = nil
        // YouTube 要知道是哪个网站在内嵌，所以用房间服务器的地址。
        webView.loadHTMLString(Self.page, baseURL: server)
    }

    func clearError() { errorCode = nil }

    func synchronize(videoID: String, position: TimeInterval, isPlaying: Bool, isMuted: Bool) {
        struct Wanted: Encodable {
            let id: String
            let at: Double
            let playing: Bool
            let muted: Bool
        }
        let wanted = Wanted(id: videoID, at: position, playing: isPlaying, muted: isMuted)
        guard let json = try? JSONEncoder().encode(wanted) else { return }
        webView.evaluateJavaScript("window.sync && sync(\(String(decoding: json, as: UTF8.self)))") { _, _ in }
    }

    fileprivate func receive(_ body: Any) {
        guard let message = body as? [String: Int] else { return }
        if let code = message["error"] { errorCode = code }
        switch message["state"] {
        case 0: onEnded?()
        case 1: errorCode = nil
        default: break
        }
    }

    /// WebKit 会一直持有接收者，所以隔一层弱引用。
    private final class Receiver: NSObject, WKScriptMessageHandler {
        private weak var owner: YouTubePlayer?

        init(_ owner: YouTubePlayer) { self.owner = owner }

        func userContentController(_: WKUserContentController, didReceive message: WKScriptMessage) {
            owner?.receive(message.body)
        }
    }

    private static let page = """
        <!doctype html><meta name="viewport" content="width=device-width,initial-scale=1">
        <style>html,body,#p{margin:0;width:100%;height:100%;background:#000;overflow:hidden}</style>
        <div id="p"></div>
        <script>
        let want, player, ready = false, failed = false, current, seekAt = 0
        const post = (m) => webkit.messageHandlers.player.postMessage(m)
        function sync(w) {
          want = w
          if (!player) { if (window.YT && YT.Player) create() } else if (ready) apply()
        }
        function onYouTubeIframeAPIReady() { if (want && !player) create() }
        function create() {
          current = want.id
          player = new YT.Player('p', {
            width: '100%', height: '100%', videoId: want.id,
            playerVars: { playsinline: 1, rel: 0, start: Math.floor(want.at), origin: location.origin },
            events: {
              onReady: () => { ready = true; apply() },
              onStateChange: (e) => post({ state: e.data }),
              onError: (e) => { failed = true; post({ error: e.data }) },
            },
          })
        }
        function apply() {
          if (current !== want.id) {
            current = want.id; failed = false; seekAt = Date.now()
            if (want.playing) player.loadVideoById(want.id, want.at)
            else player.cueVideoById(want.id, want.at)
            return
          }
          if (failed) return
          if (want.muted) player.mute(); else player.unMute()
          const state = player.getPlayerState()
          if (state === 0 && want.at > player.getDuration() - 2) return
          if (!want.playing) { if (state === 1 || state === 3) player.pauseVideo(); return }
          if (state !== 1 && state !== 3) player.playVideo()
          if (Math.abs(player.getCurrentTime() - want.at) > 2 && Date.now() - seekAt > 2500) {
            seekAt = Date.now(); player.seekTo(want.at, true)
          }
        }
        setTimeout(() => { if (!ready) post({ error: -1 }) }, 12000)
        </script>
        <script src="https://www.youtube.com/iframe_api"></script>
        """
}

/// 播放页里的视频，以及放不了时的处理办法。
struct YouTubeView: View {
    let session: RoomSession
    let entry: QueueEntry
    let videoID: String
    let onFindAnother: () -> Void

    /// 显示后才创建，免得每次刷新都新建一个网页。
    @State private var player: YouTubePlayer?
    /// 到时间没人处理，就自动投票切歌。
    @State private var deadline: Date?

    /// 多半是要登录，或不让站外播放；给两分钟处理。
    private static let recoverable = [101, 150, 153]
    private static let broken = [2, 100]

    var body: some View {
        VStack(spacing: 12) {
            Color.black
                .overlay { if let player { WebView(view: player.webView) } }
                .aspectRatio(16 / 9, contentMode: .fit)
                .clipShape(.rect(cornerRadius: 12))
            if let code = player?.errorCode { failure(code) }
        }
        .task(id: entry.id) {
            let player = player ?? YouTubePlayer(server: session.client.link.server)
            self.player = player
            player.clearError()
            let id = entry.id
            player.onEnded = { [session] in
                // 已知时长的歌由服务端切换。
                guard let playback = session.room?.playback, playback.entry?.id == id, playback.durationSec == nil else {
                    return
                }
                Task { try? await session.client.reportCompleted(id) }
            }
            while !Task.isCancelled {
                synchronize()
                if let deadline, Date() >= deadline {
                    self.deadline = nil
                    await session.reportUnplayable(id)
                }
                try? await Task.sleep(for: .seconds(1))
            }
        }
        .onChange(of: session.room?.playback) { synchronize() }
        .onChange(of: session.player.isListening) { synchronize() }
        .onChange(of: player?.errorCode) { _, code in
            deadline = nil
            guard let code else { return }
            if Self.recoverable.contains(code) {
                deadline = Date().addingTimeInterval(120)
            } else if Self.broken.contains(code) {
                Task { await session.reportUnplayable(entry.id) }
            }
        }
    }

    private func synchronize() {
        player?.synchronize(
            videoID: videoID, position: session.position, isPlaying: session.room?.playback.status == .playing,
            isMuted: !session.player.isListening)
    }

    private func failure(_ code: Int) -> some View {
        VStack(spacing: 10) {
            Text(reason(code)).font(.footnote).multilineTextAlignment(.center)
            if let deadline, !session.hasReported(entry.id) {
                Text("\(Text(timerInterval: Date()...max(Date(), deadline))) 后自动投票切歌").font(.caption).monospacedDigit()
            }
            HStack {
                Button("重试") { player?.reload() }
                Button("换个版本", action: onFindAnother)
                if let url = URL(string: entry.track.url) { Link("去 YouTube 看", destination: url) }
            }
            if session.hasReported(entry.id) {
                Text("已投票切歌").font(.caption)
            } else {
                Button("我这里放不了，投票切歌") {
                    deadline = nil
                    Task { await session.reportUnplayable(entry.id) }
                }
            }
        }
        .buttonStyle(.bordered)
        .tint(.white)
        .font(.footnote)
    }

    private func reason(_ code: Int) -> String {
        switch code {
        case -1: "YouTube 播放器加载不出来，请检查网络"
        case 2: "这个视频的地址无效"
        case 100: "这个视频已被删除或设为私密"
        case 101, 150, 153: "YouTube 不让在这里播放这个视频（错误码 \(code)）"
        default: "YouTube 播放器出错了（错误码 \(code)）"
        }
    }
}

private struct WebView: UIViewRepresentable {
    let view: WKWebView

    func makeUIView(context: Context) -> WKWebView { view }
    func updateUIView(_: WKWebView, context: Context) {}
}
