import SwiftUI
import UIKit

/// 当前歌曲的封面，以及从它取出的背景颜色。
@MainActor @Observable
final class Artwork {
    private(set) var image: UIImage?
    /// 3×3 个颜色，按封面上的位置排列；没有封面时用默认颜色。
    private(set) var colors = Artwork.fallback

    static let fallback: [Color] = (0..<9).map {
        Color(hue: 0.62 + Double($0 % 3) * 0.04, saturation: 0.45, brightness: 0.23 + Double($0 / 3) * 0.05)
    }

    func load(_ url: URL?) async {
        var loaded: UIImage?
        if let url { loaded = await Self.fetch(url) }
        guard !Task.isCancelled else { return }
        withAnimation(.smooth(duration: 0.6)) {
            image = loaded
            colors = loaded.flatMap(Self.colors) ?? Self.fallback
        }
    }

    /// 原图可能有几千像素，先在后台缩小，显示时才不会卡。
    private static func fetch(_ url: URL) async -> UIImage? {
        for attempt in 0..<3 {
            if attempt > 0 { try? await Task.sleep(for: .seconds(attempt * 2)) }
            guard !Task.isCancelled else { return nil }
            guard let (data, _) = try? await URLSession.shared.data(from: url) else { continue }
            guard let image = UIImage(data: data) else { return nil }
            let pixels = CGSize(width: image.size.width * image.scale, height: image.size.height * image.scale)
            let ratio = min(1, 1000 / max(pixels.width, pixels.height, 1))
            return await image.byPreparingThumbnail(
                ofSize: CGSize(width: pixels.width * ratio, height: pixels.height * ratio)) ?? image
        }
        return nil
    }

    /// 缩到 30×30，再按九宫格取平均色。
    private static func colors(of image: UIImage) -> [Color]? {
        let side = 30
        var pixels = [UInt8](repeating: 0, count: side * side * 4)
        guard let cgImage = image.cgImage,
            let context = CGContext(
                data: &pixels, width: side, height: side, bitsPerComponent: 8, bytesPerRow: side * 4,
                space: CGColorSpaceCreateDeviceRGB(), bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue)
        else { return nil }
        context.interpolationQuality = .medium
        context.draw(cgImage, in: CGRect(x: 0, y: 0, width: side, height: side))

        let cell = side / 3
        return (0..<9).map { index in
            var sum = [0.0, 0.0, 0.0]
            for y in 0..<cell {
                for x in 0..<cell {
                    let offset = ((index / 3 * cell + y) * side + index % 3 * cell + x) * 4
                    for channel in 0..<3 { sum[channel] += Double(pixels[offset + channel]) }
                }
            }
            // 更鲜艳一些，再压暗，保证白字看得清。在这里算好，背景就不用每帧套滤镜。
            let average = sum.map { $0 / (255 * Double(cell * cell)) }
            let gray = 0.21 * average[0] + 0.72 * average[1] + 0.07 * average[2]
            let vivid = average.map { min(1, max(0, gray + ($0 - gray) * 1.3)) * 0.65 }
            return Color(red: vivid[0], green: vivid[1], blue: vivid[2])
        }
    }
}

/// 封面颜色铺成的背景，缓慢流动。
struct ArtworkBackground: View {
    let colors: [Color]

    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var isDrifting = false

    var body: some View {
        MeshGradient(
            width: 3, height: 3,
            points: [
                [0, 0], [0.5, 0], [1, 0],
                [0, 0.5], isDrifting ? [0.7, 0.35] : [0.3, 0.65], [1, 0.5],
                [0, 1], [0.5, 1], [1, 1],
            ],
            colors: colors
        )
        .onAppear {
            guard !reduceMotion else { return }
            withAnimation(.easeInOut(duration: 9).repeatForever(autoreverses: true)) { isDrifting = true }
        }
    }
}
