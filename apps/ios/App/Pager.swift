import FirstlineKit
import Foundation
import Observation
import UIKit
import UserNotifications

/// What the screens show, and everything they can ask for. The work itself is in FirstlineKit.
@MainActor @Observable
final class Pager {
    static let shared = Pager(Pager.isDemo)

    private(set) var pairings: [Pairing] = []
    private(set) var pages: [Page] = []
    private(set) var settings: PhoneSettings?
    private(set) var aside: Set<Obstacle.Kind> = []
    /// Pages that somebody is acknowledging right now, by their ID.
    var acknowledging: [String: Acknowledging] = [:]
    /// A link that was opened on this phone, or an empty sheet to scan one.
    var sheet: PairingSheet?

    let here: Installation
    let store: Pairings
    let inbox: Inbox
    let world: World
    let isDemo: Bool
    @ObservationIgnored private let keeper: Keeper
    @ObservationIgnored private var token: Data?
    /// Opened as soon as the app is in front, because iOS refuses it before.
    @ObservationIgnored private var next: URL?

    /// The servers people see. One that was paired again waits to be removed, and has a younger twin.
    var servers: [Pairing] { pairings.filter { !$0.leaving } }

    var obstacles: [Obstacle] { settings.map { Obstacle.all($0, criticalAllowed: here.criticalAllowed) } ?? [] }

    /// Those that nobody has put aside.
    var inTheWay: [Obstacle] { obstacles.filter { !aside.contains($0.id) || !$0.canBePutAside } }

    private init(_ demo: Bool) {
        let here = Installation.here
        var (store, inbox) = (here.pairings, here.inbox)
        var world = World(wait: Connection.wait) { await send($0, version: here.version) }
        #if DEBUG
            if demo, let pairings = try? Demo.pairings(at: Date()), let pages = try? Demo.inbox(at: Date()) {
                (store, inbox, world) = (pairings, pages, World { _ in nil })
            }
        #endif
        (self.here, self.store, self.inbox, self.world, isDemo) = (here, store, inbox, world, demo)
        keeper = Keeper(world: world, pairings: store, inbox: inbox, version: here.version)
    }

    private static var isDemo: Bool {
        #if DEBUG
            ProcessInfo.processInfo.arguments.contains("-demo")
        #else
            false
        #endif
    }

    // MARK: Looking

    /// Reads what's on the phone. It's quick, and changes nothing.
    func read() async {
        settings = isDemo ? demoSettings : await PhoneSettings.now()
        pages = inbox.all()
        if let all = try? store.all() { pairings = all }
    }

    /// Somebody looks at the app.
    func opened() async {
        startFresh()
        if let next {
            self.next = nil
            await UIApplication.shared.open(next)
        }
        var notes = Notes.read(here.notes) ?? Notes()
        await read()
        notes.aside = Obstacle.stillAside(notes.aside, obstacles)
        aside = notes.aside
        try? notes.write(here.notes)
        guard !isDemo else { return }
        UIApplication.shared.registerForRemoteNotifications()
        // Pages that came before the phone was unlocked for the first time are only on the screen so far.
        await tidy()
        await Acknowledger.shared.resume()
        Notices.removeStatus(of: pages)
        await world.refresh(inbox)
        await tidy()
        if settings?.isVisible == true { await world.reportLate(inbox) }
        await check(opened: true)
    }

    /// Something arrived while the app is in front.
    func arrived() async {
        await read()
        await tidy()
    }

    /// The keychain outlives an app that was deleted, but nobody expects a new one to know the old servers. This is
    /// only certain while somebody looks at the app: before the phone is unlocked, nothing on it can be read.
    private func startFresh() {
        guard !isDemo, UIApplication.shared.isProtectedDataAvailable,
            !FileManager.default.fileExists(atPath: here.notes.path),
            // Only once it's certain that this doesn't happen again, or the next time takes a server that's in use.
            (try? Notes().write(here.notes)) != nil
        else { return }
        try? store.removeAll()
    }

    func putAside(_ kind: Obstacle.Kind) {
        aside.insert(kind)
        var notes = Notes()
        notes.aside = aside
        try? notes.write(here.notes)
    }

    /// Takes away notifications that say nothing new. Then the list is read again.
    func tidy() async {
        await Notices.removeOutdated()
        // Reading the notifications can put old messages back.
        inbox.tidy(at: Date())
        await read()
    }

    /// The page that a notification is about.
    func find(_ info: Arrival.Info, at arrived: Date) -> Page? { inbox.find(info, store, at: arrived) }

    /// Where to read more about a page: its incident, or the console of its server.
    func address(of page: Page) -> URL? {
        let all = ((try? store.all()) ?? pairings).filter { !$0.isForgotten }
        return page.message.url ?? (all.first { $0.id == page.pairing } ?? all.first)?.server.url
    }

