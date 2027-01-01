import BackgroundTasks
import Foundation

/// The daily check while nobody looks at the app. iOS decides when it really runs.
enum Refresh {
    /// Also in BGTaskSchedulerPermittedIdentifiers in Info.plist.
    static let name = (Bundle.main.bundleIdentifier ?? "") + ".check"

    static func plan(_ date: Date?) async {
        guard let date else { return BGTaskScheduler.shared.cancel(taskRequestWithIdentifier: name) }
        let request = BGAppRefreshTaskRequest(identifier: name)
        request.earliestBeginDate = date
        // It replaces the one before. It only fails where there's no background work at all, as in the simulator.
        try? BGTaskScheduler.shared.submit(request)
    }

    static func run() async {
        // If iOS stops this halfway, there still has to be a next time.
        await plan(Date().addingTimeInterval(3600))
        await Pager.shared.check(opened: false)
    }
}
