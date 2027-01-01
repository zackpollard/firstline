#if DEBUG
    import Foundation

    /// Made-up servers and pages, for pictures of the screens and for trying them without a Firstline.
    public enum Demo {
        public static func pairings(at now: Date) throws -> Pairings {
            let pairings = Pairings(MemoryVault())
            for (server, owner, enabled) in [
                ("firstline.example.com", "Ada", true), ("work.example.com", "Ada", false),
            ] {
                guard let address = ServerAddress("https://" + server) else { continue }
                try pairings.add(
                    Pairing(
                        id: server, server: address, key: "dev_demo", keys: PhoneKeys(),
                        push: PushAddress(endpoint: "https://push.example.com/p/demo", pushKey: "demo"), madeWith: "",
                        name: "iPhone", owner: owner, enabled: enabled, urgentOnly: false, problem: "", told: "1.0",
                        checkedAt: now, triedAt: now))
            }
            return pairings
        }

        public static func inbox(at now: Date) throws -> Inbox {
            let inbox = Inbox(FileManager.default.temporaryDirectory.appending(path: "demo-" + UUID().uuidString))
            let from = try pairings(at: now).all().first
            let pages: [(String, String, TimeInterval, TimeInterval, Page.State)] = [
                ("Photos is down", "Photos is marked critical and has been down for 13 minutes.", 240, 1, .waiting),
                (
                    "A question about backups", "May the copies from last year go? They fill the disk.", 5400, 1,
                    .acknowledged(by: "Grace")
                ),
                (
                    "Mail is slow", "Messages take more than a minute.", 30_000, 780,
                    .ended("The incident was resolved.")
                ),
                ("Firstline test", "An urgent page comes like this, just as loud.", 90_000, 1, .none),
            ]
            for (index, (title, body, ago, delay, state)) in pages.enumerated() {
                let sent = now.addingTimeInterval(-ago)
                let ack = state == .none ? nil : URL(string: "https://firstline.example.com/ack/\(index)")
                var page = Page(
                    Message(
                        title: title, body: body,
                        url: URL(string: "https://firstline.example.com/app/incidents/\(index)"),
                        ackURL: ack, sentAt: sent, final: ack == nil),
                    from: from, at: sent.addingTimeInterval(delay))
                (page.state, page.reported) = (state, true)
                try inbox.add(page)
            }
            return inbox
        }
    }

    /// The keychain of a demo and of the tests.
    final class MemoryVault: Vault, @unchecked Sendable {
        struct Locked: Error {}

        private let lock = NSLock()
        private var items: [String: Data] = [:]
        /// As after a restart, until the phone is unlocked.
        var locked = false

        private func open<T>(_ body: () -> T) throws -> T {
            try lock.withLock {
                if locked { throw Locked() }
                return body()
            }
        }
        func all() throws -> [String: Data] { try open { items } }
        func set(_ name: String, to data: Data) throws { try open { items[name] = data } }
        func remove(_ name: String) throws { try open { items[name] = nil } }
    }
#endif
