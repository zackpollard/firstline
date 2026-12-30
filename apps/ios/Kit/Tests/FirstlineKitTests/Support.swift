import Foundation
import Testing

@testable import FirstlineKit

#if canImport(CryptoKit)
    import CryptoKit
#else
    import Crypto
#endif

/// A file next to the app, such as `contract/messages.json`, or further up in the repository.
func file(_ path: String) throws -> Data {
    let apps = (0..<5).reduce(URL(filePath: #filePath)) { url, _ in url.deletingLastPathComponent() }
    return try Data(contentsOf: apps.appending(path: path))
}

struct Failure: Error {}

/// A clock that only moves when somebody waits, and a network that answers what a test says.
final class Stage: @unchecked Sendable {
    private let lock = NSLock()
    private var time = Date(timeIntervalSince1970: 1_798_081_200)
    private var sent: [Call] = []
    private var waited: [TimeInterval] = []
    private let answer: @Sendable (Call) -> Answer?

    /// Nil from `answer` means that nobody answers, which takes as long as the call has patience.
    init(_ answer: @escaping @Sendable (Call) -> Answer?) { self.answer = answer }

    var now: Date { lock.withLock { time } }
    var calls: [Call] { lock.withLock { sent } }
    var pauses: [TimeInterval] { lock.withLock { waited } }
    /// Such as "GET channel".
    var log: [String] { calls.map { $0.method + " " + $0.url.lastPathComponent } }

    func pass(_ seconds: TimeInterval) { lock.withLock { time += seconds } }
    func forget() { lock.withLock { (sent, waited) = ([], []) } }

    var world: World {
        World(
            now: { self.now },
            wait: { seconds in
                self.lock.withLock {
                    self.time += seconds
                    self.waited.append(seconds)
                }
            },
            send: { call in
                self.lock.withLock { self.sent.append(call) }
                let answer = self.answer(call)
                if answer == nil { self.pass(call.patience) }
                return answer
            })
    }
}

let pushKey = "BGsX0fLhLEJH-Lzm5WOkQPJ3A32BLeszoPShOUXYmMKWT-NC4v4af5uO5-tKfA-eFivOM1drMV7Oy7ZAaDe_UfU"
let phone = Registration(
    token: Data([0xab, 0xcd]), critical: false, sandbox: false, relay: URL(filePath: "/").relayed)

extension URL {
    fileprivate var relayed: URL { URL(string: "https://push.example.com") ?? self }
}

typealias Fields = [String: any Sendable]

func json(_ status: Int, _ body: Fields, after: TimeInterval? = nil) -> Answer {
    Answer(status: status, body: (try? JSONSerialization.data(withJSONObject: body)) ?? Data(), retryAfter: after)
}

func failed(_ status: Int, _ error: String, _ message: String = "It says why.", after: TimeInterval? = nil) -> Answer {
    json(status, ["error": error, "message": message], after: after)
}

/// How a server says that everything is all right with this endpoint, plus what a test wants to be different.
func state(_ endpoint: String, _ more: Fields = [:]) -> Answer {
    json(
        200,
        [
            "v": 1, "name": "iPhone", "owner": "Ada", "pushKey": pushKey, "endpointHash": hash(endpoint),
            "enabled": true, "urgentOnly": false, "problem": "",
        ].merging(more) { $1 })
}

func paired(
    _ server: String = "https://firstline.example.com", endpoint: String = "https://push.example.com/p/one",
    checked: Date, id: String = UUID().uuidString
) throws -> Pairing {
    Pairing(
        id: id, server: try #require(ServerAddress(server)), key: "dev_one", keys: PhoneKeys(),
        push: PushAddress(endpoint: endpoint, pushKey: pushKey), madeWith: phone.fingerprint, name: "iPhone",
        owner: "Ada", enabled: true, urgentOnly: false, problem: "", told: "1.0", checkedAt: checked, triedAt: checked)
}

func folder() -> URL {
    let folder = FileManager.default.temporaryDirectory.appending(path: "firstline-" + UUID().uuidString)
    try? FileManager.default.createDirectory(at: folder, withIntermediateDirectories: true)
    return folder
}

/// Seals like a server does, by RFC 8291, as one record filled up to the usual size.
func seal(
    _ text: String, for keys: PhoneKeys, from sender: P256.KeyAgreement.PrivateKey = .init(), end: UInt8 = 2
) throws -> String {
    let salt = Data((0..<16).map { _ in UInt8.random(in: 0...255) })
    let mine = sender.publicKey.x963Representation
    let input = try sender.sharedSecretFromKeyAgreement(with: .init(x963Representation: keys.publicKey))
        .hkdfDerivedSymmetricKey(
            using: SHA256.self, salt: keys.auth, sharedInfo: Data("WebPush: info\0".utf8) + keys.publicKey + mine,
            outputByteCount: 32)
    let derive = { (what: String, count: Int) in
        HKDF<SHA256>.deriveKey(
            inputKeyMaterial: input, salt: salt, info: Data("Content-Encoding: \(what)\0".utf8), outputByteCount: count)
    }
    var padded = Data(text.utf8) + [end]
    padded.append(Data(count: max(0, 2698 - padded.count)))
    let nonce = try derive("nonce", 12).withUnsafeBytes { try AES.GCM.Nonce(data: $0) }
    let box = try AES.GCM.seal(padded, using: derive("aes128gcm", 16), nonce: nonce)
    let size = UInt32(padded.count + 16)
    let head = salt + withUnsafeBytes(of: size.bigEndian) { Data($0) } + [65] + mine
    return (head + box.ciphertext + box.tag).base64URL
}
