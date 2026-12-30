import Foundation

/// Hands something over once: the best there is so far, as soon as it's finished or the time is up. Whatever comes
/// later is too late.
public final class Handover<Value: Sendable>: @unchecked Sendable {
    private let lock = NSLock()
    private var best: Value
    private var deliver: ((Value) -> Void)?

    public init(_ first: Value, deliver: @escaping (Value) -> Void) {
        (best, self.deliver) = (first, deliver)
    }

    public func improve(_ value: Value) { lock.withLock { best = value } }

    public func now() {
        let (value, deliver) = lock.withLock { () -> (Value, ((Value) -> Void)?) in
            defer { self.deliver = nil }
            return (best, self.deliver)
        }
        deliver?(value)
    }
}
