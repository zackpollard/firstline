// swift-tools-version: 6.2
import PackageDescription

// Everything of the app that isn't a screen. It builds and is tested on Linux too, where Apple's cryptography comes
// from Apple's own open-source copy of it. On a Mac nothing is fetched, so the app has no code by anybody else.
#if os(Linux)
    let packages: [Package.Dependency] = [.package(url: "https://github.com/apple/swift-crypto.git", exact: "5.4.0")]
    let libraries: [Target.Dependency] = [.product(name: "Crypto", package: "swift-crypto")]
#else
    let packages: [Package.Dependency] = []
    let libraries: [Target.Dependency] = []
#endif

let package = Package(
    name: "FirstlineKit",
    platforms: [.iOS(.v17), .macOS(.v14)],
    products: [.library(name: "FirstlineKit", targets: ["FirstlineKit"])],
    dependencies: packages,
    targets: [
        .target(name: "FirstlineKit", dependencies: libraries),
        .testTarget(name: "FirstlineKitTests", dependencies: ["FirstlineKit"]),
    ]
)
