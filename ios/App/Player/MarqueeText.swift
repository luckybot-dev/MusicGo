// 改写自 AppleMusicStylePlayer 的 MarqueeText.swift
// Copyright (c) 2025 Alexey Vorobyov，MIT 许可，全文见本目录的 NOTICE.md。

import SwiftUI

/// 一行放不下时来回滚动的文字。
struct MarqueeText: View {
    let text: String

    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var textWidth: CGFloat = 0
    @State private var viewWidth: CGFloat = 0
    @State private var isMoving = false

    private static let fade: CGFloat = 24
    private static let spacing: CGFloat = 60

    init(_ text: String) {
        self.text = text
    }

    private var overflows: Bool { textWidth > viewWidth && viewWidth > 0 }

    var body: some View {
        // 占位的这份决定高度，并在放不下时省略。
        Text(text)
            .lineLimit(1)
            .opacity(overflows && !reduceMotion ? 0 : 1)
            .frame(maxWidth: .infinity, alignment: .leading)
            .onGeometryChange(for: CGFloat.self) { $0.size.width } action: { viewWidth = $0 }
            .background {
                Text(text).fixedSize().hidden()
                    .onGeometryChange(for: CGFloat.self) { $0.size.width } action: { textWidth = $0 }
            }
            .overlay(alignment: .leading) {
                if overflows, !reduceMotion { moving }
            }
            .accessibilityElement(children: .ignore)
            .accessibilityLabel(text)
            .accessibilityAddTraits(.isStaticText)
            .id(text)
    }

    private var moving: some View {
        HStack(spacing: Self.spacing) {
            Text(text).fixedSize()
            Text(text).fixedSize()
        }
        .offset(x: isMoving ? -(textWidth + Self.spacing) : 0)
        .frame(width: viewWidth, alignment: .leading)
        .mask {
            HStack(spacing: 0) {
                Color.black
                LinearGradient(colors: [.black, .clear], startPoint: .leading, endPoint: .trailing)
                    .frame(width: Self.fade)
            }
        }
        .onAppear {
            withAnimation(.linear(duration: textWidth / 30).delay(2).repeatForever(autoreverses: false)) {
                isMoving = true
            }
        }
    }
}
