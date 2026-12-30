import Foundation
import Testing

@testable import FirstlineKit

/// What the extension does with a push, from Apple's payload to the screen.
struct ArrivalTests {
    let vault = MemoryVault()
    let inbox = Inbox(folder())
    var pairings: Pairings { Pairings(vault) }
    let pairing: Pairing

    init() throws {
        pairing = try paired(checked: Date(timeIntervalSince1970: 1_798_081_200))
        try pairings.add(pairing)
    }

    static func page(_ more: String = "", sent: String = "2026-12-24T03:00:00Z") -> String {
        #"{"v":1,"title":"Photos is down","body":"For 13 minutes.","url":"https://firstline.example.com/app/incidents/9","ackUrl":"https://firstline.example.com/ack/abc","arrivedUrl":"https://firstline.example.com/ack/abc/arrived","sentAt":"\#(sent)","urgent":true,"loud":true,"final":false\#(more)}"#
    }

    static let fine: @Sendable (Call) -> Answer? = { _ in Answer(status: 204, body: Data()) }

    func show(_ text: String, _ stage: Stage, visible: Bool = true) async throws -> Arrival.Shown {
        try await show(sealed: seal(text, for: pairing.keys), stage, visible: visible)
    }

    func show(sealed: String?, _ stage: Stage, visible: Bool = true) async -> Arrival.Shown {
        await Arrival(world: stage.world, pairings: pairings, inbox: inbox, visible: visible)
            .show(sealed) { _ in }
    }

    @Test func aPage() async throws {
        let stage = Stage(Self.fine)
        let shown = try await show(Self.page(), stage)
        #expect(shown.title == "Photos is down" && shown.body == "For 13 minutes." && shown.subtitle.isEmpty)
        #expect(shown.sound == .loud && shown.buttons == .page)
        #expect(!shown.thread.isEmpty && !shown.thread.contains("example") && !shown.thread.contains("/"))
        #expect(stage.log == ["POST arrived"])
        #expect(stage.calls[0].key == nil && stage.calls[0].body == nil && stage.calls[0].patience <= 3)
        let kept = try #require(inbox.all().first)
        #expect(kept.id == shown.info.page && kept.state == .waiting && kept.reported)
        #expect(kept.pairing == pairing.id && kept.server == "firstline.example.com")
        // The button finds the page with what the notification has saved.
        #expect(find(shown) == kept)
    }

