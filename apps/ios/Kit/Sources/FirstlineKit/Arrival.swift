import Foundation

/// What happens between Apple's fixed text and the screen. The extension calls it for every push.
public struct Arrival: Sendable {
    /// How it looks and sounds.
    public struct Shown: Equatable, Sendable {
        public enum Sound: Equatable, Sendable {
            /// As loud as the relay marked it, which is as loud as the phone allows.
            case loud
            case normal
            case none
        }

        public enum Buttons: String, Sendable, CaseIterable {
            /// Acknowledge, and open it.
            case page
            /// Open it.
            case word
        }

        public var title: String
        /// The server, for people who are paired with several.
        public var subtitle = ""
        public var body: String
        public var sound = Sound.loud
        public var buttons: Buttons?
        /// Messages about one incident belong together.
        public var thread = ""
        /// What the app needs when somebody presses something.
        public var info = Info()

        public static let unreadable = Shown(title: Message.unreadable.title, body: Message.unreadable.body)

        /// The server still sends pages, but nobody here wants them. All that helps is to delete the phone there.
        static func forgotten(_ pairing: Pairing) -> Shown {
            Shown(title: Words.forgottenTitle, body: Words.forgottenMeaning(pairing.server.shown), sound: .none)
        }
    }

    /// Travels with a notification, and leads back to its message. See `Inbox.find`.
    ///
    /// There are no addresses in it. A notification that iOS shows without the extension has whatever the relay put
    /// there, and only a paired server may say where the app goes.
    public struct Info: Equatable, Sendable {
        public var page: String?
        /// For when the list doesn't have the page: it couldn't be written, or nothing could be read yet.
        public var sealed: String?

        public init(page: String? = nil, sealed: String? = nil) { (self.page, self.sealed) = (page, sealed) }

        /// From what the extension saved, or from what came if the extension didn't run.
        public init(_ saved: [AnyHashable: Any]) {
            self.init(page: saved["page"] as? String, sealed: saved["sealed"] as? String ?? Arrival.sealed(in: saved))
        }

        public var saved: [String: String] { ["page": page, "sealed": sealed].compactMapValues { $0 } }
    }

    /// iOS gives an extension half a minute. The page is on the screen after this long, whatever is unfinished.
    public static let deadline = 8.0

    let world: World
    let pairings: Pairings
    let inbox: Inbox
    /// Notifications are allowed. Without that, nothing may be reported: then the next step comes sooner.
    let visible: Bool
    var localhost = Build.takesLocalhost

    public init(world: World, pairings: Pairings, inbox: Inbox, visible: Bool) {
        (self.world, self.pairings, self.inbox, self.visible) = (world, pairings, inbox, visible)
    }

    /// The sealed message in what Apple brings.
    public static func sealed(in payload: [AnyHashable: Any]) -> String? {
        (payload["firstline"] as? [String: Any])?["sealed"] as? String
    }

    /// `soFar` gets what can be shown already, for when the time runs out.
    public func show(_ sealed: String?, soFar: @Sendable (Shown) -> Void) async -> Shown {
        var unknown = Shown.unreadable
        unknown.info.sealed = sealed
        soFar(unknown)
        // After a restart, neither the keys nor the list can be read until the phone is unlocked. The app does it then.
        guard let (message, pairing) = try? pairings.open(sealed, localhost: localhost) else { return unknown }
        if let pairing, pairing.isForgotten { return .forgotten(pairing) }
        var page = Page(message, from: pairing, at: world.now())
        page.visible = visible
        guard message != .unreadable else {
            _ = try? inbox.add(page)
            return .unreadable
        }
        var shown = Shown(
            title: message.title, body: message.body, sound: message.loud ? .loud : .normal,
            buttons: message.ackURL == nil ? .word : .page)
        shown.thread = page.thread
        shown.info = Info(page: page.id, sealed: sealed)
        if let pairing, severalServers { shown.subtitle = pairing.server.shown }
        soFar(shown)

        // An extension can't leave a message out. The second time, it comes without a sound, and so does an older page
        // that comes after a newer one about the same incident.
        let new = (try? inbox.add(page)) ?? true
        let late = inbox.all().contains { $0.replaces(page) }
        if !new || late { shown.sound = .none }
        inbox.tidy(at: world.now())
        if new, !late, let ack = message.ackURL, let sent = message.sentAt, page.arrivedAt.timeIntervalSince(sent) > 120
        {
            await look(ack, page, &shown)
        }
        soFar(shown)
        if visible, let url = message.arrivedURL, new || inbox.page(page.id)?.reported == false {
            if await report(url) { inbox.change(page.id) { $0.reported = true } }
        }
        return shown
    }

    private var severalServers: Bool {
        Set((try? pairings.all().filter { !$0.isForgotten }.map(\.server)) ?? []).count > 1
    }

    /// An old page may be long over. If so, it's shown without a sound, with what became of it.
    private func look(_ url: URL, _ page: Page, _ shown: inout Shown) async {
        switch await world.ask(.look(url, patience: 5)) {
        case .acknowledged(let by):
            inbox.finish(page, with: .acknowledged(by: by), at: world.now())
            (shown.title, shown.body) = (Words.acknowledged(by: by), page.message.title)
        case .ended(let message):
            inbox.finish(page, with: .ended(message), at: world.now())
            shown.body = message
        default: return
        }
        (shown.sound, shown.buttons) = (.none, .word)
    }

    /// Whether it needs no other try. It takes 3 seconds at most, because the page isn't on the screen yet.
    private func report(_ url: URL) async -> Bool {
        let end = world.now().addingTimeInterval(3)
        while true {
            let outcome = await world.ask(.arrived(url, patience: max(1, end.timeIntervalSince(world.now()))))
            guard case .again = outcome else { return true }
            guard end.timeIntervalSince(world.now()) > 2 else { return false }
            await world.wait(2)
        }
    }
}
