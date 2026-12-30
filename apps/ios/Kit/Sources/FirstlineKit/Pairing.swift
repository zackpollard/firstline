import Foundation

/// One server that this phone gets pages from, and everything it takes to be reached. All of it is secret.
///
/// A newer app reads what an older one saved, so a field that's added here has to be optional.
public struct Pairing: Codable, Equatable, Identifiable, Sendable {
    /// Random. It says nothing about the server, because notifications carry it.
    public let id: String
    public var server: ServerAddress
    /// `dev_…`, for this phone's own channel.
    var key: String
    var keys: PhoneKeys
    var push: PushAddress
    /// What the push address was made with, as a hash. See `Registration`.
    var madeWith: String
    public var name: String
    public var owner: String
    public var enabled: Bool
    public var urgentOnly: Bool
    /// Why Firstline's last message didn't go out.
    public var problem: String
    /// Paired again since. It's removed as soon as the server lets it go, and until then its pages still arrive.
    public var leaving = false
    /// Somebody gave up on a server that didn't answer. It's leaving as well, and until it lets the phone go, its pages
    /// have to be told from rubbish, or each of them would ring.
    var forgotten: Bool?
    public var isForgotten: Bool { forgotten == true }
    /// The version of the app that the server knows about.
    var told: String
    var renewedAt: Date?
    /// The last time the server said how things are.
    public var checkedAt: Date
    var triedAt: Date?
    /// How often in a row it didn't work.
    var failures = 0

    mutating func take(_ channel: Channel) {
        (name, owner) = (channel.name, channel.owner)
        (enabled, urgentOnly, problem) = (channel.enabled, channel.urgentOnly, channel.problem)
    }

    /// The server hasn't answered for three days. Pages can still arrive: they don't need the phone to reach it.
    public func isSilent(at now: Date) -> Bool { now.timeIntervalSince(checkedAt) > 3 * 86_400 }
}

/// A push address and keys that a server may already know, because its answer got lost on the way.
struct Attempt: Codable, Equatable, Sendable {
    var server: ServerAddress
    var keys: PhoneKeys
    var push: PushAddress
    var madeWith: String
}

/// What the relay is told about this phone. When something in it changes, every server needs a new address.
public struct Registration: Equatable, Sendable {
    let token: String
    let critical: Bool
    let sandbox: Bool
    let relay: URL

    public init(token: Data, critical: Bool, sandbox: Bool, relay: URL) {
        (self.token, self.critical, self.sandbox, self.relay) = (token.hexadecimal, critical, sandbox, relay)
    }

    /// Apple asks apps not to store the token, so this is what they keep to notice a change.
    var fingerprint: String { hash("\(token) \(critical) \(sandbox) \(relay.absoluteString)") }

    func call(pushKey: String) -> Call? {
        .register(relay, Call.Register(token: token, key: pushKey, critical: critical, sandbox: sandbox))
    }

    /// Whether Apple's sandbox has the token, which is so for a build that Xcode installed. `profile` is the app's
    /// `embedded.mobileprovision`. Builds from TestFlight and the App Store have none.
    public static func isSandbox(profile: Data?) -> Bool {
        guard let profile, let start = profile.range(of: Data("<?xml".utf8)),
            let end = profile.range(of: Data("</plist>".utf8), in: start.lowerBound..<profile.endIndex),
            let plist = try? PropertyListSerialization.propertyList(
                from: Data(profile[start.lowerBound..<end.upperBound]), format: nil),
            let rights = (plist as? [String: Any])?["Entitlements"] as? [String: Any]
        else { return false }
        return rights["aps-environment"] as? String == "development"
    }
}

/// The servers this phone is paired with, in the vault. Only the app writes them, and the extension reads.
public struct Pairings: Sendable {
    private let vault: any Vault
    private static let attempt = "attempt"
    private static let writing = NSLock()

    public init(_ vault: any Vault) { self.vault = vault }

    /// Throws while the phone is locked after a restart. An entry that can't be read is left alone.
    public func all() throws -> [Pairing] {
        try vault.all().filter { $0.key != Self.attempt }.values
            .compactMap { try? JSONDecoder().decode(Pairing.self, from: $0) }
            .sorted { ($0.server.shown, $0.id) < ($1.server.shown, $1.id) }
    }

    func add(_ pairing: Pairing) throws { try vault.set(pairing.id, to: JSONEncoder().encode(pairing)) }

    /// Changes what's there now, which may be newer than what the caller has. Nil when it was removed in the meantime.
    @discardableResult
    func change(_ id: String, _ change: (inout Pairing) -> Void) throws -> Pairing? {
        try Self.writing.withLock {
            guard var pairing = try all().first(where: { $0.id == id }) else { return nil }
            let before = pairing
            change(&pairing)
            if pairing != before { try add(pairing) }
            return pairing
        }
    }

    public func remove(_ id: String) throws { try Self.writing.withLock { try vault.remove(id) } }

    /// For an app that was deleted and installed again: the keychain outlives it, and nobody expects that.
    public func removeAll() throws { for name in try vault.all().keys { try vault.remove(name) } }

    func attempt(for server: ServerAddress) throws -> Attempt? {
        let saved = try vault.all()[Self.attempt].flatMap { try? JSONDecoder().decode(Attempt.self, from: $0) }
        return saved?.server == server ? saved : nil
    }

    func keep(_ attempt: Attempt?) throws {
        guard let attempt else { return try vault.remove(Self.attempt) }
        try vault.set(Self.attempt, to: JSONEncoder().encode(attempt))
    }

    /// Whatever may open a message: each server's keys, and those a server may know although its answer got lost.
    func openers() throws -> [(keys: PhoneKeys, pairing: Pairing?)] {
        let attempt = try vault.all()[Self.attempt].flatMap { try? JSONDecoder().decode(Attempt.self, from: $0) }
        return try all().map { ($0.keys, $0) } + (attempt.map { [($0.keys, nil)] } ?? [])
    }

    /// Unseals a message, and says whose it is. Throws while the keys can't be read.
    func open(_ sealed: String?, localhost: Bool = Build.takesLocalhost) throws -> (Message, Pairing?) {
        let openers = try openers()
        guard let sealed = sealed.flatMap({ Data(base64URL: $0) }) else { return (.unreadable, nil) }
        for (keys, pairing) in openers {
            if let text = keys.open(sealed) { return (Message(text, localhost: localhost) ?? .unreadable, pairing) }
        }
        return (.unreadable, nil)
    }
}