    func open(_ page: Page) async {
        guard let url = address(of: page) else { return }
        await Notices.remove(inbox.about(page))
        await open(url)
    }

    func open(_ url: URL) async {
        guard UIApplication.shared.applicationState == .active else { return next = url }
        await UIApplication.shared.open(url)
    }

    // MARK: Settings

    /// Asks for what this build may have. Whether it was allowed is in `settings` afterwards.
    func askForNotifications() async {
        var options: UNAuthorizationOptions = [.alert, .sound]
        if here.criticalAllowed { options.insert(.criticalAlert) }
        _ = try? await UNUserNotificationCenter.current().requestAuthorization(options: options)
        await read()
    }

    func solve(_ obstacle: Obstacle) async {
        if obstacle.button == .ask {
            await askForNotifications()
            // iOS only asks once. After that, it's a switch in the settings.
            guard obstacles.contains(where: { $0.id == obstacle.id }) else { return }
        }
        await openSettings()
    }

    func openSettings() async {
        guard let url = URL(string: UIApplication.openNotificationSettingsURLString) else { return }
        await UIApplication.shared.open(url)
    }

    // MARK: Being reached

    func got(_ token: Data) async {
        self.token = token
        await check(opened: false)
    }

    /// What the relay has to know. Nil until Apple has given a token.
    private func phone() async -> Registration? {
        guard let token else { return nil }
        let critical = await PhoneSettings.now().critical == .on
        #if targetEnvironment(simulator)
            let sandbox = true
        #else
            let profile = Bundle.main.url(forResource: "embedded", withExtension: "mobileprovision")
            let sandbox = Registration.isSandbox(profile: profile.flatMap { try? Data(contentsOf: $0) })
        #endif
        return Registration(token: token, critical: critical, sandbox: sandbox, relay: here.relay)
    }

    func check(opened: Bool) async {
        guard !isDemo else { return }
        for lost in await keeper.check(await phone(), opened: opened) { await Notices.lost(lost.server) }
        await read()
        await Refresh.plan(await keeper.next())
    }

    // MARK: Pairing

    func pair(_ link: PairingLink, name: String) async throws -> Pairing {
        UIApplication.shared.registerForRemoteNotifications()
        for _ in 0..<40 where token == nil { try await Task.sleep(for: .seconds(0.25)) }
        guard let phone = await phone() else { throw Pairer.Failed(message: Words.noToken) }
        let pairing = try await Pairer(world: world, pairings: store, version: here.version)
            .pair(link, name: name, phone: phone)
        await read()
        return pairing
    }

    /// Sends a test and waits for it. Nil when it arrived.
    func test(_ pairing: Pairing) async -> String? {
        // One that somebody planned may come at the same moment. It proves the same.
        let start = Date()
        if let problem = await Pairer(world: world, pairings: store, version: here.version).test(pairing) {
            Task { await check(opened: false) }
            return problem
        }
        let arrived = await world.testArrives(from: pairing, in: inbox, since: start)
        await read()
        // The answer may have said that the server needs another address.
        Task { await check(opened: false) }
        guard settings?.isVisible == true else { return Words.needsNotifications }
        return arrived ? nil : Words.nothingArrivedMeaning
    }

    func unpair(_ pairing: Pairing) async -> Keeper.Unpaired {
        let done = await keeper.unpair(pairing)
        if done == .done { await clear(pairing) }
        await read()
        return done
    }

    func forget(_ pairing: Pairing) async {
        try? await keeper.forget(pairing)
        await clear(pairing)
        await read()
    }

    private func clear(_ pairing: Pairing) async {
        let pages = inbox.all().filter { $0.pairing == pairing.id }
        Acknowledger.shared.forget(pages)
        await Notices.remove(pages)
        inbox.removeAll(from: pairing.id)
    }

    // MARK: A demo

    /// Pages don't show on the lock screen, and nothing else is in the way.
    private var demoSettings: PhoneSettings {
        PhoneSettings(
            permission: .allowed, sounds: .on, lockScreen: .off, banners: .on, center: .on, timeSensitive: .on,
            critical: here.criticalAllowed ? .on : .missing)
    }
}

struct PairingSheet: Identifiable {
    let id = UUID()
    var link: PairingLink?
    var problem: String?

    /// From a link that was opened on this phone.
    static func opened(_ url: URL) -> PairingSheet {
        do throws(PairingLink.Refused) {
            return PairingSheet(link: try PairingLink(url.absoluteString))
        } catch {
            return PairingSheet(problem: Words.refused(error))
        }
    }
}
