import FirstlineKit
import Foundation
import UIKit
import UserNotifications

/// Acknowledges a page, also when iOS puts the app to sleep in the middle of it. Three things run at once:
///
/// - The app itself tries, for as long as iOS lets it: about half a minute with the phone locked.
/// - A background transfer goes on without the app. iOS starts it when it likes, so it's only the second best.
/// - A loud notification is planned for the end, and withdrawn as soon as there's an answer. So whatever happens,
///   nobody goes on sleeping because they pressed a button that did nothing.
@MainActor
final class Acknowledger {
    static let shared = Acknowledger()

    private var running: [String: Task<Void, Never>] = [:]
    private var tries: [String: Task<Acknowledging, Never>] = [:]
    /// Pages of a server that was removed from this phone. An answer can still be on its way.
    private var gone: Set<String> = []
    private let transfers = Transfers()
    private let session: URLSession
    /// Between two transfers.
    private static let pause: TimeInterval = 30

    /// A session with this name also finds the transfers that an earlier run of the app began.
    private init() {
        let settings = URLSessionConfiguration.background(withIdentifier: "acknowledge")
        settings.timeoutIntervalForResource = Acknowledging.patience
        settings.httpCookieAcceptPolicy = .never
        settings.httpShouldSetCookies = false
        session = URLSession(configuration: settings, delegate: transfers, delegateQueue: .main)
    }

    /// `notices` is for a button in a notification, whose answer has to be one too.
    func press(_ page: Page, _ info: Arrival.Info, notices: Bool, since: Date? = nil) async {
        guard page.state == .waiting, let url = page.message.ackURL else { return }
        if let running = running[page.id] { return await running.value }
        let task = Task { await self.run(page, info, url, notices: notices, since: since) }
        running[page.id] = task
        await task.value
        running[page.id] = nil
    }

    /// Goes on with what was pressed before iOS put the app to sleep. Whoever looks at the app sees it there.
    func resume() async {
        let unanswered = await unanswered()
        Pager.shared.acknowledging.giveUp(except: Set(running.keys).union(unanswered.map(\.0.id)))
        for (page, info) in unanswered { Task { await press(page, info, notices: false, since: page.pressedAt) } }
    }

    private func unanswered() async -> [(Page, Arrival.Info)] {
        await Notices.unanswered().compactMap { info in Pager.shared.find(info, at: Date()).map { ($0, info) } }
    }

    private func run(_ page: Page, _ info: Arrival.Info, _ url: URL, notices: Bool, since original: Date?) async {
        let since = original ?? Date()
        Pager.shared.acknowledging[page.id] = .trying(since: since)
        // Resuming a press must leave the original alarm in place.
        if original == nil {
            Pager.shared.inbox.change(page.id) { $0.pressedAt = since }
            await Notices.failure(Words.goesOnPaging, page, info, again: true, after: Acknowledging.patience)
        }
        // Its server can be removed at every "await", also while the notification for the end is being planned.
        if gone.contains(page.id) { return takeBack(page) }
        if notices {
            await Notices.status(Words.acknowledging, page, info)
            await Notices.status(
                Acknowledging.trying(since: .distantPast).words(at: since), page, info, after: Acknowledging.late)
            if gone.contains(page.id) { return takeBack(page) }
        }
        if original == nil && !Pager.shared.isDemo { transfer(url) }

        let world = Pager.shared.world
        let trying = Task { await world.acknowledge(url, since: since) }
        tries[page.id] = trying
        let awake = Awake("acknowledge") { trying.cancel() }
        let done = await trying.value
        tries[page.id] = nil
        // Stopped by iOS and not by its own patience. The transfer and the planned notification go on.
        if !trying.isCancelled || done != .gaveUp { await settle(done, page, info, notices: notices) }
        awake.end()
    }

