import Foundation

#if canImport(FoundationNetworking)
    import FoundationNetworking
#endif

extension Call {
    /// How it goes out. `version` is the app's.
    public func request(version: String) -> URLRequest {
        var request = URLRequest(
            url: url, cachePolicy: .reloadIgnoringLocalAndRemoteCacheData, timeoutInterval: patience)
        request.httpMethod = method
        request.httpBody = body
        request.httpShouldHandleCookies = false
        request.setValue("application/json", forHTTPHeaderField: "Accept")
        request.setValue("Firstline/\(version) (ios)", forHTTPHeaderField: "User-Agent")
        if body != nil { request.setValue("application/json", forHTTPHeaderField: "Content-Type") }
        if let key { request.setValue("Bearer " + key, forHTTPHeaderField: "Authorization") }
        return request
    }
}

extension Answer {
    /// The most that's read of an answer.
    static let largest = 64 << 10

    public init?(_ response: URLResponse?, _ body: Data) {
        guard let response = response as? HTTPURLResponse, body.count <= Self.largest else { return nil }
        // A date is allowed there as well. Nobody the app talks to sends one.
        let after = response.value(forHTTPHeaderField: "Retry-After").flatMap { TimeInterval($0) }
        self.init(status: response.statusCode, body: body, retryAfter: after.map { min(max($0, 0), 86_400) })
    }
}

/// Sends a call and reads the answer. It keeps no cookies and no cache, and doesn't follow a redirect, because that's
/// somebody's sign-in page. Only certificates that the phone trusts are good enough.
public func send(_ call: Call, version: String) async -> Answer? {
    let reader = Reader()
    let settings = URLSessionConfiguration.ephemeral
    settings.timeoutIntervalForRequest = call.patience
    settings.timeoutIntervalForResource = call.patience
    settings.httpCookieAcceptPolicy = .never
    settings.urlCache = nil
    let session = URLSession(configuration: settings, delegate: reader, delegateQueue: nil)
    let task = session.dataTask(with: call.request(version: version))
    return await withTaskCancellationHandler {
        await withCheckedContinuation { waiting in
            reader.start(waiting)
            task.resume()
            session.finishTasksAndInvalidate()
        }
    } onCancel: {
        task.cancel()
    }
}

/// Every method is called on the session's own queue, one after the other, so nothing here needs a lock.
private final class Reader: NSObject, URLSessionDataDelegate, @unchecked Sendable {
    private var waiting: CheckedContinuation<Answer?, Never>?
    private var body = Data()

    /// Before the task starts, so the queue has nothing to do yet.
    func start(_ waiting: CheckedContinuation<Answer?, Never>) { self.waiting = waiting }

    func urlSession(_ session: URLSession, dataTask: URLSessionDataTask, didReceive data: Data) {
        body.append(data)
        if body.count > Answer.largest { dataTask.cancel() }
    }

    func urlSession(
        _ session: URLSession, task: URLSessionTask, willPerformHTTPRedirection response: HTTPURLResponse,
        newRequest request: URLRequest, completionHandler: @escaping @Sendable (URLRequest?) -> Void
    ) {
        completionHandler(nil)
    }

    func urlSession(_ session: URLSession, task: URLSessionTask, didCompleteWithError error: (any Error)?) {
        waiting?.resume(returning: error == nil ? Answer(task.response, body) : nil)
        waiting = nil
    }
}
