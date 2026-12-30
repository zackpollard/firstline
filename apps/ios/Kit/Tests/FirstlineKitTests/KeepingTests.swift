import Foundation
import Testing

@testable import FirstlineKit

/// Staying paired: the daily check, a new address, and a server that moved.
struct KeepingTests {
    let vault = MemoryVault()
    var pairings: Pairings { Pairings(vault) }
    let inbox = Inbox(folder())

    func keeper(_ stage: Stage, version: String = "1.0") -> Keeper {
        Keeper(world: stage.world, pairings: pairings, inbox: inbox, version: version)
    }

    /// A paired phone whose last check was a day ago.
    func start(_ stage: Stage) throws -> Pairing {
        let pairing = try paired(checked: stage.now)
        try pairings.add(pairing)
        stage.pass(86_400)
        return pairing
    }

    func only() throws -> Pairing { try #require(try pairings.all().first) }

    @Test func onceADayAndWhenOpened() async throws {
        let stage = Stage { _ in state("https://push.example.com/p/one", ["owner": "Grace", "urgentOnly": true]) }
        _ = try start(stage)
        let keeper = keeper(stage)
        #expect(await keeper.check(phone, opened: false) == [])
        #expect(stage.log == ["GET channel"] && stage.calls[0].key == "dev_one")
        let now = try only()
        #expect(now.owner == "Grace" && now.urgentOnly && now.checkedAt == stage.now && now.failures == 0)
        #expect(await keeper.next() == stage.now.addingTimeInterval(86_400))

        _ = await keeper.check(phone, opened: true)
        stage.pass(14 * 60)
        _ = await keeper.check(phone, opened: true)
        #expect(stage.calls.count == 1)
        stage.pass(61)
        _ = await keeper.check(phone, opened: false)
        #expect(stage.calls.count == 1)
        _ = await keeper.check(phone, opened: true)
        #expect(stage.calls.count == 2)
    }

    @Test func tryingAgainInTheBackground() async throws {
        let stage = Stage { _ in Answer(status: 401, body: Data("<html>Sign in</html>".utf8)) }
        let before = try start(stage)
        let keeper = keeper(stage)
        for minutes in [1, 5, 15, 60, 24 * 60, 24 * 60] {
            #expect(await keeper.check(phone, opened: false) == [])
            #expect(await keeper.next() == stage.now.addingTimeInterval(Double(minutes) * 60))
            stage.pass(Double(minutes) * 60)
        }
        // A proxy's 401 never makes a phone forget its server.
        #expect(try only().key == before.key)
        #expect(try only().isSilent(at: stage.now))
        #expect(try !only().isSilent(at: before.checkedAt.addingTimeInterval(86_400)))
    }

    @Test func notPairedAnyMore() async throws {
        let stage = Stage { _ in failed(401, "unpaired") }
        _ = try start(stage)
        #expect(await keeper(stage).check(phone, opened: false) == [.init(server: "firstline.example.com")])
        #expect(try pairings.all().isEmpty)
    }

    @Test func switchedOffIsLeftAlone() async throws {
        let stage = Stage { _ in state("https://push.example.com/p/one", ["enabled": false]) }
        _ = try start(stage)
        _ = await keeper(stage).check(phone, opened: false)
        #expect(stage.log == ["GET channel"])
        #expect(try !only().enabled)
    }

    /// Answers a check with `first`, and everything after a new address with a good state.
    func renewing(_ first: Fields, relay: Bool = true) -> Stage {
        Stage { call in
            switch call.purpose {
            case .channel: state("https://push.example.com/p/one", first)
            case .register: relay ? json(201, ["endpoint": "https://push.example.com/p/two"]) : nil
            case .update: state(endpoint(in: call))
            default: nil
            }
        }
    }

    @Test func aDeadAddressIsReplaced() async throws {
        let stage = renewing(["enabled": false, "problem": "The push service said that this address is gone."])
        let before = try start(stage)
        _ = await keeper(stage).check(phone, opened: false)
        #expect(stage.log == ["GET channel", "POST register", "PUT channel"])
        let now = try only()
        #expect(now.push.endpoint == "https://push.example.com/p/two" && now.enabled && now.problem.isEmpty)
        // The keys stay, so a message that's on its way can still be read.
        #expect(now.keys == before.keys)
    }

    @Test func atMostOnceAnHour() async throws {
        // It goes on complaining, whatever the app does.
        let stage = Stage { call in
            call.purpose == .register
                ? json(201, ["endpoint": "https://push.example.com/p/two"]) : state("x", ["problem": "No."])
        }
        _ = try start(stage)
        let keeper = keeper(stage)
        _ = await keeper.check(phone, opened: true)
        #expect(stage.log == ["GET channel", "POST register", "PUT channel"])
        #expect(try only().problem == "No.")
        stage.forget()
        stage.pass(20 * 60)
        _ = await keeper.check(phone, opened: true)
        #expect(stage.log == ["GET channel"])
        stage.pass(41 * 60)
        _ = await keeper.check(phone, opened: true)
        #expect(stage.log == ["GET channel", "GET channel", "POST register", "PUT channel"])
    }

    @Test func anotherPushKeyNeedsAnotherAddress() async throws {
        let stage = renewing(["pushKey": "another"])
        _ = try start(stage)
        _ = await keeper(stage).check(phone, opened: false)
        let asked = try #require(stage.calls[1].body.flatMap { JSON.object(in: $0) })
        #expect(asked.text("key") == "another")
        #expect(try only().push.pushKey == "another")
    }

    @Test func whenOnlyTheServerHasAnotherAddressItGetsThisOne() async throws {
        let stage = renewing(["endpointHash": "0000"])
        _ = try start(stage)
        _ = await keeper(stage).check(phone, opened: false)
        #expect(stage.log == ["GET channel", "PUT channel"])
        #expect(endpoint(in: stage.calls[1]) == "https://push.example.com/p/one")
    }

    @Test func withoutTheRelayTheOldAddressStays() async throws {
        let stage = renewing(["problem": "It's gone."], relay: false)
        let before = try start(stage)
        let keeper = keeper(stage)
        _ = await keeper.check(phone, opened: false)
        #expect(stage.log == ["GET channel", "POST register"])
        let now = try only()
        #expect(now.push == before.push && now.problem == "It's gone.")
        // Not tomorrow: until then, pages may not arrive.
        #expect(await keeper.next().map { $0 < stage.now.addingTimeInterval(120) } == true)
    }

    @Test func anotherTokenCannotWait() async throws {
        let stage = renewing([:])
        _ = try start(stage)
        stage.pass(-86_400)
        let keeper = keeper(stage)
        for changed in [
            Registration(token: Data([9]), critical: false, sandbox: false, relay: phone.relay),
            Registration(token: Data([9]), critical: true, sandbox: false, relay: phone.relay),
            Registration(
                token: Data([9]), critical: true, sandbox: false, relay: try #require(URL(string: "https://b.example"))),
        ] {
            stage.forget()
            _ = await keeper.check(changed, opened: true)
            #expect(stage.log == ["POST register", "PUT channel"])
            #expect(try only().madeWith == changed.fingerprint)
            stage.forget()
            _ = await keeper.check(changed, opened: true)
            #expect(stage.log == [])
        }
    }

    @Test func anotherTokenWhileTheRelayIsDown() async throws {
        let stage = renewing([:], relay: false)
        _ = try start(stage)
        let keeper = keeper(stage)
        let changed = Registration(token: Data([9]), critical: false, sandbox: false, relay: phone.relay)
        _ = await keeper.check(changed, opened: false)
        #expect(await keeper.next().map { $0 < stage.now.addingTimeInterval(120) } == true)
        #expect(try only().madeWith == phone.fingerprint)
        // The server is fine and doesn't know yet, so only the phone can say that pages may not arrive.
        #expect(try only().problem == Words.noRelay)
        let back = renewing([:])
        back.pass(stage.now.timeIntervalSince(back.now) + 60)
        _ = await self.keeper(back).check(changed, opened: false)
        #expect(try only().problem == "")
        #expect(try only().madeWith == changed.fingerprint)
    }

    @Test func aServerWithAnotherAddressWhileTheRelayIsDown() async throws {
        // It takes the old address back. That doesn't help a phone whose token is another one.
        let stage = Stage { call in
            switch call.purpose {
            case .channel: state("https://push.example.com/p/other")
            case .update: state(endpoint(in: call))
            default: nil
            }
        }
        _ = try start(stage)
        let changed = Registration(token: Data([9]), critical: false, sandbox: false, relay: phone.relay)
        _ = await keeper(stage).check(changed, opened: false)
        #expect(stage.log == ["POST register", "GET channel", "PUT channel"])
        #expect(try only().problem == Words.noRelay)
        #expect(try only().failures == 1)
    }

    @Test func afterAnUpdateTheServerLearnsTheVersion() async throws {
        let stage = renewing([:])
        _ = try start(stage)
        _ = await keeper(stage, version: "1.1").check(phone, opened: false)
        #expect(stage.log == ["PUT channel"])
        #expect(stage.calls[0].body.flatMap { JSON.object(in: $0) }?.text("version") == "1.1")
        stage.pass(86_400)
        _ = await keeper(stage, version: "1.1").check(phone, opened: false)
        #expect(stage.log == ["PUT channel", "GET channel"])
    }

    @Test func aServerThatMoved() async throws {
        let stage = Stage { call in
            call.url.host() == "new.example.com" && call.key == "dev_one"
                ? state("https://push.example.com/p/one") : nil
        }
        let pairing = try start(stage)
        var message = Message(
            title: "Photos is down", arrivedURL: URL(string: "https://new.example.com/ack/abc/arrived"))
        message.sentAt = stage.now
        try inbox.add(Page(message, from: pairing, at: stage.now))
        _ = await keeper(stage).check(phone, opened: false)
        #expect(try only().server.text == "https://new.example.com")
        #expect(try only().failures == 0)
    }

    @Test func aServerThatOnlySeemsToHaveMoved() async throws {
        // Something answers there, but it isn't this Firstline.
        for answer in [failed(401, "unpaired"), json(200, ["ok": true]), Answer(status: 404, body: Data())] {
            let stage = Stage { $0.url.host() == "new.example.com" ? answer : state("https://push.example.com/p/one") }
            let pairing = try start(stage)
            let message = Message(title: "a", arrivedURL: URL(string: "https://new.example.com/ack/abc/arrived"))
            try inbox.add(Page(message, from: pairing, at: stage.now))
            _ = await keeper(stage).check(phone, opened: false)
            #expect(try only().server.text == "https://firstline.example.com")
            try pairings.removeAll()
        }
    }

    @Test func whileThePhoneIsLockedNothingHappens() async throws {
        let stage = Stage { _ in failed(401, "unpaired") }
        _ = try start(stage)
        vault.locked = true
        #expect(await keeper(stage).check(phone, opened: false) == [])
        #expect(await keeper(stage).next() == stage.now.addingTimeInterval(15 * 60))
        #expect(stage.calls.isEmpty)
        // It says so, or the app would show a phone that isn't paired with anything.
        #expect(throws: MemoryVault.Locked.self) { try pairings.all() }
        vault.locked = false
        #expect(try pairings.all().count == 1)
    }

    @Test func removedMeanwhileStaysRemoved() async throws {
        let pairings = pairings
        let stage = Stage { _ in
            // Somebody unpairs the phone while the check waits for its answer.
            try? pairings.removeAll()
            return state("https://push.example.com/p/one")
        }
        _ = try start(stage)
        _ = await keeper(stage).check(phone, opened: false)
        #expect(try pairings.all().isEmpty)
    }

    @Test func forgettingAServerThatDoesNotAnswer() async throws {
        let stage = Stage { _ in nil }
        let pairing = try start(stage)
        try pairings.change(pairing.id) { $0.failures = 1 }
        try await keeper(stage).forget(pairing)
        #expect(try only().leaving && only().isForgotten)
        _ = await keeper(stage).check(phone, opened: false)
        #expect(stage.calls.isEmpty)
        stage.pass(3600)
        _ = await keeper(stage).check(phone, opened: true)
        #expect(stage.calls.isEmpty)
        // It sends pages until it knows, so it's told once a day.
        stage.pass(86_400 - 3600)
        _ = await keeper(stage).check(phone, opened: false)
        #expect(stage.log == ["DELETE channel"])
        #expect(try only().isForgotten)
        stage.pass(86_400)
        let back = Stage { _ in json(200, [:]) }
        back.pass(stage.now.timeIntervalSince(back.now))
        _ = await keeper(back).check(phone, opened: false)
        #expect(back.log == ["DELETE channel"])
        #expect(try pairings.all().isEmpty)
    }

    @Test func aTestThatFindsSomethingWrongHasItRepaired() async throws {
        for answer in [
            state("https://push.example.com/p/other", ["problem": "It's gone."]), failed(502, "push", "It's gone."),
        ] {
            let stage = Stage { call in
                switch call.purpose {
                case .test: answer
                case .channel: state("https://push.example.com/p/one", ["problem": "It's gone."])
                case .register: json(201, ["endpoint": "https://push.example.com/p/two"])
                case .update: state(endpoint(in: call))
                default: nil
                }
            }
            let pairing = try paired(checked: stage.now)
            try pairings.add(pairing)
            _ = await Pairer(world: stage.world, pairings: pairings, version: "1.0").test(pairing)
            _ = await keeper(stage).check(phone, opened: false)
            #expect(stage.log == ["POST test", "GET channel", "POST register", "PUT channel"])
            #expect(try only().push.endpoint == "https://push.example.com/p/two")
            // Once an hour is enough.
            stage.forget()
            _ = await Pairer(world: stage.world, pairings: pairings, version: "1.0").test(try only())
            _ = await keeper(stage).check(phone, opened: false)
            #expect(stage.log == ["POST test", "GET channel"])
            try pairings.removeAll()
        }
        // Nothing's wrong, so nothing is asked.
        let stage = Stage { _ in state("https://push.example.com/p/one") }
        let pairing = try paired(checked: stage.now)
        try pairings.add(pairing)
        _ = await Pairer(world: stage.world, pairings: pairings, version: "1.0").test(pairing)
        _ = await keeper(stage).check(phone, opened: false)
        #expect(stage.log == ["POST test"])
    }

    @Test func unpairing() async throws {
        let stage = Stage { _ in failed(409, "conflict", "Acknowledge the page first.") }
        let pairing = try start(stage)
        #expect(await keeper(stage).unpair(pairing) == .refused("Acknowledge the page first."))
        #expect(try pairings.all().count == 1)
        #expect(await keeper(Stage { _ in nil }).unpair(pairing) == .noAnswer)
        #expect(try pairings.all().count == 1)
        #expect(await keeper(Stage { _ in json(200, [:]) }).unpair(pairing) == .done)
        #expect(try pairings.all().isEmpty)
        try pairings.add(pairing)
        #expect(await keeper(Stage { _ in failed(401, "unpaired") }).unpair(pairing) == .done)
        #expect(try pairings.all().isEmpty)
    }
}
