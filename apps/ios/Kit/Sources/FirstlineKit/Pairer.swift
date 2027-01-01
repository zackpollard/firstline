import Foundation

/// Pairs this phone with a server, once the person has agreed to it.
public struct Pairer: Sendable {
    /// What to tell the person. `newCode` means that this code won't work any more.
    public struct Failed: Error, Equatable {
        public let message: String
        public let newCode: Bool

        public init(message: String, newCode: Bool = false) { (self.message, self.newCode) = (message, newCode) }
    }

    let world: World
    let pairings: Pairings
    let version: String

    public init(world: World, pairings: Pairings, version: String) {
        (self.world, self.pairings, self.version) = (world, pairings, version)
    }

    public func pair(_ link: PairingLink, name: String, phone: Registration) async throws -> Pairing {
        let pushKey: String
        switch await world.askNow(.server(link.server)) {
        case .goOn(let good): pushKey = good.pushKey ?? ""
        case let other: throw Failed(other)
        }
        let attempt = try await address(at: link.server, pushKey: pushKey, phone: phone)
        // Before the server hears of it: if its answer gets lost, a page can already be on its way.
        try pairings.keep(attempt)

        let body = Call.Pair(
            code: link.code, name: name, version: version, subscription: .init(attempt.push, attempt.keys))
        let outcome = await world.askNow(.pair(link.server, body), phone: attempt.push)
        guard let good = outcome.good, let key = good.key, let channel = good.channel else { throw Failed(outcome) }

        var pairing = Pairing(
            id: UUID().uuidString.lowercased(), server: link.server, key: key, keys: attempt.keys, push: attempt.push,
            madeWith: attempt.madeWith, name: "", owner: "", enabled: true, urgentOnly: false, problem: "",
            told: version, checkedAt: world.now(), triedAt: world.now())
        pairing.take(channel)
        let before = try pairings.all().filter { $0.server == link.server }
        try pairings.add(pairing)
        try pairings.keep(nil)
        // Without this, the phone would get the pages of whoever paired it before as well.
        for old in before {
            try pairings.change(old.id) { $0.leaving = true }
            await Keeper.letGo(old, world, pairings)
        }
        return pairing
    }

    /// The one from last time if the server may know it already. Then it recognises the phone and doesn't make a second
    /// channel.
    private func address(at server: ServerAddress, pushKey: String, phone: Registration) async throws -> Attempt {
        if let last = try pairings.attempt(for: server), last.push.pushKey == pushKey,
            last.madeWith == phone.fingerprint
        {
            return last
        }
        switch await world.askNow(phone.call(pushKey: pushKey)) {
        case .goOn(let good):
            return Attempt(
                server: server, keys: PhoneKeys(), push: PushAddress(endpoint: good.endpoint ?? "", pushKey: pushKey),
                madeWith: phone.fingerprint)
        case .show(_, let message): throw Failed(message: message)
        case .again(_, let message): throw Failed(message: message ?? Words.noRelay)
        default: throw Failed(message: Words.noRelay)
        }
    }

    /// Sends a test. Nil when it's on its way, and otherwise what's in the way.
    public func test(_ pairing: Pairing) async -> String? {
        let outcome = await world.askNow(.test(pairing.server, key: pairing.key), phone: pairing.push)
        switch outcome {
        case .renew, .show(error: "push", message: _):
            // The next test should find an address that works, so the check has to come before tomorrow.
            _ = try? pairings.change(pairing.id) { $0.triedAt = nil }
        default: break
        }
        return switch outcome {
        case .goOn, .renew: nil
        case .off: Words.switchedOff(pairing.server.shown)
        case .unpaired: Words.unpaired(pairing.server.shown)
        case let other: Failed(other).message
        }
    }
}

extension Pairer.Failed {
    init(_ outcome: Outcome) {
        switch outcome {
        case .show(let error, let message): self.init(message: message, newCode: error == "code")
        case .again(_, let message): self.init(message: message ?? Words.noAnswer)
        default: self.init(message: Words.noAnswer)
        }
    }
}
