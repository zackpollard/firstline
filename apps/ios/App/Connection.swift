import Foundation
import Network

enum Connection {
    /// Waits this long, or until the network comes back.
    @Sendable static func wait(_ seconds: TimeInterval) async {
        let (waiting, end) = AsyncStream<Void>.makeStream()
        let monitor = NWPathMonitor()
        let watch = Watch()
        monitor.pathUpdateHandler = { if watch.isBack($0.status == .satisfied) { end.finish() } }
        monitor.start(queue: DispatchQueue(label: "network"))
        let clock = Task {
            try? await Task.sleep(for: .seconds(seconds))
            end.finish()
        }
        // This also ends when the task is cancelled.
        for await _ in waiting {}
        clock.cancel()
        monitor.cancel()
    }

    /// Only the monitor's own queue uses it.
    private final class Watch: @unchecked Sendable {
        private var gone = false

        func isBack(_ there: Bool) -> Bool {
            if !there { gone = true }
            return there && gone
        }
    }
}
