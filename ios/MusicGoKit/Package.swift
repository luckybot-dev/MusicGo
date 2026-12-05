// swift-tools-version: 6.0
import PackageDescription

// 不依赖界面的部分：接口、数据结构、进入链接、进度推算。在 Linux 上也能编译和测试。
let package = Package(
    name: "MusicGoKit",
    platforms: [.iOS(.v17), .macOS(.v14)],
    products: [.library(name: "MusicGoKit", targets: ["MusicGoKit"])],
    targets: [
        .target(name: "MusicGoKit"),
        .testTarget(name: "MusicGoKitTests", dependencies: ["MusicGoKit"]),
    ]
)
