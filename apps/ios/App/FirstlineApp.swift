import FirstlineKit
import SwiftUI
import UIKit
import UserNotifications

@main
struct FirstlineApp: App {
    @UIApplicationDelegateAdaptor private var delegate: AppDelegate
    @Environment(\.scenePhase) private var phase

    var body: some Scene {
        WindowGroup {
            RootView()
                .environment(Pager.shared)
        }
        .onChange(of: phase, initial: true) { _, phase in
            if phase == .active { Task { await Pager.shared.opened() } }
        }
        .backgroundTask(.appRefresh(Refresh.name)) { await Refresh.run() }
    }
}

final class AppDelegate: NSObject, UIApplicationDelegate {
    /// The notification center only keeps a weak reference.
    private let notices = Notices()

    func application(
        _ application: UIApplication,
        didFinishLaunchingWithOptions options: [UIApplication.LaunchOptionsKey: Any]? = nil
    ) -> Bool {
        let center = UNUserNotificationCenter.current()
        // Before this returns, or iOS doesn't deliver the button that started the app.
        center.delegate = notices
        center.setNotificationCategories(Notices.categories)
        // Every time: the token can be another one after an update of iOS.
        application.registerForRemoteNotifications()
        return true
    }

    func application(_ application: UIApplication, didRegisterForRemoteNotificationsWithDeviceToken token: Data) {
        Task { await Pager.shared.got(token) }
    }

    func application(_ application: UIApplication, didFailToRegisterForRemoteNotificationsWithError error: any Error) {
        // The address from before goes on working for now, and it asks again whenever the app is opened.
    }

    func application(
        _ application: UIApplication, handleEventsForBackgroundURLSession identifier: String,
        completionHandler: @escaping () -> Void
    ) {
        Acknowledger.shared.finished(completionHandler)
    }
}
