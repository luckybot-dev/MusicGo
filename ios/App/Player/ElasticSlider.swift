// 改写自 AppleMusicStylePlayer 的 ElasticSlider.swift 和 TimingIndicator.swift
// Copyright (c) 2025 Alexey Vorobyov，MIT 许可，全文见本目录的 NOTICE.md。

import MusicGoKit
import SwiftUI

/// 播放进度条：按住时变粗，松手后才跳转。
struct ElasticSlider: View {
    let position: TimeInterval
    let duration: TimeInterval?
    /// 没有权限或时长未知时为 nil，进度条只能看。
    let onSeek: ((TimeInterval) -> Void)?

    @State private var dragged: TimeInterval?
    @State private var dragStart: TimeInterval = 0
    @GestureState private var isActive = false

    private static let inactiveHeight: CGFloat = 7
    private static let activeHeight: CGFloat = 16
    private static let growth: CGFloat = 8

    private var shown: TimeInterval { dragged ?? position }
    private var fraction: Double {
        guard let duration, duration > 0 else { return 0 }
        return min(1, max(0, shown / duration))
    }

    var body: some View {
        VStack(spacing: 6) {
            track
            HStack {
                Text(formatTime(shown))
                Spacer()
                Text(duration.map { "-" + formatTime(max(0, $0 - shown)) } ?? formatTime(nil))
            }
            .font(.caption.weight(.semibold).monospacedDigit())
            .foregroundStyle(.white.opacity(isActive ? 1 : 0.6))
            .padding(.horizontal, isActive ? 0 : Self.growth)
        }
        .animation(.smooth(duration: 0.3, extraBounce: 0.3), value: isActive)
        .onChange(of: isActive) { _, active in
            // 手势被系统打断时不会走 onEnded。
            if !active { dragged = nil }
        }
        .accessibilityElement(children: .ignore)
        .accessibilityLabel("播放进度")
        .accessibilityValue("\(formatTime(shown))，共 \(formatTime(duration))")
        .accessibilityAdjustableAction { direction in
            guard let onSeek, let duration else { return }
            let step: TimeInterval = direction == .increment ? 10 : -10
            onSeek(min(duration, max(0, position + step)))
        }
    }

    private var track: some View {
        GeometryReader { proxy in
            Capsule()
                .fill(.white.opacity(0.25))
                .overlay(alignment: .leading) {
                    Rectangle()
                        .fill(.white.opacity(isActive ? 1 : 0.7))
                        .frame(width: (proxy.size.width - (isActive ? 0 : Self.growth * 2)) * fraction)
                }
                .clipShape(.capsule)
                .padding(.horizontal, isActive ? 0 : Self.growth)
                .frame(height: isActive ? Self.activeHeight : Self.inactiveHeight)
                .frame(maxHeight: .infinity)
                .contentShape(.rect)
                .highPriorityGesture(drag(width: proxy.size.width), isEnabled: onSeek != nil)
        }
        .frame(height: 24)
    }

    private func drag(width: CGFloat) -> some Gesture {
        DragGesture(minimumDistance: 0)
            .updating($isActive) { _, active, _ in active = true }
            .onChanged { value in
                guard let duration, width > 0 else { return }
                if dragged == nil { dragStart = position }
                dragged = min(duration, max(0, dragStart + value.translation.width / width * duration))
            }
            .onEnded { value in
                // 只是碰了一下，不算跳转。
                if let dragged, abs(value.translation.width) > 2 { onSeek?(dragged) }
                dragged = nil
            }
    }
}
