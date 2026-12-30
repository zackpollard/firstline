import Foundation
import Testing

@testable import FirstlineKit

struct PairingTests {
    let vault = MemoryVault()
    var pairings: Pairings { Pairings(vault) }
    let link: PairingLink

    init() throws {
        link = try PairingLink("firstline://pair?code=pair_abc&server=https%3A%2F%2Ffirstline.example.com&v=1")
    }

    /// A server and a relay where everything works. `pair` answers for the pairing.
    func stage(_ pair: @escaping @Sendable (Call, String) -> Answer? = Self.works) -> Stage {
        let count = Counter()
        return Stage { call in
            switch call.purpose {
            case .server: json(200, ["v": 1, "pushKey": pushKey])
            case .register: json(201, ["v": 1, "endpoint": "https://push.example.com/p/\(count.next())"])
            case .pair: pair(call, endpoint(in: call))
            case .unpair: json(200, [:])
            default: nil
            }
        }
    }

    static func works(_ call: Call, _ endpoint: String) -> Answer? { state(endpoint, ["key": "dev_new"]) }

    func pair(_ stage: Stage, _ link: PairingLink? = nil, _ registration: Registration = phone) async throws -> Pairing
    {
        try await Pairer(world: stage.world, pairings: pairings, version: "1.0")
            .pair(link ?? self.link, name: "Ada's phone", phone: registration)
    }

    @Test func inThisOrder() async throws {
        let stage = stage()
        let paired = try await pair(stage)
        #expect(stage.log == ["GET server", "POST register", "POST pair"])
        #expect(stage.calls.allSatisfy { $0.key == nil })
        let body = try #require(stage.calls[2].body.flatMap { JSON.object(in: $0) })
        #expect(body.text("code") == "pair_abc" && body.text("name") == "Ada's phone" && body.text("platform") == "ios")
        #expect(body["subscription"]?["keys"]?.text("p256dh") == paired.keys.publicKey.base64URL)
        #expect(body["subscription"]?["keys"]?.text("auth") == paired.keys.auth.base64URL)
        #expect(paired.key == "dev_new" && paired.owner == "Ada" && paired.push.pushKey == pushKey)
        #expect(try pairings.all() == [paired])
        #expect(try pairings.openers().count == 1)
    }

    @Test func theKeyIsSavedWhateverElseTheAnswerSays() async throws {
        for more in [["enabled": false], ["problem": "The push service said no."], ["endpointHash": "0"]] as [Fields] {
            let paired = try await pair(
                stage { _, endpoint in state(endpoint, more.merging(["key": "dev_new"]) { $1 }) })
            #expect(try pairings.all().contains(paired))
        }
    }

    @Test func aLostAnswerDoesNotMakeASecondChannel() async throws {
        let lost = stage { _, _ in nil }
        await #expect(throws: Pairer.Failed(message: Words.noAnswer)) { try await pair(lost) }
        #expect(lost.log == ["GET server", "POST register", "POST pair", "POST pair", "POST pair"])
        #expect(lost.pauses == [2, 5])
        #expect(Set(lost.calls.suffix(3).map(\.body)).count == 1)
        #expect(try pairings.all().isEmpty)
        // The server may have paired it, so a page that comes now can be read.
        let opener = try #require(try pairings.openers().first)

        let used = stage { _, _ in failed(403, "code") }
        await #expect(throws: Pairer.Failed(message: "It says why.", newCode: true)) { try await pair(used) }

        // The next code brings the same address and the same keys, by which Firstline knows the phone.
        let again = stage()
        let paired = try await pair(
            again, PairingLink("firstline://pair?code=pair_new&server=https://firstline.example.com"))
        #expect(again.log == ["GET server", "POST pair"])
        #expect(paired.push.endpoint == "https://push.example.com/p/1")
        #expect(paired.keys == opener.keys)
        #expect(try pairings.openers().count == 1)
    }

    @Test func anotherServerOrTokenGetsAnAddressOfItsOwn() async throws {
        await #expect(throws: Pairer.Failed.self) { try await pair(stage { _, _ in nil }) }
        let other = stage()
        _ = try await pair(other, PairingLink("firstline://pair?code=a&server=https://other.example.com"))
        #expect(other.log.contains("POST register"))
        await #expect(throws: Pairer.Failed.self) { try await pair(stage { _, _ in nil }) }
        let token = stage()
        let replaced = Registration(token: Data([1]), critical: false, sandbox: false, relay: phone.relay)
        _ = try await pair(token, nil, replaced)
        #expect(token.log.contains("POST register"))
    }

    @Test func theOldChannelStaysUntilTheNewOneIsSaved() async throws {
        let old = try await pair(stage())
        let vault = vault
        let again = stage { call, endpoint in
            vault.locked = true
            return Self.works(call, endpoint)
        }
        await #expect(throws: MemoryVault.Locked.self) { try await pair(again) }
        vault.locked = false
        #expect(try pairings.all() == [old])
        #expect(!again.log.contains("DELETE channel"))
    }

    @Test func pairedAgainForSomebodyElse() async throws {
        let first = try await pair(stage())
        let second = stage()
        let paired = try await pair(second)
        #expect(second.log.last == "DELETE channel" && second.calls.last?.key == first.key)
        #expect(paired.keys != first.keys && paired.id != first.id)
        #expect(try pairings.all() == [paired])
    }

