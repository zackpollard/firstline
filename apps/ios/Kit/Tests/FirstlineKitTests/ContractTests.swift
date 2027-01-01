import Foundation
import Testing

@testable import FirstlineKit

/// The examples in apps/contract. The server, the relay and the other app read the same files.
struct ContractTests {
    struct Link: Decodable { let name, link: String; let server, code, error: String? }

    @Test func pairingLinks() throws {
        let examples = try JSONDecoder().decode([Link].self, from: file("contract/pairing-links.json"))
        #expect(examples.count >= 13)
        for example in examples {
            let read = Result { () throws(PairingLink.Refused) in try PairingLink(example.link) }
            switch read {
            case .success(let link):
                #expect(link.server.text == example.server, "\(example.name)")
                #expect(link.code == example.code, "\(example.name)")
            case .failure(let refused): #expect(refused.rawValue == example.error, "\(example.name)")
            }
        }
    }

    struct Shows: Decodable {
        let title, body: String
        let url, ackUrl, arrivedUrl, sentAt: String?
        let urgent, loud, final: Bool
    }
    struct Text: Decodable { let name, text: String; let shows: Shows }

    @Test func messages() throws {
        let examples = try JSONDecoder().decode([Text].self, from: file("contract/messages.json"))
        #expect(examples.count >= 10)
        for example in examples {
            let message = Message(Data(example.text.utf8)) ?? .unreadable
            let shows = example.shows
            #expect(message.title == shows.title, "\(example.name)")
            #expect(message.body == shows.body, "\(example.name)")
            #expect(message.url?.absoluteString == shows.url, "\(example.name)")
            #expect(message.ackURL?.absoluteString == shows.ackUrl, "\(example.name)")
            #expect(message.arrivedURL?.absoluteString == shows.arrivedUrl, "\(example.name)")
            #expect(message.sentAt == moment(shows.sentAt), "\(example.name)")
            #expect((message.sentAt == nil) == (shows.sentAt == nil), "\(example.name)")
            #expect(message.urgent == shows.urgent, "\(example.name)")
            #expect(message.loud == shows.loud, "\(example.name)")
            #expect(message.final == shows.final, "\(example.name)")
        }
    }

    struct Sealed: Decodable {
        let name, `private`, `public`, auth: String
        let sealed: String
        let text: String?
    }

    func keys(_ secret: String, _ auth: String) throws -> PhoneKeys {
        PhoneKeys(secret: try #require(Data(base64URL: secret)), auth: try #require(Data(base64URL: auth)))
    }

    @Test func sealed() throws {
        let examples = try JSONDecoder().decode([Sealed].self, from: file("contract/sealed.json"))
        #expect(examples.count >= 12)
        for example in examples {
            let keys = try keys(example.private, example.auth)
            #expect(keys.publicKey.base64URL == example.public, "\(example.name)")
            let opened = keys.open(try #require(Data(base64URL: example.sealed)))
            #expect(opened.map { String(decoding: $0, as: UTF8.self) } == example.text, "\(example.name)")
        }
    }

    struct Example: Decodable {
        let name, request: String
        let status: Int
        let body: JSON?
        let text: String?
        let does: String
        let sends: JSON?

        var purpose: Purpose? {
            switch request {
            case "GET /device/server": .server
            case "POST /device/pair": .pair
            case "GET /device/channel": .channel
            case "PUT /device/channel": .update
            case "DELETE /device/channel": .unpair
            case "POST /device/test": .test
            case "POST /register": .register
            case _ where request.hasSuffix("/arrived"): .arrived
            case _ where request.hasPrefix("POST /ack/"): .acknowledge
            case _ where request.hasPrefix("GET /ack/"): .look
            default: nil
            }
        }
        var answer: Answer {
            Answer(status: status, body: body.map { plain($0) } ?? Data((text ?? "").utf8))
        }
    }
    struct Answers: Decodable {
        struct Phone: Decodable { let endpoint, pushKey: String }
        let phone: Phone
        let answers: [Example]
    }

    @Test func answers() throws {
        let file = try JSONDecoder().decode(Answers.self, from: file("contract/answers.json"))
        #expect(file.answers.count >= 42)
        let phone = PushAddress(endpoint: file.phone.endpoint, pushKey: file.phone.pushKey)
        for example in file.answers {
            let purpose = try #require(example.purpose, "\(example.name)")
            let outcome = Outcome(example.answer, to: purpose, phone: phone)
            #expect(outcome.word == example.does, "\(example.name)")
            if example.does == "ended" {
                let message = try #require(example.body?.text("message"))
                #expect(Acknowledging(outcome) == .ended(message))
            }
        }
    }

    struct Notification: Decodable {
        let name, `private`, auth: String
        let critical: Bool
        let payload: JSON
        let text: String?
    }
    struct Relay: Decodable {
        let answers: [Example]
        let notifications: [Notification]
    }

    @Test func relay() throws {
        let file = try JSONDecoder().decode(Relay.self, from: file("contract/relay.json"))
        #expect(file.answers.count >= 8)
        for example in file.answers {
            #expect(Outcome(example.answer, to: .register).word == example.does, "\(example.name)")
            // Those that are broken on purpose, or from a newer app, aren't what this one sends.
            guard example.status == 201, let sends = example.sends, sends["later"] == nil else { continue }
            let phone = Registration(
                token: try #require(Data(hexadecimal: sends.text("token") ?? "")),
                critical: sends.bool("critical") ?? false, sandbox: sends.bool("sandbox") ?? false,
                relay: try #require(URL(string: "https://push.example.com")))
            let call = try #require(phone.call(pushKey: sends.text("key") ?? ""))
            #expect(call.url.absoluteString == "https://push.example.com/register")
            #expect(JSON.object(in: try #require(call.body)) == sends, "\(example.name)")
        }
        #expect(file.notifications.count >= 5)
        for example in file.notifications {
            let payload = try JSONSerialization.jsonObject(with: plain(example.payload)) as? [AnyHashable: Any]
            let sealed = try #require(Arrival.sealed(in: payload ?? [:]))
            let opened = try keys(example.private, example.auth).open(try #require(Data(base64URL: sealed)))
            #expect(opened.map { String(decoding: $0, as: UTF8.self) } == example.text, "\(example.name)")
        }
    }
}

extension Outcome {
    /// Its name in docs/apps.md.
    var word: String {
        switch self {
        case .goOn: "go_on"
        case .renew: "renew"
        case .off: "off"
        case .acknowledged: "acknowledged"
        case .waiting: "waiting"
        case .ended: "ended"
        case .unpaired: "unpaired"
        case .show: "show"
        case .again: "again"
        case .stop: "stop"
        }
    }
}

extension Data {
    init?(hexadecimal text: String) {
        let digits = text.compactMap(\.hexDigitValue)
        guard digits.count == text.count, digits.count % 2 == 0 else { return nil }
        self = Data(stride(from: 0, to: digits.count, by: 2).map { UInt8(digits[$0] << 4 | digits[$0 + 1]) })
    }
}

/// Back to bytes, as they came over the network.
private func plain(_ json: JSON) -> Data {
    func value(_ json: JSON) -> Any {
        switch json {
        case .null: NSNull()
        case .bool(let bool): bool
        case .number(let number): number
        case .text(let text): text
        case .list(let list): list.map(value)
        case .object(let fields): fields.mapValues(value)
        }
    }
    return (try? JSONSerialization.data(withJSONObject: value(json))) ?? Data()
}
