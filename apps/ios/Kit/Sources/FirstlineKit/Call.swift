import Foundation

/// One request. docs/apps.md has all of them.
public struct Call: Equatable, Sendable {
    public let purpose: Purpose
    public let method: String
    public let url: URL
    /// Goes along as a bearer token. Only requests about this phone's own channel have it.
    public var key: String?
    public var body: Data?
    /// How long to wait for the answer.
    public var patience: TimeInterval = 10

    public static let version = 1

    static func server(_ address: ServerAddress) -> Call? {
        address.call(.server, "GET", "server")
    }

    static func pair(_ address: ServerAddress, _ body: Pair) -> Call? {
        address.call(.pair, "POST", "pair", body: body)
    }

    static func channel(_ address: ServerAddress, key: String) -> Call? {
        address.call(.channel, "GET", "channel", key: key)
    }

    static func update(_ address: ServerAddress, key: String, _ body: Update) -> Call? {
        address.call(.update, "PUT", "channel", key: key, body: body)
    }

    static func unpair(_ address: ServerAddress, key: String) -> Call? {
        address.call(.unpair, "DELETE", "channel", key: key)
    }

    static func test(_ address: ServerAddress, key: String) -> Call? {
        var call = address.call(.test, "POST", "test", key: key)
        // Firstline waits for the push service itself.
        call?.patience = 20
        return call
    }

    public static func acknowledge(_ url: URL) -> Call { Call(purpose: .acknowledge, method: "POST", url: url) }

    static func look(_ url: URL, patience: TimeInterval = 10) -> Call {
        Call(purpose: .look, method: "GET", url: url, patience: patience)
    }

    static func arrived(_ url: URL, patience: TimeInterval = 10) -> Call {
        Call(purpose: .arrived, method: "POST", url: url, patience: patience)
    }

    static func register(_ relay: URL, _ body: Register) -> Call? {
        Call(purpose: .register, method: "POST", url: relay.appending(path: "register"), body: encoded(body))
    }

    struct Subscription: Encodable, Equatable {
        struct Keys: Encodable, Equatable { let p256dh, auth: String }
        let endpoint: String
        let keys: Keys

        init(_ push: PushAddress, _ keys: PhoneKeys) {
            endpoint = push.endpoint
            self.keys = Keys(p256dh: keys.publicKey.base64URL, auth: keys.auth.base64URL)
        }
    }

    struct Pair: Encodable {
        let v = Call.version
        let code, name: String
        let platform = "ios"
        let version: String
        let subscription: Subscription
    }

    struct Update: Encodable {
        let v = Call.version
        let platform = "ios"
        let version: String
        var subscription: Subscription?
    }

    struct Register: Encodable {
        let v = Call.version
        let token, key: String
        let critical, sandbox: Bool
    }
}

private func encoded(_ body: some Encodable) -> Data? {
    let encoder = JSONEncoder()
    encoder.outputFormatting = [.sortedKeys, .withoutEscapingSlashes]
    return try? encoder.encode(body)
}

extension ServerAddress {
    fileprivate func call(
        _ purpose: Purpose, _ method: String, _ path: String, key: String? = nil, body: (any Encodable)? = nil
    ) -> Call? {
        url.map {
            Call(
                purpose: purpose, method: method, url: $0.appending(path: "device/" + path), key: key,
                body: body.flatMap { encoded($0) })
        }
    }
}
