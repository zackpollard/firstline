import FirstlineKit
import Foundation
import UserNotifications

/// iOS starts this for every push, before anything is on the screen. It unseals the page and puts it there.
final class PageService: UNNotificationServiceExtension {
    private var handover: Handover<Arrival.Shown>?

    override func didReceive(
        _ request: UNNotificationRequest, withContentHandler contentHandler: @escaping (UNNotificationContent) -> Void
    ) {
        guard let content = request.content.mutableCopy() as? UNMutableNotificationContent else {
            return contentHandler(request.content)
        }
        // Whatever text came along isn't from a server of this phone, so even that is replaced.
        let handover = Handover(Arrival.Shown.unreadable) { shown in
            content.show(shown)
            contentHandler(content)
        }
        self.handover = handover
        let sealed = Arrival.sealed(in: request.content.userInfo)
        Task {
            let here = Installation.here
            let arrival = Arrival(
                world: World { await send($0, version: here.version) }, pairings: here.pairings, inbox: here.inbox,
                visible: await PhoneSettings.now().isVisible)
            handover.improve(await arrival.show(sealed) { handover.improve($0) })
            handover.now()
        }
        Task {
            try? await Task.sleep(for: .seconds(Arrival.deadline))
            handover.now()
        }
    }

    override func serviceExtensionTimeWillExpire() { handover?.now() }
}