    @Test func onePageThatCanWait() async throws {
        let shown = try await show(
            #"{"title":"A question","ackUrl":"https://a.example/ack/a","loud":false}"#, Stage(Self.fine))
        #expect(shown.sound == .normal && shown.buttons == .page)
    }

    @Test func aTest() async throws {
        let stage = Stage(Self.fine)
        let shown = try await show(
            #"{"title":"Firstline test","url":"","arrivedUrl":"https://firstline.example.com/ack/test.a/arrived","loud":true,"final":true}"#,
            stage)
        #expect(shown.buttons == .word && shown.sound == .loud && shown.thread.isEmpty)
        #expect(stage.log == ["POST arrived"])
        #expect(inbox.all().first?.state == Page.State.none)
    }

    @Test func fromWhichServer() async throws {
        let other = try paired("https://work.example.com:8443", checked: Date())
        try pairings.add(other)
        let shown = await show(sealed: try seal(Self.page(), for: other.keys), Stage(Self.fine))
        #expect(shown.title == "Photos is down" && shown.subtitle == "work.example.com:8443")
        #expect(inbox.all().first?.pairing == other.id)
    }

    @Test func whatCannotBeReadIsLoudAndHasNoButtons() async throws {
        let stage = Stage(Self.fine)
        for sealed in [
            nil, "", "rubbish", try seal(Self.page(), for: PhoneKeys()), try seal("not JSON", for: pairing.keys),
            try seal(#"{"body":"no title"}"#, for: pairing.keys),
        ] {
            let shown = await show(sealed: sealed, stage)
            #expect(shown.title == "Firstline needs you" && shown.body == "Open it to see why.")
            #expect(shown.sound == .loud && shown.buttons == nil && shown.info.saved.isEmpty)
        }
        #expect(stage.calls.isEmpty)
        // One entry for all of them, or somebody who sends rubbish could push the real pages out of the list.
        #expect(inbox.all().count == 1)
    }

    @Test func afterARestartUntilThePhoneIsUnlocked() async throws {
        vault.locked = true
        let sealed = try seal(Self.page(), for: pairing.keys)
        let stage = Stage(Self.fine)
        let nowhere = Inbox(URL(filePath: "/proc/firstline"))
        let shown = await Arrival(world: stage.world, pairings: pairings, inbox: nowhere, visible: true)
            .show(sealed) { _ in }
        #expect(shown.title == "Firstline needs you" && shown.sound == .loud && shown.buttons == nil)
        #expect(find(shown) == nil && inbox.all().isEmpty)
        // Once it's unlocked, whoever opens the app sees what it was, with the time it came.
        vault.locked = false
        let found = try #require(find(shown, at: stage.now.addingTimeInterval(5)))
        #expect(found.message.title == "Photos is down" && found.isWaiting(at: stage.now))
        #expect(found.arrivedAt == stage.now.addingTimeInterval(5) && found.pairing == pairing.id)
        // Looking again doesn't bring it a second time, and doesn't forget what became of it.
        inbox.change(found.id) { $0.state = .acknowledged(by: "Ada") }
        #expect(find(shown)?.state == .acknowledged(by: "Ada") && inbox.all().count == 1)
    }

    /// The page behind a notification, by what's left of it after iOS had it.
    func find(_ shown: Arrival.Shown, at date: Date = Date(timeIntervalSince1970: 1_798_081_200)) -> Page? {
        inbox.find(Arrival.Info(shown.info.saved), pairings, at: date)
    }

    @Test func withoutTheExtensionOnlyWhatWasSealedCounts() throws {
        let raw: [AnyHashable: Any] = [
            "aps": ["alert": ["title": "Sign in again"]], "page": "x", "title": "Sign in again",
            "url": "https://evil.example/login", "acknowledge": "https://evil.example/ack",
        ]
        #expect(inbox.find(Arrival.Info(raw), pairings, at: Date()) == nil)
        // iOS can also show a real page without asking the extension.
        let sealed = try seal(Self.page(), for: pairing.keys)
        for (sealed, title) in [(sealed, "Photos is down"), ("rubbish", "Firstline needs you")] {
            let info = Arrival.Info(raw.merging(["page": 1, "firstline": ["sealed": sealed]]) { $1 })
            #expect(inbox.find(info, pairings, at: Date())?.message.title == title)
        }
        #expect(inbox.all().count == 2)
    }

    @Test func aNotificationOfAServerThatWasUnpairedLeadsNowhere() async throws {
        let shown = try await show(Self.page(), Stage(Self.fine))
        try pairings.remove(pairing.id)
        inbox.removeAll(from: pairing.id)
        #expect(find(shown) == nil && inbox.all().isEmpty)
    }

    @Test func anOlderPageAfterANewerOne() async throws {
        let stage = Stage(Self.fine)
        let newer = try await show(Self.page().replacing("incidents/9", with: "incidents/9#needs"), stage)
        #expect(find(newer)?.message.url?.fragment == "needs")
        let older = Self.page(sent: "2026-12-24T02:30:00Z").replacing("/ack/abc", with: "/ack/old")
        // An extension can't leave it out, but it's quiet, and the app takes that one away and not the newer one.
        let shown = try await show(older, stage)
        #expect(newer.sound == .loud && shown.sound == .none && shown.thread == newer.thread)
        #expect(stage.log == ["POST arrived", "POST arrived"])
        let notices = [("newer", newer), ("older", shown)].map { Notice(id: $0.0, page: find($0.1)?.id) }
        #expect(Notice.outdated(notices, inbox.all()) == ["older"])
        // About another incident, or from another server, it's as loud as it says.
        let elsewhere = older.replacing("/ack/old", with: "/ack/b").replacing("incidents/9", with: "incidents/8")
        let waits = Stage { $0.purpose == .look ? json(200, ["status": "waiting"]) : Self.fine($0) }
        #expect(try await show(elsewhere, waits).sound == .loud)
        let other = try paired("https://work.example.com", checked: Date())
        try pairings.add(other)
        let same = older.replacing("/ack/old", with: "/ack/c")
        let theirs = await show(sealed: try seal(same, for: other.keys), waits)
        #expect(theirs.sound == .loud && theirs.thread != newer.thread)
    }

    @Test func aForgottenServerDoesNotRing() async throws {
        let stage = Stage { _ in nil }
        try await Keeper(world: stage.world, pairings: pairings, inbox: inbox, version: "1.0").forget(pairing)
        stage.forget()
        let shown = try await show(Self.page(), stage)
        #expect(shown.sound == .none && shown.buttons == nil && shown.subtitle.isEmpty)
        #expect(shown.title == "A page from a server that this phone forgot")
        #expect(shown.body.hasPrefix("firstline.example.com still sends pages here."))
        #expect(stage.calls.isEmpty && inbox.all().isEmpty)
        #expect(inbox.find(Arrival.Info(sealed: try seal(Self.page(), for: pairing.keys)), pairings, at: Date()) == nil)
        #expect(inbox.all().isEmpty)
    }

    @Test func aPairingWhoseAnswerGotLost() async throws {
        let keys = PhoneKeys()
        try pairings.keep(
            Attempt(server: pairing.server, keys: keys, push: pairing.push, madeWith: pairing.madeWith))
        let shown = await show(sealed: try seal(Self.page(), for: keys), Stage(Self.fine))
        #expect(shown.title == "Photos is down" && shown.buttons == .page)
    }

    @Test func theSameMessageTwice() async throws {
        let stage = Stage(Self.fine)
        #expect(try await show(Self.page(), stage).sound == .loud)
        let again = try await show(Self.page(), stage)
        #expect(again.sound == .none && again.title == "Photos is down")
        #expect(stage.log == ["POST arrived"])
        #expect(inbox.all().count == 1)
        // The next page about the same incident is another message, and as loud as the first.
        let next = try await show(Self.page().replacing("/ack/abc", with: "/ack/def"), stage)
        #expect(next.sound == .loud && next.thread == again.thread)
        // Without either address nobody can tell, so it's always shown.
        for _ in 1...2 { #expect(try await show(#"{"title":"Photos is down"}"#, stage).sound == .loud) }
        #expect(inbox.all().count == 4)
    }

    @Test func notReportedUnlessSomebodyCouldNoticeIt() async throws {
        let stage = Stage(Self.fine)
        _ = try await show(Self.page(), stage, visible: false)
        await stage.world.reportLate(inbox)
        #expect(stage.calls.isEmpty)
        #expect(inbox.all().first?.reported == false)
    }

    @Test func theReportDoesNotHoldThePageUp() async throws {
        let stage = Stage { _ in nil }
        let begin = stage.now
        let shown = try await show(Self.page(), stage)
        #expect(shown.sound == .loud)
        #expect(stage.now.timeIntervalSince(begin) <= 3)
        #expect(inbox.all().first?.reported == false)
        // A proxy that answers at once gets a second chance within that time.
        let proxy = Stage { _ in Answer(status: 502, body: Data()) }
        _ = try await show(Self.page().replacing("/ack/abc", with: "/ack/def"), proxy)
        #expect(proxy.log == ["POST arrived", "POST arrived"] && proxy.pauses == [2])
    }

    @Test func anOldPage() async throws {
        let old = "2026-12-24T02:57:00Z"
        for (answer, sound, title, body) in [
            (
                json(200, ["status": "acknowledged", "by": "Ada"]), Arrival.Shown.Sound.none, "Acknowledged by Ada",
                "Photos is down"
            ),
            (failed(410, "ended", "This page has ended."), .none, "Photos is down", "This page has ended."),
            (json(200, ["status": "waiting"]), .loud, "Photos is down", "For 13 minutes."),
            (Answer(status: 404, body: Data("404 page not found".utf8)), .loud, "Photos is down", "For 13 minutes."),
            (nil, .loud, "Photos is down", "For 13 minutes."),
        ] as [(Answer?, Arrival.Shown.Sound, String, String)] {
            let stage = Stage { $0.purpose == .look ? answer : nil }
            let begin = stage.now
            let shown = try await show(Self.page(sent: old), stage)
            #expect(stage.log.first == "GET abc" && stage.calls[0].patience == 5)
            #expect(shown.sound == sound && shown.title == title && shown.body == body)
            #expect(shown.buttons == (sound == .none ? .word : .page))
            #expect(stage.now.timeIntervalSince(begin) <= Arrival.deadline)
            inbox.removeAll(from: pairing.id)
        }
        // Not asked about a page that's fresh, or whose clock is ahead.
        for sent in ["2026-12-24T02:58:30Z", "2026-12-24T09:00:00Z"] {
            let stage = Stage(Self.fine)
            _ = try await show(Self.page(sent: sent), stage)
            #expect(stage.log == ["POST arrived"])
            inbox.removeAll(from: pairing.id)
        }
    }

    @Test func somethingToShowAtAnyMoment() async throws {
        let seen = Seen()
        let arrival = Arrival(world: Stage { _ in nil }.world, pairings: pairings, inbox: inbox, visible: true)
        _ = await arrival.show(try seal(Self.page(sent: "2026-12-24T01:00:00Z"), for: pairing.keys)) { seen.add($0) }
        #expect(seen.titles.first == "Firstline needs you")
        #expect(seen.titles.dropFirst().allSatisfy { $0 == "Photos is down" } && seen.titles.count >= 2)
    }

    @Test func aFullDiskDoesNotStopAPage() async throws {
        let nowhere = Inbox(URL(filePath: "/proc/firstline"))
        let arrival = Arrival(world: Stage(Self.fine).world, pairings: pairings, inbox: nowhere, visible: true)
        let shown = await arrival.show(try seal(Self.page(), for: pairing.keys)) { _ in }
        #expect(shown.title == "Photos is down" && shown.sound == .loud && shown.buttons == .page)
        // The button still works.
        let page = nowhere.find(Arrival.Info(shown.info.saved), pairings, at: Date())
        #expect(page?.message.ackURL?.lastPathComponent == "abc")
    }
}

struct HandoverTests {
    @Test func onceWithTheBestSoFar() {
        var got: [String] = []
        let handover = Handover("Firstline needs you") { got.append($0) }
        handover.improve("Photos is down")
        handover.now()
        handover.improve("Too late")
        handover.now()
        #expect(got == ["Photos is down"])
    }
}

final class Seen: @unchecked Sendable {
    private let lock = NSLock()
    private var all: [String] = []
    func add(_ shown: Arrival.Shown) { lock.withLock { all.append(shown.title) } }
    var titles: [String] { lock.withLock { all } }
}
