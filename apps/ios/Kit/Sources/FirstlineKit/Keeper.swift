import Foundation

/// Finds out whether each server still knows how to reach this phone, and repairs what can be repaired.
public actor Keeper {
    /// Something that people have to hear about, because the phone no longer does what they count on.
    public struct Lost: Equatable, Sendable {
        public let server: String
    }

    private let world: World
    private let pairings: Pairings
    private let inbox: Inbox
    private let version: String
    /// Only one check at a time, or two of them would give a server two addresses.
    private var last: Task<[Lost], Never>?

    public init(world: World, pairings: Pairings, inbox: Inbox, version: String) {
        (self.world, self.pairings, self.inbox, self.version) = (world, pairings, inbox, version)
    }

    /// `phone` is nil while Apple hasn't given a token. `opened` means that somebody is looking at the app.
    public func check(_ phone: Registration?, opened: Bool) async -> [Lost] {
        let before = last
        let next = Task {
            _ = await before?.value
            var lost: [Lost] = []
            for pairing in (try? pairings.all()) ?? [] {
                if let one = await check(pairing, phone, opened: opened) { lost.append(one) }
            }
            return lost
        }
        last = next
        return await next.value
    }

    /// When the next check in the background is due.
    static func next(_ pairing: Pairing) -> Date {
        let pauses: [TimeInterval] = [86_400, 60, 5 * 60, 15 * 60, 60 * 60]
        let pause = pairing.failures < pauses.count ? pauses[pairing.failures] : 86_400
        return (pairing.triedAt ?? .distantPast).addingTimeInterval(pause)
    }

    /// The earliest of all servers. Nil without any.
    public func next() -> Date? {
        // A locked keychain is no reason to cancel the next check.
        guard let all = try? pairings.all() else { return world.now().addingTimeInterval(15 * 60) }
        return all.map(Self.next).min()
    }

    private func check(_ pairing: Pairing, _ phone: Registration?, opened: Bool) async -> Lost? {
        let now = world.now()
        let changed = phone.map { $0.fingerprint != pairing.madeWith } ?? false
        let due =
            opened && !pairing.leaving
            ? (pairing.triedAt ?? .distantPast).addingTimeInterval(15 * 60) : Self.next(pairing)
        guard now >= due || changed && !pairing.leaving else { return nil }
        if pairing.leaving {
            await Self.letGo(pairing, world, pairings)
            return nil
        }
        var pairing = pairing
        if let moved = await newAddress(of: pairing) {
            pairing = (try? pairings.change(pairing.id) { $0.server = moved }) ?? pairing
        }
        // A phone with another token gets nothing at its old address, so that can't wait for the server to notice.
        if changed, let phone, let push = await register(phone, pushKey: pairing.push.pushKey) {
            pairing =
                (try? pairings.change(pairing.id) { ($0.push, $0.madeWith) = (push, phone.fingerprint) }) ?? pairing
            return await settle(await tell(pairing), pairing, now)
        }
        let trouble = changed ? Words.noRelay : nil
        let outcome =
            pairing.told == version
            ? await world.ask(.channel(pairing.server, key: pairing.key), phone: pairing.push) : await tell(pairing)
        guard case .renew(let good, let same) = outcome, let channel = good.channel,
            pairing.renewedAt.map({ now.timeIntervalSince($0) >= 3600 || now < $0 }) ?? true
        else {
            // Its address still has to be replaced, so the next try shouldn't wait for a day.
            return await settle(outcome, pairing, now, trouble: trouble)
        }
        if !same {
            guard let phone, let push = await register(phone, pushKey: channel.pushKey) else {
                return await settle(outcome, pairing, now, trouble: phone == nil ? Words.noToken : Words.noRelay)
            }
            // Saved before the server hears of it. If its answer gets lost, the next check sees that they differ.
            pairing =
                (try? pairings.change(pairing.id) { ($0.push, $0.madeWith) = (push, phone.fingerprint) }) ?? pairing
        }
        pairing = (try? pairings.change(pairing.id) { $0.renewedAt = now }) ?? pairing
        return await settle(await tell(pairing), pairing, now, trouble: same ? trouble : nil)
    }

    private func register(_ phone: Registration, pushKey: String) async -> PushAddress? {
        guard case .goOn(let good) = await world.ask(phone.call(pushKey: pushKey)), let endpoint = good.endpoint else {
            return nil
        }
        return PushAddress(endpoint: endpoint, pushKey: pushKey)
    }

    /// Gives the server this phone's address and the version of the app.
    private func tell(_ pairing: Pairing) async -> Outcome {
        let body = Call.Update(version: version, subscription: .init(pairing.push, pairing.keys))
        let outcome = await world.ask(.update(pairing.server, key: pairing.key, body), phone: pairing.push)
        if outcome.good != nil { _ = try? pairings.change(pairing.id) { $0.told = version } }
        return outcome
    }

    /// Writes down what the server said. `trouble` is why this phone has no address that works, although the server
    /// answered. It has to be tried again, and people have to see it: pages may not arrive until then.
    private func settle(_ outcome: Outcome, _ pairing: Pairing, _ now: Date, trouble: String? = nil) async -> Lost? {
        if outcome == .unpaired {
            try? pairings.remove(pairing.id)
            return Lost(server: pairing.server.shown)
        }
        _ = try? pairings.change(pairing.id) {
            $0.triedAt = now
            switch outcome {
            case .goOn(let good), .renew(let good, _), .off(let good):
                if let channel = good.channel { $0.take(channel) }
                $0.checkedAt = now
                $0.failures = trouble != nil ? $0.failures + 1 : 0
            case .show(_, let message):
                // Trying again wouldn't help. Whoever opens the app sees it.
                $0.problem = message
                $0.failures = 0
            default: $0.failures += 1
            }
            if let trouble, $0.problem.isEmpty { $0.problem = trouble }
        }
        return nil
    }

    /// A Firstline that moved says so by itself: the links in its messages lead to its new address. Only the server can
    /// have sealed that message, so asking there gives the key to nobody else.
    private func newAddress(of pairing: Pairing) async -> ServerAddress? {
        guard let latest = inbox.all().first(where: { $0.pairing == pairing.id && $0.message.arrivedURL != nil }),
            let address = latest.message.arrivedURL.flatMap({ ServerAddress(of: $0) }), address != pairing.server,
            await world.ask(.channel(address, key: pairing.key), phone: pairing.push).good != nil
        else { return nil }
        return address
    }

    /// Removes a channel that nobody needs any more. False when the server doesn't let it go yet.
    @discardableResult
    static func letGo(_ pairing: Pairing, _ world: World, _ pairings: Pairings) async -> Bool {
        switch await world.ask(.unpair(pairing.server, key: pairing.key)) {
        case .goOn, .unpaired:
            return (try? pairings.remove(pairing.id)) != nil
        default:
            _ = try? pairings.change(pairing.id) { $0.triedAt = world.now() }
            return false
        }
    }

    /// Removes this phone in Firstline, because somebody asked for it. Nil when that's done, and otherwise why not.
    public func unpair(_ pairing: Pairing) async -> Unpaired {
        switch await world.askNow(.unpair(pairing.server, key: pairing.key)) {
        case .goOn, .unpaired: return (try? pairings.remove(pairing.id)) != nil ? .done : .refused(Words.phoneLocked)
        case .show(_, let message): return .refused(message)
        default: return .noAnswer
        }
    }

    public enum Unpaired: Equatable, Sendable {
        case done
        case refused(String)
        /// It can still be forgotten here. Then it also has to be removed in Firstline.
        case noAnswer
    }

    /// For a server that doesn't answer. It goes on sending until it hears that this phone is gone, so the check tells it
    /// once a day.
    public func forget(_ pairing: Pairing) throws {
        try pairings.change(pairing.id) {
            ($0.leaving, $0.forgotten, $0.triedAt, $0.failures) = (true, true, world.now(), 0)
        }
    }
}
