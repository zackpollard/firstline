import Foundation

/// A message that arrived, and what became of it.
public struct Page: Codable, Equatable, Identifiable, Sendable {
    public enum State: Codable, Equatable, Sendable {
        /// There's nothing to acknowledge, as with a test.
        case none
        /// As far as this phone knows.
        case waiting
        case acknowledged(by: String?)
        case ended(String)
    }

    public let id: String
    public let message: Message
    /// Which of the servers sent it. Nil when nobody could open it.
    public let pairing: String?
    /// The server's host, for people who are paired with several.
    public let server: String?
    public let arrivedAt: Date
    public var state: State
    /// The server knows that it arrived.
    var reported = false
    /// Nil for pages saved before the extension recorded this.
    var visible: Bool?
    /// The extension may have to make room while the app is still trying.
    public var pressedAt: Date?

    init(_ message: Message, from pairing: Pairing?, at now: Date) {
        self.message = message
        id = message == .unreadable ? Self.unreadable : message.name ?? UUID().uuidString.lowercased()
        (self.pairing, server) = (pairing?.id, pairing?.server.shown)
        (arrivedAt, state) = (now, message.ackURL == nil ? .none : .waiting)
    }

    /// All unreadable ones share an entry, so that somebody who sends rubbish can't push the real pages out.
    static let unreadable = "unreadable"

    public var sentAt: Date { message.sentAt ?? arrivedAt }

    /// How long it took, if that's worth telling. That's how people see in the morning that their phone slept through it.
    public var delay: TimeInterval? {
        let delay = arrivedAt.timeIntervalSince(sentAt)
        return delay > 60 ? delay : nil
    }

    /// A link can point to a particular part of the incident. Keep that for opening it, and out of the thread.
    private var incident: Substring? { message.url?.absoluteString.prefix { $0 != "#" } }

    public var thread: String { incident.map { hash((pairing ?? "") + " " + $0) } ?? "" }

    func sameIncident(as other: Page) -> Bool {
        pairing == other.pairing && message.url != nil && incident == other.incident
    }

    /// A newer page about the same incident takes the place of the older one. Which is newer, the server's clock says: a
    /// push service can bring them in the wrong order. No server can do that to the pages of another one.
    func replaces(_ other: Page) -> Bool {
        (sentAt, arrivedAt) > (other.sentAt, other.arrivedAt) && sameIncident(as: other)
    }

    /// Firstline sends a new message as long as nobody acknowledges, so after a day nothing waits for this one.
    public func isWaiting(at now: Date) -> Bool { state == .waiting && now.timeIntervalSince(sentAt) < 86_400 }
}

/// The last pages, one file each, in a folder that the app shares with its extension. Two processes can work with it
/// at once without a lock, which matters because iOS stops an app that holds one while it's put to sleep.
public struct Inbox: Sendable {
    static let days = 30.0
    static let most = 100

    let folder: URL

    public init(_ folder: URL) {
        self.folder = folder
        try? FileManager.default.createDirectory(at: folder, withIntermediateDirectories: true)
        // A backup on another phone would be a list that nobody knows about.
        #if canImport(Darwin)
            var folder = folder
            var values = URLResourceValues()
            values.isExcludedFromBackup = true
            try? folder.setResourceValues(values)
        #endif
    }

    /// Newest first.
    public func all() -> [Page] {
        files().compactMap(read).sorted { ($0.sentAt, $0.arrivedAt, $0.id) > ($1.sentAt, $1.arrivedAt, $1.id) }
    }

    public func page(_ id: String) -> Page? { read(file(id)) }

    /// False when it's there already.
    @discardableResult
    func add(_ page: Page) throws -> Bool {
        let file = file(page.id)
        if page.id == Page.unreadable { try? FileManager.default.removeItem(at: file) }
        let new = folder.appending(path: "." + UUID().uuidString)
        try write(page, to: new)
        do {
            try FileManager.default.moveItem(at: new, to: file)
            return true
        } catch {
            try? FileManager.default.removeItem(at: new)
            if FileManager.default.fileExists(atPath: file.path) { return false }
            throw error
        }
    }

    @discardableResult
    public func change(_ id: String, _ change: (inout Page) -> Void) -> Page? {
        guard var page = page(id) else { return nil }
        let before = page
        change(&page)
        if page != before { try? write(page, to: file(id)) }
        return page
    }

    /// An acknowledgement settles the other pages that already wait for this incident. An ended link only settles itself.
    public func finish(_ page: Page, with state: Page.State, at now: Date) {
        change(page.id) { ($0.state, $0.pressedAt) = (state, nil) }
        guard case .acknowledged = state else { return }
        for other in all() where other.isWaiting(at: now) && page.sameIncident(as: other) {
            change(other.id) { ($0.state, $0.pressedAt) = (state, nil) }
        }
    }

    /// Opening an older page also clears the newer notification about that incident.
    public func about(_ page: Page) -> [Page] {
        all().filter { $0.id == page.id || $0.sameIncident(as: page) }
    }

