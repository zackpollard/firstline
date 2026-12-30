import Foundation
import Testing

@testable import FirstlineKit

/// How far two colours are apart, by WCAG 2.
private func contrast(_ one: UInt32, _ two: UInt32) -> Double {
    func part(_ colour: UInt32, _ shift: UInt32) -> Double {
        let value = Double(colour >> shift & 0xff) / 255
        return value <= 0.04045 ? value / 12.92 : pow((value + 0.055) / 1.055, 2.4)
    }
    func light(_ colour: UInt32) -> Double {
        0.2126 * part(colour, 16) + 0.7152 * part(colour, 8) + 0.0722 * part(colour, 0)
    }
    return (max(light(one), light(two)) + 0.05) / (min(light(one), light(two)) + 0.05)
}

/// The list, acknowledging, and what's in the way of a page.
struct PageTests {
    let inbox = Inbox(folder())
    let start = Date(timeIntervalSince1970: 1_798_081_200)

    @discardableResult
    func add(_ ack: String?, incident: Int = 1, ago seconds: TimeInterval = 0, from pairing: Pairing? = nil) throws
        -> Page
    {
        let page = Page(
            Message(
                title: "Photos is down", url: URL(string: "https://firstline.example.com/app/incidents/\(incident)"),
                ackURL: ack.flatMap { URL(string: "https://firstline.example.com/ack/" + $0) },
                sentAt: start.addingTimeInterval(-seconds)),
            from: pairing, at: start.addingTimeInterval(-seconds))
        try inbox.add(page)
        return page
    }

    @Test func newestFirstAndNotForEver() throws {
        for (index, days) in [3, 1, 40, 2].enumerated() { try add("\(index)", ago: Double(days) * 86_400) }
        inbox.tidy(at: start)
        #expect(inbox.all().map { $0.message.ackURL?.lastPathComponent } == ["1", "3", "0"])
        for index in 0..<120 { try add("many\(index)", ago: Double(index)) }
        inbox.tidy(at: start)
        #expect(inbox.all().count == 100)
        #expect(inbox.all().first?.message.ackURL?.lastPathComponent == "many0")
    }

    @Test func aPressSurvivesABusyInbox() throws {
        let old = try add("old", ago: 120)
        let expired = try add("expired", ago: 30 * 86_400)
        for page in [old, expired] { inbox.change(page.id) { $0.pressedAt = start } }
        for index in 0..<100 { try add("many\(index)", ago: Double(index)) }
        inbox.tidy(at: start)
        #expect(inbox.all().count == 101 && inbox.page(expired.id) == nil)
        #expect(inbox.page(old.id)?.pressedAt == start)
        inbox.tidy(at: start.addingTimeInterval(Acknowledging.patience))
        #expect(inbox.all().count == 100 && inbox.page(old.id) == nil)
    }

    @Test func oneAcknowledgementForTheIncident() throws {
        let old = try add("old", ago: 60)
        let newer = Page(
            Message(
                title: "Still down", url: URL(string: "https://firstline.example.com/app/incidents/1#needs"),
                ackURL: URL(string: "https://firstline.example.com/ack/new")),
            from: nil, at: start)
        try inbox.add(newer)
        inbox.change(newer.id) { $0.pressedAt = start }
        let other = try add("other", from: try paired(checked: start))
        #expect(Set(inbox.about(old).map(\.id)) == [old.id, newer.id])
        let ended = try add("ended", ago: 120)
        inbox.finish(ended, with: .ended("Merged."), at: start)
        #expect(inbox.page(newer.id)?.state == .waiting)
        inbox.finish(old, with: .acknowledged(by: "Ada"), at: start)
        #expect(inbox.page(newer.id)?.state == .acknowledged(by: "Ada") && inbox.page(newer.id)?.pressedAt == nil)
        #expect(inbox.page(ended.id)?.state == .ended("Merged."))
        #expect(inbox.page(other.id)?.state == .waiting)
        #expect(try add("later").state == .waiting)
    }

    @Test func bothTimesWhenItTookLong() throws {
        let slept = Page(Message(title: "a", sentAt: start.addingTimeInterval(-600)), from: nil, at: start)
        #expect(slept.delay == 600)
        let quick = Page(Message(title: "a", sentAt: start.addingTimeInterval(-59)), from: nil, at: start)
        #expect(quick.delay == nil && quick.sentAt < quick.arrivedAt)
    }

    @Test func damagedFilesAreNotInTheWay() throws {
        try add("a")
        try Data("{".utf8).write(to: inbox.folder.appending(path: "b.json"))
        #expect(inbox.all().count == 1)
    }

