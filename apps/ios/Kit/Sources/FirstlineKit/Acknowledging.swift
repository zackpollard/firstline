import Foundation

/// Acknowledging a page after somebody pressed the button and put the phone away. Nothing the app does matters more.
public enum Acknowledging: Equatable, Sendable {
    /// It never says "Acknowledged" before Firstline does.
    case trying(since: Date)
    case acknowledged(by: String?)
    case ended(String)
    /// Firstline doesn't take it from here. The page still waits.
    case refused(String)
    case gaveUp

    /// Until then there's a try every now and then.
    public static let patience: TimeInterval = 600
    /// After this long it's worth saying that there's no connection.
    public static let late: TimeInterval = 15
    static let pauses: [TimeInterval] = [2, 5, 10, 20, 30]

    /// What an answer means for it. Nil when it has to be tried again.
    public init?(_ outcome: Outcome) {
        switch outcome {
        case .acknowledged(let by): self = .acknowledged(by: by)
        case .ended(let message): self = .ended(message)
        case .show(_, let message): self = .refused(message)
        default: return nil
        }
    }

    /// Whether another try can still begin before the phone says that it gave up.
    public static func canTry(after pause: TimeInterval, pressed: Date?, at now: Date) -> Bool {
        pressed.map { now.timeIntervalSince($0) + pause < patience } ?? false
    }

    /// Nothing more comes after this.
    public var isDone: Bool { if case .trying = self { false } else { true } }

    public func words(at now: Date) -> String {
        switch self {
        case .trying(let since): now.timeIntervalSince(since) < Self.late ? Words.acknowledging : Words.notYet
        case .acknowledged(let by): Words.acknowledged(by: by)
        case .ended(let message), .refused(let message): message
        case .gaveUp: Words.goesOnPaging
        }
    }

    /// What the list says about a page whose button was pressed. Nil when the page itself says what became of it.
    public static func shown(_ pressed: Acknowledging?, _ page: Page, at now: Date) -> Acknowledging? {
        guard page.state == .waiting, let pressed else { return nil }
        // iOS can stop the app in the middle of it, and then nobody is trying any more.
        if case .trying(let since) = pressed, now.timeIntervalSince(since) > patience { return .gaveUp }
        return pressed
    }

    /// What the list keeps of it. Nil when the page still waits.
    public var state: Page.State? {
        switch self {
        case .acknowledged(let by): .acknowledged(by: by)
        case .ended(let message): .ended(message)
        case .trying, .refused, .gaveUp: nil
        }
    }
}

extension [String: Acknowledging] {
    /// Whatever nobody is trying any more has to be offered again, instead of looking as if somebody were.
    public mutating func giveUp(except tried: Set<String>) {
        for (page, state) in self where !state.isDone && !tried.contains(page) { self[page] = .gaveUp }
    }
}

extension World {
    /// Tries until there's an answer, somebody cancels it, or the time is over.
    public func acknowledge(_ url: URL, since: Date? = nil) async -> Acknowledging {
        let end = (since ?? now()).addingTimeInterval(Acknowledging.patience)
        var tries = 0
        while now() < end && !Task.isCancelled {
            var call = Call.acknowledge(url)
            call.patience = min(call.patience, max(1, end.timeIntervalSince(now())))
            if let done = Acknowledging(await ask(call)) { return done }
            let pause = Acknowledging.pauses[min(tries, Acknowledging.pauses.count - 1)]
            tries += 1
            guard !Task.isCancelled, now().addingTimeInterval(pause) < end else { return .gaveUp }
            await wait(pause)
        }
        return .gaveUp
    }
}
