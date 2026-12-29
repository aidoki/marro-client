// swift-tools-version: 6.0
import PackageDescription

let package = Package(
    name: "MarroMacOS",
    platforms: [
        .macOS(.v15),
    ],
    products: [
        .library(name: "MarroCoreKit", targets: ["MarroCoreKit"]),
        .executable(name: "Marro", targets: ["MarroApp"]),
    ],
    targets: [
        .target(
            name: "MarroCoreKit",
            path: "Sources/MarroCoreKit",
            linkerSettings: [
                .linkedFramework("CoreServices"),
                .linkedFramework("AppKit"),
            ]
        ),
        .executableTarget(
            name: "MarroApp",
            dependencies: ["MarroCoreKit"],
            path: "Sources/MarroApp",
            linkerSettings: [
                .linkedFramework("AppKit"),
                .linkedFramework("SwiftUI"),
                .linkedFramework("Carbon"),
                .linkedFramework("ServiceManagement"),
            ]
        ),
        .testTarget(
            name: "MarroCoreKitTests",
            dependencies: ["MarroCoreKit"],
            path: "Tests/MarroCoreKitTests"
        ),
    ],
    swiftLanguageModes: [.v5]
)