    /// An answer from the background transfer, maybe in an app that iOS has just started for it.
    func answered(_ outcome: Outcome, for url: URL) async {
        let done = Acknowledging(outcome)
        guard let (page, info) = await unanswered().first(where: { $0.0.message.ackURL == url }) else {
            // The planned notification has gone off, and says that Firstline goes on paging. That's no longer true.
            // Without a page that waits, somebody has the answer already.
            if let done, done.state != nil,
                let page = Pager.shared.inbox.all().first(where: { $0.message.ackURL == url && $0.state == .waiting })
            {
                await settle(done, page, Arrival.Info(page: page.id), notices: true)
            }
            return
        }
        if let done {
            await settle(done, page, info, notices: true)
            return
        }
        // Without a saved page, as on a full phone, the notification that's still planned says that there's time.
        let saved = Pager.shared.inbox.page(page.id)
        if saved.map({ Acknowledging.canTry(after: Self.pause, pressed: $0.pressedAt, at: Date()) }) ?? true {
            transfer(url, after: Self.pause)
        }
    }

    /// Nothing more comes of these pages, because their server was removed from this phone.
    func forget(_ pages: [Page]) {
        for page in pages {
            gone.insert(page.id)
            tries[page.id]?.cancel()
            Pager.shared.acknowledging[page.id] = nil
            if let url = page.message.ackURL { stop(url) }
            takeBack(page)
        }
    }

    private func takeBack(_ page: Page) {
        Notices.withdraw(page.id)
        Notices.removeStatus(of: [page])
    }

    private func settle(_ done: Acknowledging, _ page: Page, _ info: Arrival.Info, notices: Bool) async {
        guard !gone.contains(page.id) else { return }
        // The other transfer, or another page about this incident, may already have settled it.
        if let saved = Pager.shared.inbox.page(page.id), saved.state != .waiting { return }
        Pager.shared.acknowledging[page.id] = done
        // When the app gives up, a transfer can already have reached Firstline. Its answer still counts.
        if done != .gaveUp {
            Notices.withdraw(page.id)
            if let url = page.message.ackURL { stop(url) }
        }
        if let state = done.state {
            Pager.shared.inbox.finish(page, with: state, at: Date())
            Pager.shared.acknowledging[page.id] = nil
            if notices { await Notices.status(done.words(at: Date()), page, info) }
        } else {
            Pager.shared.inbox.change(page.id) { $0.pressedAt = nil }
        }
        if case .refused(let message) = done { await Notices.failure(message, page, info, again: false) }
        if gone.contains(page.id) { takeBack(page) }
        await Pager.shared.tidy()
    }

    private func transfer(_ url: URL, after seconds: TimeInterval = 15) {
        let task = session.downloadTask(with: Call.acknowledge(url).request(version: Pager.shared.here.version))
        // The app tries by itself first. The transfer is for when it can't any more.
        task.earliestBeginDate = Date().addingTimeInterval(seconds)
        task.countOfBytesClientExpectsToSend = 1024
        task.countOfBytesClientExpectsToReceive = 4096
        task.resume()
    }

    private func stop(_ url: URL) {
        session.getAllTasks { tasks in
            for task in tasks where task.originalRequest?.url == url { task.cancel() }
        }
    }

    /// iOS has finished transfers for the app, and wants to know when their answers were read.
    func finished(_ completion: @escaping () -> Void) { transfers.completion = completion }
}

/// What comes back from the background transfers, on the main queue.
private final class Transfers: NSObject, URLSessionDownloadDelegate {
    @MainActor var completion: (() -> Void)?
    /// What's still being done with the answers, one after the other.
    @MainActor private var work: Task<Void, Never>?

    func urlSession(_ session: URLSession, downloadTask: URLSessionDownloadTask, didFinishDownloadingTo location: URL) {
        // The file is gone when this returns. A sign-in page behind a redirect ends up here too, and says nothing.
        let body = (try? Data(contentsOf: location)) ?? Data()
        answer(Answer(downloadTask.response, body), to: downloadTask)
    }

    func urlSession(_ session: URLSession, task: URLSessionTask, didCompleteWithError error: (any Error)?) {
        guard let error, (error as? URLError)?.code != .cancelled else { return }
        answer(nil, to: task)
    }

    func urlSessionDidFinishEvents(forBackgroundURLSession session: URLSession) {
        MainActor.assumeIsolated {
            _ = Task {
                await work?.value
                completion?()
                completion = nil
            }
        }
    }

    private func answer(_ answer: Answer?, to task: URLSessionTask) {
        guard let url = task.originalRequest?.url else { return }
        let outcome = Outcome(answer, to: .acknowledge)
        MainActor.assumeIsolated {
            let before = work
            work = Task {
                await before?.value
                await Acknowledger.shared.answered(outcome, for: url)
            }
        }
    }
}