    @Test func whichOnesStillWait() async throws {
        let one = try paired(checked: start)
        let two = try paired("https://other.example.com", checked: start)
        try add("waits", incident: 1, from: one)
        try add("done", incident: 2, ago: 10, from: one)
        try add("over", incident: 3, ago: 20, from: one)
        try add("yesterday", incident: 4, ago: 90_000, from: one)
        try add(nil, incident: 5, from: one)
        try add("silent1", incident: 6, from: two)
        try add("silent2", incident: 7, ago: 5, from: two)
        let stage = Stage { call in
            switch call.url.lastPathComponent {
            case "waits": json(200, ["status": "waiting"])
            case "done": json(200, ["status": "acknowledged", "by": "Grace"])
            case "over": failed(410, "ended", "It ended.")
            default: nil
            }
        }
        await stage.world.refresh(inbox)
        let states = Dictionary(
            uniqueKeysWithValues: inbox.all().map { ($0.message.ackURL?.lastPathComponent ?? "-", $0.state) })
        #expect(
            states["waits"] == .waiting && states["done"] == .acknowledged(by: "Grace")
                && states["over"] == .ended("It ended."))
        #expect(stage.calls.allSatisfy { $0.method == "GET" && $0.key == nil })
        #expect(!stage.log.contains("GET yesterday"))
        // A server that doesn't answer isn't asked about every page.
        #expect(stage.log.contains("GET silent1") && !stage.log.contains("GET silent2"))
    }

    @Test func reportedLaterIfTheExtensionCouldNot() async throws {
        let message = { (name: String) in
            Message(title: "a", arrivedURL: URL(string: "https://firstline.example.com/ack/\(name)/arrived"))
        }
        let stage = Stage { _ in Answer(status: 204, body: Data()) }
        try inbox.add(Page(message("new"), from: nil, at: stage.now.addingTimeInterval(-30)))
        try inbox.add(Page(message("old"), from: nil, at: stage.now.addingTimeInterval(-90)))
        await stage.world.reportLate(inbox)
        await stage.world.reportLate(inbox)
        #expect(stage.calls.map(\.url.path) == ["/ack/new/arrived"])
    }

    @Test func waitingForTheTest() async throws {
        let mine = try paired(checked: start)
        let stage = Stage { _ in nil }
        let begin = stage.now
        // Neither a quiet update, a hidden notification, nor a test from another server or from before.
        try inbox.add(Page(Message(title: "Resolved", loud: false, final: true), from: mine, at: begin))
        var hidden = Page(Message(title: "Hidden", final: true), from: mine, at: begin)
        hidden.visible = false
        try inbox.add(hidden)
        try inbox.add(Page(Message(title: "a"), from: mine, at: begin))
        try inbox.add(Page(Message(title: "a", final: true), from: try paired(checked: start), at: begin))
        try inbox.add(Page(Message(title: "a", final: true), from: mine, at: begin.addingTimeInterval(-1)))
        #expect(await !stage.world.testArrives(from: mine, in: inbox, since: begin))
        #expect(stage.now.timeIntervalSince(begin) == 30)
        try inbox.add(Page(Message(title: "a", final: true), from: mine, at: begin.addingTimeInterval(3)))
        stage.pass(5)
        #expect(await stage.world.testArrives(from: mine, in: inbox, since: begin))
        #expect(await Stage { _ in nil }.world.testArrives(from: mine, in: inbox, since: begin))
    }

    @Test func acknowledged() async throws {
        let url = try #require(URL(string: "https://firstline.example.com/ack/abc"))
        let stage = Stage { _ in json(200, ["status": "acknowledged", "by": "Ada"]) }
        #expect(await stage.world.acknowledge(url) == .acknowledged(by: "Ada"))
        #expect(stage.log == ["POST abc"] && stage.pauses.isEmpty)
    }

    @Test func noTryBeginsAfterItGaveUp() {
        let pressed = Date(timeIntervalSince1970: 1_798_081_200)
        let can = { (seconds: TimeInterval) in
            Acknowledging.canTry(after: 30, pressed: pressed, at: pressed.addingTimeInterval(seconds))
        }
        #expect(can(0) && can(569))
        #expect(!can(570) && !can(600))
        #expect(!Acknowledging.canTry(after: 30, pressed: nil, at: pressed))
    }

    @Test func neverAcknowledgedBeforeFirstlineSaysSo() async throws {
        let url = try #require(URL(string: "https://firstline.example.com/ack/abc"))
        for answer in [
            nil, Answer(status: 200, body: Data("<html>Sign in</html>".utf8)), json(200, ["ok": true]),
            json(200, ["status": "waiting"]), json(200, ["status": "handed_over"]), failed(500, "server"),
            failed(429, "too_many", after: 600), Answer(status: 404, body: Data("404 page not found".utf8)),
        ] {
            let stage = Stage { _ in answer }
            let begin = stage.now
            #expect(await stage.world.acknowledge(url) == .gaveUp)
            #expect(Array(stage.pauses.prefix(7)) == [2, 5, 10, 20, 30, 30, 30])
            #expect((570...610).contains(stage.now.timeIntervalSince(begin)))
        }
        let count = Counter()
        let late = Stage { _ in count.next() < 4 ? nil : json(200, ["status": "acknowledged"]) }
        #expect(await late.world.acknowledge(url) == .acknowledged(by: nil))
        #expect(late.pauses == [2, 5, 10])
    }

    @Test func whatFirstlineRefuses() async throws {
        let url = try #require(URL(string: "https://firstline.example.com/ack/abc"))
        #expect(await Stage { _ in failed(410, "ended") }.world.acknowledge(url) == .ended("It says why."))
        let refused = await Stage { _ in failed(404, "unknown") }.world.acknowledge(url)
        #expect(refused == .refused("It says why."))
        // Then the page isn't acknowledged, and the list mustn't say so.
        #expect(refused.state == nil && Acknowledging.gaveUp.state == nil)
    }

    @Test func resumingAPressDoesNotBuyAnotherTenMinutes() async throws {
        let url = try #require(URL(string: "https://firstline.example.com/ack/abc"))
        let stage = Stage { _ in nil }
        let since = stage.now
        stage.pass(Acknowledging.patience - 5)
        #expect(await stage.world.acknowledge(url, since: since) == .gaveUp)
        #expect(stage.now.timeIntervalSince(since) == Acknowledging.patience)
        #expect(await stage.world.acknowledge(url, since: since) == .gaveUp)
        #expect(stage.log == ["POST abc"])
    }

    @Test func stoppedWhenTheAppHasToSleep() async throws {
        let url = try #require(URL(string: "https://firstline.example.com/ack/abc"))
        let world = World(wait: { try? await Task.sleep(for: .seconds($0)) }, send: { _ in nil })
        let trying = Task { await world.acknowledge(url) }
        try await Task.sleep(for: .milliseconds(50))
        trying.cancel()
        #expect(await trying.value == .gaveUp)
    }

    @Test func whatItSaysMeanwhile() {
        let trying = Acknowledging.trying(since: start)
        #expect(trying.words(at: start.addingTimeInterval(14)) == "Acknowledging…")
        #expect(trying.words(at: start.addingTimeInterval(15)) == "Not acknowledged yet: no connection to Firstline")
        #expect(Acknowledging.acknowledged(by: "Ada").words(at: start) == "Acknowledged by Ada")
        #expect(Acknowledging.acknowledged(by: nil).words(at: start) == "Acknowledged")
        #expect(Acknowledging.gaveUp.words(at: start) == "Firstline can't be reached, and goes on paging.")
    }

    @Test func whatTheListSaysOfAPress() throws {
        var page = try add("a")
        let trying = Acknowledging.trying(since: start)
        let later = start.addingTimeInterval(601)
        #expect(Acknowledging.shown(nil, page, at: start) == nil)
        #expect(Acknowledging.shown(trying, page, at: start.addingTimeInterval(599)) == trying)
        // iOS stopped the app, so nobody has been trying since.
        #expect(Acknowledging.shown(trying, page, at: later) == .gaveUp)
        #expect(Acknowledging.shown(.refused("No."), page, at: later) == .refused("No."))
        // Firstline's own word counts more, for example from the check when the app was opened.
        page.state = .acknowledged(by: "Ada")
        #expect(Acknowledging.shown(trying, page, at: start) == nil)

        var all = ["tried": trying, "left": trying, "refused": .refused("No.")]
        all.giveUp(except: ["tried"])
        #expect(all == ["tried": trying, "left": .gaveUp, "refused": .refused("No.")])
    }

    @Test func outdatedNotifications() throws {
        let first = try add("a", ago: 300)
        let second = try add("b", ago: 200)
        let other = try add("c", incident: 2, ago: 250)
        let notice = { (page: Page) in Notice(id: "n-" + page.id, page: page.id) }
        let all = [first, second, other].map(notice) + [Notice(id: "fixed", page: nil), Notice(id: "?", page: "gone")]
        // Without an incident, a message replaces nothing.
        let tests = try ["Night test", "Firstline test"].map { title in
            let page = Page(Message(title: title, final: true), from: nil, at: start)
            try inbox.add(page)
            return notice(page)
        }
        #expect(Notice.outdated(all + tests, inbox.all()) == ["n-" + first.id])
        #expect(Notice.about([first], all) == ["n-" + first.id])
        // Another server can't take a page away by naming the same incident.
        try add("evil", from: try paired("https://other.example.com", checked: start))
        #expect(Notice.outdated([notice(second)], inbox.all()) == [])

        // The button on the newest one takes that notification away by itself. The one before it has to go too.
        inbox.change(second.id) { $0.state = .acknowledged(by: "Ada") }
        #expect(Notice.outdated([notice(first), notice(other)], inbox.all()) == ["n-" + first.id])

        // A later page about the same incident is a new one.
        let third = try add("d", ago: 100)
        #expect(Notice.outdated([notice(third), notice(other)], inbox.all()) == [])
        inbox.change(third.id) { $0.state = .ended("It ended.") }
        let fourth = try add("e", ago: 50)
        #expect(Notice.outdated([notice(third), notice(fourth)], inbox.all()) == ["n-" + third.id])
    }

    static let allowed = PhoneSettings(
        permission: .allowed, sounds: .on, lockScreen: .on, banners: .on, center: .on, timeSensitive: .on,
        critical: .missing)

    func kinds(_ change: (inout PhoneSettings) -> Void, critical: Bool = false) -> [Obstacle.Kind] {
        var phone = Self.allowed
        change(&phone)
        return Obstacle.all(phone, criticalAllowed: critical).map(\.id)
    }

    @Test func whatWouldKeepSomebodyAsleep() {
        #expect(kinds { _ in } == [])
        #expect(kinds { $0.permission = .denied } == [.notifications])
        #expect(kinds { $0.permission = .notAsked } == [.notifications])
        #expect(kinds { $0.permission = .quiet } == [.quiet])
        #expect(
            kinds { ($0.sounds, $0.lockScreen, $0.banners) = (.off, .off, .off) } == [.sounds, .lockScreen, .banners])
        #expect(kinds { $0.timeSensitive = .off } == [.timeSensitive])
        // Once Apple allows it, it's worth asking for. Then a Focus isn't in the way either.
        #expect(kinds({ $0.critical = .off }, critical: true) == [.critical])
        #expect(kinds({ ($0.critical, $0.timeSensitive) = (.on, .off) }, critical: true) == [])
        // Without Apple's permission there's nothing to press. The app says it in words instead.
        #expect(kinds { $0.critical = .off } == [])
        let off = Obstacle.all(
            PhoneSettings(
                permission: .denied, sounds: .off, lockScreen: .off, banners: .off, center: .off, timeSensitive: .off,
                critical: .off), criticalAllowed: true)
        #expect(off.map(\.canBePutAside) == [false] && off.map(\.button) == [.settings])
    }

    @Test func putAsideUntilItChanges() {
        let sounds = Obstacle.all(
            {
                var phone = Self.allowed; phone.sounds = .off; return phone
            }(), criticalAllowed: false)
        #expect(Obstacle.stillAside([.sounds, .banners], sounds) == [.sounds])
        #expect(Obstacle.stillAside([.sounds], []) == [])
    }

    @Test func whenAPageCouldBeNoticed() {
        #expect(Self.allowed.isVisible)
        for permission in [PhoneSettings.Permission.denied, .notAsked, .quiet] {
            var phone = Self.allowed
            phone.permission = permission
            #expect(!phone.isVisible)
        }
        var nothing = Self.allowed
        (nothing.sounds, nothing.lockScreen, nothing.banners, nothing.center) = (.off, .off, .off, .off)
        #expect(!nothing.isVisible)
    }

    @Test func notesTellAFreshInstall() throws {
        let file = folder().appending(path: "notes.json")
        #expect(Notes.read(file) == nil)
        var notes = Notes()
        notes.aside = [.sounds]
        try notes.write(file)
        #expect(Notes.read(file) == notes)
        try Data("{".utf8).write(to: file)
        #expect(Notes.read(file) == Notes())
    }

    /// Both have to change together, or the app and the console drift apart.
    @Test func theColoursOfTheConsole() throws {
        let css = String(decoding: try file("../web/src/app.css"), as: UTF8.self)
        let themes = css.components(separatedBy: ":root[data-theme='dark']")
        for colour in Palette.allCases {
            for (theme, value) in [(themes[0], colour.light), (themes[1], colour.dark)] {
                let hex = String(value, radix: 16)
                let line = "--\(colour.rawValue): #\(String(repeating: "0", count: 6 - hex.count) + hex);"
                #expect(theme.contains(line), "\(line)")
            }
        }
    }

    @Test func coloursThatCanBeRead() {
        let pairs: [(Palette, Palette)] =
            [.ink, .ink2, .ink3, .okText, .warnText, .badText].map { ($0, .ground) }
            + [(.onCall, .call), (.ground, .ink), (.ink, .surface), (.warnText, .warnSoft), (.badText, .badSoft)]
            + [(.ink, .warnSoft), (.ink, .badSoft), (.ink2, .warnSoft), (.ink2, .badSoft)]
        for (text, behind) in pairs {
            #expect(contrast(text.light, behind.light) >= 4.5, "\(text) on \(behind), light")
            #expect(contrast(text.dark, behind.dark) >= 4.5, "\(text) on \(behind), dark")
        }
    }
}
