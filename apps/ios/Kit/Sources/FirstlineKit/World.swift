import Foundation

/// The clock and the network, so that tests can have their own.
public struct World: Sendable {
    public var now: @Sendable () -> Date
    /// Waits, or less when that's of no use any more: the network came back, or the task was cancelled.
    public var wait: @Sendable (TimeInterval) async -> Void
    /// Nil when nobody answered.
    public var send: @Sendable (Call) async -> Answer?

    public init(
        now: @escaping @Sendable () -> Date = { Date() },
        wait: @escaping @Sendable (TimeInterval) async -> Void = { try? await Task.sleep(for: .seconds($0)) },
        send: @escaping @Sendable (Call) async -> Answer?
    ) {
        (self.now, self.wait, self.send) = (now, wait, send)
    }

    func ask(_ call: Call?, phone: PushAddress? = nil) async -> Outcome {
        guard let call else { return .again(after: nil, message: nil) }
        return Outcome(await send(call), to: call.purpose, phone: phone)
    }

    /// While somebody looks at the app: once more after 2 and after 5 seconds, unless the server wants more time.
    func askNow(_ call: Call?, phone: PushAddress? = nil) async -> Outcome {
        var outcome = await ask(call, phone: phone)
        for pause in [2.0, 5.0] {
            guard case .again(let after, _) = outcome, after ?? 0 <= pause, !Task.isCancelled else { break }
            await wait(pause)
            outcome = await ask(call, phone: phone)
        }
        return outcome
    }
}
