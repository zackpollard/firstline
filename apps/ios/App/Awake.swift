import UIKit

/// Keeps the app running after somebody leaves it or locks the phone, for as long as iOS allows. That's about half a
/// minute, and an app that doesn't let go in time is stopped.
@MainActor
final class Awake {
    private var task = UIBackgroundTaskIdentifier.invalid

    init(_ name: String, stopped: @escaping @MainActor () -> Void = {}) {
        task = UIApplication.shared.beginBackgroundTask(withName: name) {
            stopped()
            self.end()
        }
    }

    func end() {
        guard task != .invalid else { return }
        UIApplication.shared.endBackgroundTask(task)
        task = .invalid
    }
}
