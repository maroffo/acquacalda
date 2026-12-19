// ABOUTME: Swift package for the menu bar application and its testable service client.
// ABOUTME: The executable depends only on the core library and macOS frameworks.
// swift-tools-version: 6.2

import PackageDescription

let package = Package(
    name: "Acquacalda",
    platforms: [.macOS("27.3")],
    products: [
        .library(name: "AcquacaldaCore", targets: ["AcquacaldaCore"]),
        .executable(name: "Acquacalda", targets: ["Acquacalda"])
    ],
    targets: [
        .target(name: "AcquacaldaCore"),
        .executableTarget(name: "Acquacalda", dependencies: ["AcquacaldaCore"]),
        .testTarget(name: "AcquacaldaCoreTests", dependencies: ["AcquacaldaCore"])
    ]
)
