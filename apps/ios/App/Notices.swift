import FirstlineKit
import Foundation
import UserNotifications

/// The app's own notifications, and what happens when somebody presses something in one.
final class Notices: NSObject, UNUserNotificationCenterDelegate {
    private enum Button: String {
        case acknowledge, open, again

        var action: UNNotificationAction {
            switch self {
            // Without the app and without unlocking the phone: at night, speed matters more.
            case .acknowledge: UNNotificationAction(identifier: rawValue, title: Words.acknowledge)
            case .open: UNNotificationAction(identifier: rawValue, title: Words.open, options: .foreground)
            case .again: UNNotificationAction(identifier: rawValue, title: Words.tryAgain)
            }
        }
    }

    private static let failed = "failed"

    static let categories: Set<UNNotificationCategory> = {
        let category = { (name: String, buttons: [Button]) in
            // Somebody who hides what's on the lock screen still has to know that it's not just any app.
            UNNotificationCategory(
                identifier: name, actions: buttons.map(\.action), intentIdentifiers: [],
                hiddenPreviewsBodyPlaceholder: Arrival.Shown.unreadable.title, options: [])
        }
        return [
            category(Arrival.Shown.Buttons.page.rawValue, [.acknowledge, .open]),
            category(Arrival.Shown.Buttons.word.rawValue, [.open]), category(failed, [.again, .open]),
        ]
    }()

    // MARK: Pressed

    func userNotificationCenter(
        _ center: UNUserNotificationCenter, willPresent notification: UNNotification,
        withCompletionHandler completionHandler: @escaping (UNNotificationPresentationOptions) -> Void
    ) {
        // Just as loud while the app is in front. The extension has already decided how loud that is.
        completionHandler([.banner, .list, .sound])
        Task { @MainActor in await Pager.shared.arrived() }
    }

    func userNotificationCenter(
        _ center: UNUserNotificationCenter, didReceive response: UNNotificationResponse,
        withCompletionHandler completionHandler: @escaping () -> Void
    ) {
        let notification = response.notification
        let info = Arrival.Info(notification.request.content.userInfo)
        let tapped = response.actionIdentifier == UNNotificationDefaultActionIdentifier
        let button = Button(rawValue: response.actionIdentifier) ?? (tapped ? .open : nil)
        let handled = Handover(()) { completionHandler() }
        Task { @MainActor in
            if let page = Pager.shared.find(info, at: notification.date) {
                switch button {
                case .acknowledge, .again: await Acknowledger.shared.press(page, info, notices: true)
                case .open: await Pager.shared.open(page)
                case nil: break
                }
            }
            handled.now()
        }
        // iOS doesn't wait long for this. By then the app has asked for time of its own, and goes on trying.
        Task { @MainActor in
            try? await Task.sleep(for: .seconds(5))
            handled.now()
        }
    }

    // MARK: Said

    /// What stands in the place of a page whose button was pressed.
    static func status(_ words: String, _ page: Page, _ info: Arrival.Info, after seconds: TimeInterval? = nil) async {
        let content = UNMutableNotificationContent()
        (content.title, content.body) = (words, page.message.title)
        content.categoryIdentifier = Arrival.Shown.Buttons.word.rawValue
        content.interruptionLevel = .passive
        await add("status-", page, info, content, after: seconds)
    }

    /// Somebody believes that it's done, so this has to be as loud as the page was.
    static func failure(
        _ why: String, _ page: Page, _ info: Arrival.Info, again: Bool, after seconds: TimeInterval? = nil
    ) async {
        let content = UNMutableNotificationContent()
        (content.title, content.body) = (Words.notAcknowledged, page.message.title + "\n" + why)
        content.categoryIdentifier = again ? failed : Arrival.Shown.Buttons.word.rawValue
        let name = UNNotificationSoundName("page.caf")
        if await PhoneSettings.now().critical == .on {
            content.interruptionLevel = .critical
            content.sound = .criticalSoundNamed(name, withAudioVolume: 1)
        } else {
            content.interruptionLevel = .timeSensitive
            content.sound = UNNotificationSound(named: name)
        }
        await add("failure-", page, info, content, after: seconds)
    }

    private static func add(
        _ kind: String, _ page: Page, _ info: Arrival.Info, _ content: UNMutableNotificationContent,
        after seconds: TimeInterval?
    ) async {
        content.userInfo = info.saved
        content.threadIdentifier = page.thread
        let trigger = seconds.map { UNTimeIntervalNotificationTrigger(timeInterval: $0, repeats: false) }
        let request = UNNotificationRequest(identifier: kind + page.id, content: content, trigger: trigger)
        try? await UNUserNotificationCenter.current().add(request)
    }

    /// Takes back what was planned for the case that nothing comes of it.
    static func withdraw(_ page: String) {
        let center = UNUserNotificationCenter.current()
        center.removePendingNotificationRequests(withIdentifiers: ["status-" + page, "failure-" + page])
        center.removeDeliveredNotifications(withIdentifiers: ["failure-" + page])
    }

    /// Those that were pressed, and that nobody has an answer for yet.
    static func unanswered() async -> [Arrival.Info] {
        await UNUserNotificationCenter.current().pendingNotificationRequests()
            .filter { $0.identifier.hasPrefix("failure-") }
            .map { Arrival.Info($0.content.userInfo) }
    }

    /// What's on the screen, with the page that each is about. It also puts pages in the list that aren't there yet.
    @MainActor
    private static func shown() async -> [Notice] {
        await UNUserNotificationCenter.current().deliveredNotifications()
            .filter { !$0.request.identifier.hasPrefix("status-") }
            .map { shown in
                let info = Arrival.Info(shown.request.content.userInfo)
                return Notice(id: shown.request.identifier, page: Pager.shared.find(info, at: shown.date)?.id)
            }
    }

    @MainActor
    static func removeOutdated() async {
        let shown = await shown()
        let pages = Pager.shared.inbox.all()
        // An answer to an older page can settle a newer one whose timer is still running.
        for info in await unanswered() {
            if let page = pages.first(where: { $0.id == info.page }), page.state != .waiting { withdraw(page.id) }
        }
        let gone = Notice.outdated(shown, pages)
        UNUserNotificationCenter.current().removeDeliveredNotifications(withIdentifiers: gone)
    }

    /// When somebody opens an incident or removes a server.
    @MainActor
    static func remove(_ pages: [Page]) async {
        let gone = Notice.about(pages, await shown())
        UNUserNotificationCenter.current().removeDeliveredNotifications(withIdentifiers: gone)
    }

    /// Whoever opens the app sees in the list what became of a page.
    static func removeStatus(of pages: [Page]) {
        UNUserNotificationCenter.current()
            .removeDeliveredNotifications(withIdentifiers: pages.map { "status-" + $0.id })
    }

    static func lost(_ server: String) async {
        let content = UNMutableNotificationContent()
        (content.title, content.body, content.sound) = (Words.unpairedTitle, Words.unpaired(server), .default)
        let request = UNNotificationRequest(identifier: "lost-" + server, content: content, trigger: nil)
        try? await UNUserNotificationCenter.current().add(request)
    }
}
