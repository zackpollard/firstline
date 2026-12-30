import Foundation

/// What a request is for. What an answer means depends on it.
public enum Purpose: Sendable, CaseIterable {
    case server, pair, channel, update, unpair, test, acknowledge, look, arrived, register

    /// These carry the key of this phone, so only they can find out that it isn't paired any more.
    var hasKey: Bool { [.channel, .update, .unpair, .test].contains(self) }
    var isAboutPage: Bool { self == .acknowledge || self == .look }
}

public struct Answer: Equatable, Sendable {
    let status: Int
    let body: Data
    /// Seconds, from `Retry-After`.
    let retryAfter: TimeInterval?

    public init(status: Int, body: Data, retryAfter: TimeInterval? = nil) {
        (self.status, self.body, self.retryAfter) = (status, body, retryAfter)
    }
}

/// Where a server sends its pages for this phone.
public struct PushAddress: Codable, Equatable, Sendable {
    public var endpoint: String
    /// The server's key that this address was made with. No other server can use it.
    public var pushKey: String

    public init(endpoint: String, pushKey: String) {
        (self.endpoint, self.pushKey) = (endpoint, pushKey)
    }
}

/// How this phone's channel is in Firstline.
public struct Channel: Equatable, Sendable {
    var name: String
    var owner: String
    var pushKey: String
    var endpointHash: String
    var enabled: Bool
    var urgentOnly: Bool
    var problem: String
}

/// What a good answer says. Which of these it has depends on the purpose.
public struct Good: Equatable, Sendable {
    var channel: Channel?
    /// Only after pairing.
    var key: String?
    /// About the server.
    var pushKey: String?
    /// From the relay.
    var endpoint: String?
}

/// What the app does with an answer: the tables of docs/apps.md, from top to bottom.
public enum Outcome: Equatable, Sendable {
    case goOn(Good)
    /// The channel needs this phone's address again. `same` means that the one it has is fine.
    case renew(Good, same: Bool)
    case off(Good)
    case acknowledged(by: String?)
    case waiting
    case ended(String)
    case unpaired
    case show(error: String, message: String)
    /// No answer, or one that isn't from Firstline and says nothing. `message` is there if it was Firstline after all.
    case again(after: TimeInterval?, message: String?)
    case stop

    public init(_ answer: Answer?, to purpose: Purpose, phone: PushAddress? = nil) {
        self = answer.map { Self.decide($0, purpose, phone) } ?? .again(after: nil, message: nil)
    }

    private static func decide(_ answer: Answer, _ purpose: Purpose, _ phone: PushAddress?) -> Outcome {
        let unknown = Outcome.again(after: nil, message: nil)
        if purpose == .arrived {
            if answer.status == 204 { return .goOn(Good()) }
            return (400..<500).contains(answer.status) && answer.status != 429 ? .stop : unknown
        }
        guard let json = JSON.object(in: answer.body) else { return unknown }
        if (200..<300).contains(answer.status) { return good(json, purpose, phone) ?? unknown }
        guard answer.status >= 400, let error = json.filled("error"), let message = json.text("message") else {
            return unknown
        }
        switch error {
        case "unpaired" where purpose.hasKey: return .unpaired
        case "ended" where purpose.isAboutPage: return .ended(message)
        case "push": return .show(error: error, message: message)
        default: break
        }
        if answer.status == 429 || answer.status >= 500 || answer.status == 409 && purpose != .unpair {
            return .again(after: answer.retryAfter, message: message)
        }
        return .show(error: error, message: message)
    }

    /// Nil when it lacks a field that a good answer always has. Then it's from something in between.
    private static func good(_ json: JSON, _ purpose: Purpose, _ phone: PushAddress?) -> Outcome? {
        switch purpose {
        case .server:
            return json.filled("pushKey").map { .goOn(Good(pushKey: $0)) }
        case .register:
            return json.filled("endpoint").map { .goOn(Good(endpoint: $0)) }
        case .unpair, .arrived:
            return .goOn(Good())
        case .acknowledge, .look:
            return json.filled("status").map { $0 == "acknowledged" ? .acknowledged(by: json.filled("by")) : .waiting }
        case .pair, .channel, .update, .test:
            guard let pushKey = json.filled("pushKey"), let hashed = json.filled("endpointHash"),
                let enabled = json.bool("enabled"), purpose != .pair || json.filled("key") != nil
            else { return nil }
            let channel = Channel(
                name: json.text("name") ?? "", owner: json.text("owner") ?? "", pushKey: pushKey,
                endpointHash: hashed, enabled: enabled, urgentOnly: json.bool("urgentOnly") ?? false,
                problem: json.text("problem") ?? "")
            let good = Good(channel: channel, key: json.filled("key"))
            if let phone {
                let fine = channel.problem.isEmpty && pushKey == phone.pushKey
                if !fine || hashed != hash(phone.endpoint) { return .renew(good, same: fine) }
            }
            return enabled ? .goOn(good) : .off(good)
        }
    }

    /// Of a good answer about the channel, whatever has to be done about it.
    var good: Good? {
        switch self {
        case .goOn(let good), .renew(let good, _), .off(let good): good
        default: nil
        }
    }
}