    /// Takes out what's too old or too much.
    public func tidy(at now: Date) {
        var kept = 0
        for page in all() {
            if now.timeIntervalSince(page.arrivedAt) < Self.days * 86_400 {
                kept += 1
                if kept <= Self.most { continue }
                if let pressed = page.pressedAt, now.timeIntervalSince(pressed) < Acknowledging.patience { continue }
            }
            try? FileManager.default.removeItem(at: file(page.id))
        }
    }

    /// Everything from a server that this phone isn't paired with any more: nobody could acknowledge it.
    public func removeAll(from pairing: String) {
        for page in all() where page.pairing == pairing { try? FileManager.default.removeItem(at: file(page.id)) }
    }

    /// The message behind a notification. One that the extension couldn't open or save goes into the list here. Nil when
    /// there's none, or the phone is still locked.
    public func find(_ info: Arrival.Info, _ pairings: Pairings, at arrived: Date) -> Page? {
        if let page = info.page.flatMap(page) { return page }
        guard let sealed = info.sealed, let (message, pairing) = try? pairings.open(sealed),
            pairing?.isForgotten != true
        else { return nil }
        let found = Page(message, from: pairing, at: arrived)
        if message == .unreadable {
            // The extension could open it once, so it's from a server that this phone isn't paired with any more.
            guard info.page == nil else { return nil }
            if let latest = page(found.id), latest.arrivedAt >= arrived { return latest }
        }
        _ = try? add(found)
        return page(found.id) ?? found
    }

    private func file(_ id: String) -> URL { folder.appending(path: id + ".json") }

    private func files() -> [URL] {
        ((try? FileManager.default.contentsOfDirectory(at: folder, includingPropertiesForKeys: nil)) ?? [])
            .filter { $0.pathExtension == "json" }
    }

    private func read(_ file: URL) -> Page? {
        (try? Data(contentsOf: file)).flatMap { try? JSONDecoder().decode(Page.self, from: $0) }
    }

    private func write(_ page: Page, to file: URL) throws {
        // Like the keys: a page at night has to get in while the phone is locked.
        #if os(iOS)
            let options: Data.WritingOptions = [.atomic, .completeFileProtectionUntilFirstUserAuthentication]
        #else
            let options: Data.WritingOptions = .atomic
        #endif
        try JSONEncoder().encode(page).write(to: file, options: options)
    }
}

extension World {
    /// Asks how the pages stand that may still wait. A server that doesn't answer isn't asked about its others as well.
    public func refresh(_ inbox: Inbox) async {
        let pages = inbox.all().filter { $0.isWaiting(at: now()) }
        await withTaskGroup(of: Void.self) { group in
            for (_, pages) in Dictionary(grouping: pages, by: \.pairing) {
                group.addTask {
                    for page in pages {
                        guard let url = page.message.ackURL, inbox.page(page.id)?.state == .waiting else { continue }
                        switch await ask(.look(url)) {
                        case .acknowledged(let by): inbox.finish(page, with: .acknowledged(by: by), at: now())
                        case .ended(let message): inbox.finish(page, with: .ended(message), at: now())
                        case .again: return
                        default: break
                        }
                    }
                }
            }
        }
    }

    /// Says that a page arrived, if the extension couldn't. After a minute that's of no use any more.
    public func reportLate(_ inbox: Inbox) async {
        for page in inbox.all()
        where page.visible != false && !page.reported && now().timeIntervalSince(page.arrivedAt) < 60 {
            guard let url = page.message.arrivedURL else { continue }
            if case .again = await ask(.arrived(url)) { continue }
            inbox.change(page.id) { $0.reported = true }
        }
    }
}

extension World {
    /// Whether the test that was just asked for arrives within half a minute.
    public func testArrives(from pairing: Pairing, in inbox: Inbox, since start: Date) async -> Bool {
        while !Task.isCancelled {
            // The phone can wake up after the wait is over, with the test already there.
            if inbox.all().contains(where: {
                $0.pairing == pairing.id && $0.message.final && $0.message.loud && $0.visible != false
                    && $0.arrivedAt >= start && $0.arrivedAt.timeIntervalSince(start) <= 30
            }) {
                return true
            }
            if now().timeIntervalSince(start) >= 30 { break }
            await wait(0.5)
        }
        return false
    }
}

/// A notification that's on the screen, and the page that it's about.
public struct Notice: Equatable, Sendable {
    public let id: String
    let page: String?

    public init(id: String, page: String?) { (self.id, self.page) = (id, page) }

    public static func about(_ pages: [Page], _ notices: [Notice]) -> [String] {
        notices.filter { notice in pages.contains { $0.id == notice.page } }.map(\.id)
    }

    /// Those that say nothing new: a newer page is about the same incident, or the page is over.
    public static func outdated(_ notices: [Notice], _ pages: [Page]) -> [String] {
        notices.filter { notice in
            guard let page = pages.first(where: { $0.id == notice.page }) else { return false }
            switch page.state {
            case .acknowledged, .ended: return true
            case .none, .waiting: return pages.contains { $0.replaces(page) }
            }
        }.map(\.id)
    }
}
