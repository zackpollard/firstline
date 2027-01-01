import Foundation
import Testing

@testable import FirstlineKit

#if canImport(Darwin)
    import Darwin
#else
    import Glibc
#endif

/// The real network code against a small server on this computer.
@Suite(.serialized) struct WebTests {
    @Test func askingAndReading() async throws {
        let server = try Little { request in
            request.hasPrefix("GET /device/channel ")
                ? "HTTP/1.1 429 Slow\r\nRetry-After: 60\r\nSet-Cookie: a=b\r\nContent-Length: 2\r\n\r\n{}"
                : "HTTP/1.1 204 None\r\n\r\n"
        }
        let address = try #require(ServerAddress("http://localhost:\(server.port)", localhost: true))
        let call = try #require(Call.channel(address, key: "dev_a"))
        let answer = try #require(await send(call, version: "1.0"))
        #expect(answer.status == 429 && answer.retryAfter == 60 && answer.body == Data("{}".utf8))
        let page = try #require(URL(string: "http://localhost:\(server.port)/ack/abc"))
        #expect(await send(.acknowledge(page), version: "1.0")?.status == 204)
        let asked = server.requests
        #expect(
            asked[0].contains("Authorization: Bearer dev_a\r\n") && asked[0].contains("Accept: application/json\r\n"))
        #expect(asked[0].contains("User-Agent: Firstline/1.0 (ios)\r\n"))
        #expect(
            asked[1].hasPrefix("POST /ack/abc ") && !asked[1].contains("Authorization") && !asked[1].contains("Cookie"))
    }

    @Test func aRedirectIsSomebodysSignInPage() async throws {
        let server = try Little { request in
            request.contains(" /sign-in ")
                ? "HTTP/1.1 200 OK\r\nContent-Length: 25\r\n\r\n{\"status\":\"acknowledged\"} "
                : "HTTP/1.1 307 Over there\r\nLocation: /sign-in\r\nContent-Length: 0\r\n\r\n"
        }
        let page = try #require(URL(string: "http://localhost:\(server.port)/ack/abc"))
        let answer = await send(.acknowledge(page), version: "1.0")
        #expect(answer?.status == 307)
        #expect(Outcome(answer, to: .acknowledge) == .again(after: nil, message: nil))
        #expect(server.requests.count == 1)
    }

    @Test func tooMuchTooLateAndNobody() async throws {
        let look = { (port: UInt16, patience: TimeInterval) -> Answer? in
            guard let url = URL(string: "http://localhost:\(port)/ack/abc") else { return nil }
            return await send(.look(url, patience: patience), version: "1.0")
        }
        let large = try Little { _ in
            "HTTP/1.1 200 OK\r\nContent-Length: 70000\r\n\r\n" + String(repeating: " ", count: 70_000)
        }
        #expect(await look(large.port, 10) == nil)
        let slow = try Little { _ in nil }
        let begin = Date()
        #expect(await look(slow.port, 1) == nil)
        #expect(Date().timeIntervalSince(begin) < 5)
        #expect(await look(1, 10) == nil)
    }
}

/// Answers one request for each connection. Nil never answers.
private final class Little: @unchecked Sendable {
    let port: UInt16
    private let listening: Int32
    private let lock = NSLock()
    private var seen: [String] = []
    var requests: [String] { lock.withLock { seen } }

    init(_ answer: @escaping @Sendable (String) -> String?) throws {
        #if canImport(Darwin)
            let stream = SOCK_STREAM
        #else
            let stream = Int32(SOCK_STREAM.rawValue)
        #endif
        let listening = socket(AF_INET, stream, 0)
        var address = sockaddr_in()
        address.sin_family = sa_family_t(AF_INET)
        address.sin_addr.s_addr = UInt32(0x7f00_0001).bigEndian
        var size = socklen_t(MemoryLayout<sockaddr_in>.size)
        let ready = withUnsafeMutablePointer(to: &address) {
            $0.withMemoryRebound(to: sockaddr.self, capacity: 1) {
                bind(listening, $0, size) == 0 && listen(listening, 8) == 0 && getsockname(listening, $0, &size) == 0
            }
        }
        guard ready else { throw Failure() }
        port = UInt16(bigEndian: address.sin_port)
        self.listening = listening
        Thread.detachNewThread { [weak self] in
            while case let peer = accept(listening, nil, nil), peer >= 0 {
                var bytes = [UInt8](repeating: 0, count: 65_536)
                let count = read(peer, &bytes, bytes.count)
                let request = String(decoding: bytes.prefix(max(count, 0)), as: UTF8.self)
                self?.lock.withLock { self?.seen.append(request) }
                guard let text = answer(request) else { continue }
                _ = Array(text.utf8).withUnsafeBytes { write(peer, $0.baseAddress, $0.count) }
                close(peer)
            }
        }
    }

    deinit { close(listening) }
}