    @Test func aPageThatWaitsKeepsTheOldChannelForNow() async throws {
        let before = try await pair(stage())
        let waits = Stage { call in
            switch call.purpose {
            case .server: json(200, ["pushKey": pushKey])
            case .register: json(201, ["endpoint": "https://push.example.com/p/two"])
            case .pair: state("https://push.example.com/p/two", ["key": "dev_two"])
            case .unpair: failed(409, "conflict")
            default: nil
            }
        }
        _ = try await pair(waits)
        let old = try #require(try pairings.all().first { $0.id == before.id })
        #expect(old.leaving)
        #expect(try pairings.all().count == 2)

        // The next daily check gets rid of it.
        let keeper = Keeper(world: waits.world, pairings: pairings, inbox: Inbox(folder()), version: "1.0")
        waits.forget()
        _ = await keeper.check(phone, opened: false)
        #expect(waits.log == [])
        waits.pass(86_400)
        _ = await keeper.check(phone, opened: false)
        #expect(waits.log.contains("DELETE channel"))
        #expect(!waits.calls.contains { $0.method == "GET" && $0.key == old.key })
    }

    @Test func whatPeopleAreTold() async throws {
        let silent = Stage { _ in nil }
        await #expect(throws: Pairer.Failed(message: Words.noAnswer)) { try await pair(silent) }
        #expect(silent.log == ["GET server", "GET server", "GET server"])
        let relay = Stage { $0.purpose == .server ? json(200, ["pushKey": pushKey]) : nil }
        await #expect(throws: Pairer.Failed(message: Words.noRelay)) { try await pair(relay) }
        let refused = stage { _, _ in failed(400, "invalid", "Firstline couldn't use it.") }
        await #expect(throws: Pairer.Failed(message: "Firstline couldn't use it.")) { try await pair(refused) }
        #expect(refused.log.count == 3)
        // It says how long to wait, so there's no use in trying before.
        let often = Stage { _ in failed(429, "too_many", after: 60) }
        await #expect(throws: Pairer.Failed(message: "It says why.")) { try await pair(often) }
        #expect(often.calls.count == 1)
    }

    @Test func theTest() async throws {
        let paired = try await pair(stage())
        let answers: [(Answer?, String?)] = [
            (state(paired.push.endpoint), nil), (state("elsewhere"), nil),
            (state(paired.push.endpoint, ["enabled": false]), Words.switchedOff("firstline.example.com")),
            (failed(502, "push", "The test didn't go out."), "The test didn't go out."),
            (failed(401, "unpaired"), Words.unpaired("firstline.example.com")), (nil, Words.noAnswer),
        ]
        for (answer, says) in answers {
            let pairer = Pairer(world: Stage { _ in answer }.world, pairings: pairings, version: "1.0")
            #expect(await pairer.test(paired) == says)
        }
    }

    @Test func whatIsSavedCanStillBeReadLater() throws {
        // Written by the first version. If this fails, an update would make phones forget their servers.
        let saved = #"""
            {"id":"one","server":"https://firstline.example.com","key":"dev_a","keys":{"secret":"fAJlAJyhM1g+X7den5TOqZh5AkmuClxVylzopdcLb70=","auth":"B8GmnszphzRkXS8Vu/0Eog=="},"push":{"endpoint":"https://push.example.com/p/one","pushKey":"key"},"madeWith":"hash","name":"iPhone","owner":"Ada","enabled":true,"urgentOnly":false,"problem":"","leaving":false,"told":"1.0","checkedAt":788000000,"failures":0}
            """#
        try vault.set("one", to: Data(saved.utf8))
        // Something from a newer version, or damaged. It's left alone.
        try vault.set("two", to: Data(#"{"id":"two"}"#.utf8))
        let read = try #require(try pairings.all().first)
        #expect(read.id == "one" && read.server.shown == "firstline.example.com" && read.keys.publicKey.count == 65)
        #expect(try vault.all().count == 2)
    }

    @Test func aBuildFromXcodeUsesTheSandbox() {
        let profile = { (environment: String) in
            Data([0x30, 0x82])
                + Data(
                    """
                    <?xml version="1.0" encoding="UTF-8"?><!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" \
                    "http://www.apple.com/DTDs/PropertyList-1.0.dtd"><plist version="1.0"><dict><key>Entitlements</key><dict>\
                    <key>aps-environment</key><string>\(environment)</string></dict></dict></plist>
                    """.utf8) + Data([0, 1, 2])
        }
        #expect(Registration.isSandbox(profile: profile("development")))
        #expect(!Registration.isSandbox(profile: profile("production")))
        #expect(!Registration.isSandbox(profile: nil))
        #expect(!Registration.isSandbox(profile: Data("rubbish".utf8)))
    }
}

func endpoint(in call: Call) -> String {
    call.body.flatMap { JSON.object(in: $0) }?["subscription"]?.text("endpoint") ?? ""
}

final class Counter: @unchecked Sendable {
    private let lock = NSLock()
    private var count = 0
    func next() -> Int {
        lock.withLock {
            count += 1; return count
        }
    }
}
