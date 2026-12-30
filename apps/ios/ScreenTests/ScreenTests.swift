import FirstlineKit
import XCTest

/// Walks through the screens with made-up pages and keeps a picture of each, in light, in dark and with the largest
/// text. Nothing here needs a Firstline or the network.
@MainActor
final class ScreenTests: XCTestCase {
    /// A run takes long, so it shows everything that's wrong and doesn't stop at the first.
    override func setUp() async throws { continueAfterFailure = true }

    func testLight() throws { try walk("light") }

    func testDark() throws { try walk("dark", "-dark") }

    func testLargestText() throws {
        try walk("large", "-UIPreferredContentSizeCategoryName", "UICTContentSizeCategoryAccessibilityXXXL")
    }

    private func walk(_ look: String, _ arguments: String...) throws {
        let app = XCUIApplication()
        app.launchArguments = ["-demo"] + arguments
        app.launch()

        XCTAssert(find("Photos is down", in: app).waitForExistence(timeout: 20))
        XCTAssertEqual(isDark(app.screenshot()), look == "dark")
        try keep(app, "\(look)-1-pages")
        find("\(Words.acknowledge): Photos is down", in: app).tap()

        app.tabBars.buttons[Words.thisPhone].tap()
        XCTAssert(find("firstline.example.com", in: app).waitForExistence(timeout: 5))
        try keep(app, "\(look)-2-this-phone")

        find(Words.inTheWay(1), in: app).tap()
        XCTAssert(app.navigationBars[Words.night].waitForExistence(timeout: 5))
        try keep(app, "\(look)-3-will-it-wake-you")

        // The link of a code, as "open it from here" in the console opens it.
        let link = "firstline://pair?code=pair_made-up&server=https%3A%2F%2Ffirstline.example.com&v=1"
        app.open(try XCTUnwrap(URL(string: link)))
        XCTAssert(find(Words.getPages, in: app).waitForExistence(timeout: 10))
        try keep(app, "\(look)-4-pair")
        app.buttons[Words.cancel].tap()
    }

    /// What says this, wherever it is on the screen. Large text pushes most of it below the edge.
    private func find(_ words: String, in app: XCUIApplication) -> XCUIElement {
        let found = app.descendants(matching: .any)
            .matching(NSPredicate(format: "label CONTAINS %@", words)).firstMatch
        _ = found.waitForExistence(timeout: 10)
        for _ in 0..<8 where !found.exists || !found.isHittable { app.swipeUp() }
        return found
    }

    private func isDark(_ picture: XCUIScreenshot) -> Bool {
        // All of it in one pixel.
        guard let image = picture.image.cgImage,
            let context = CGContext(
                data: nil, width: 1, height: 1, bitsPerComponent: 8, bytesPerRow: 1,
                space: CGColorSpaceCreateDeviceGray(), bitmapInfo: CGImageAlphaInfo.none.rawValue)
        else { return false }
        context.interpolationQuality = .medium
        context.draw(image, in: CGRect(x: 0, y: 0, width: 1, height: 1))
        return context.data.map { $0.load(as: UInt8.self) < 128 } ?? false
    }

    private func keep(_ app: XCUIApplication, _ name: String) throws {
        let picture = XCTAttachment(screenshot: app.screenshot())
        (picture.name, picture.lifetime) = (name, .keepAlways)
        add(picture)
        var found: [String] = []
        // Only what somebody with a screen reader can't do without fails the test. The rest is a list to look at,
        // because the audit is often wrong about contrast and about text that scrolls.
        try app.performAccessibilityAudit { issue in
            let label = issue.element?.label ?? ""
            found.append("\(issue.compactDescription) \(label)")
            // The audit takes a server's name for one from the code. It's what people know their server by.
            return label.hasSuffix(".example.com")
                || !issue.auditType.isSubset(of: [.sufficientElementDescription, .trait])
        }
        let list = XCTAttachment(string: found.joined(separator: "\n"))
        (list.name, list.lifetime) = (name + "-audit", .keepAlways)
        add(list)
    }
}
