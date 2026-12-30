import Foundation

/// A push message after unsealing. Every field that's missing has the meaning that docs/apps.md gives it.
public struct Message: Codable, Equatable, Sendable {
    public var title: String
    public var body: String
    /// The incident in the console.
    public var url: URL?
    /// Acknowledges the page. Whoever has it can do that, so it's as secret as the message.
    public var ackURL: URL?
    public var arrivedURL: URL?
    public var sentAt: Date?
    public var urgent: Bool
    /// It has to be heard. Only the server can say that something needn't be.
    public var loud: Bool
    /// Nobody has to respond, as with a test.
    public var final: Bool

    /// Something woke the phone, and it's better to look once for nothing.
    public static let unreadable = Message(title: Words.needsYou, body: Words.openToSee)

    public init(
        title: String, body: String = "", url: URL? = nil, ackURL: URL? = nil, arrivedURL: URL? = nil,
        sentAt: Date? = nil, urgent: Bool = false, loud: Bool = true, final: Bool = false
    ) {
        (self.title, self.body, self.sentAt) = (title, body, sentAt)
        (self.url, self.ackURL, self.arrivedURL) = (url, ackURL, arrivedURL)
        (self.urgent, self.loud, self.final) = (urgent, loud, final)
    }

    /// Nil when it isn't JSON or has no title.
    public init?(_ text: Data, localhost: Bool = Build.takesLocalhost) {
        guard let json = JSON.object(in: text), let sent = json.text("title") else { return nil }
        let title = cleaned(sent, lines: false)
        guard !title.isEmpty else { return nil }
        self.init(
            title: title, body: cleaned(json.text("body") ?? "", lines: true),
            url: link(json.text("url"), localhost: localhost),
            ackURL: link(json.text("ackUrl"), localhost: localhost),
            arrivedURL: link(json.text("arrivedUrl"), localhost: localhost),
            sentAt: moment(json.text("sentAt")),
            urgent: json.bool("urgent") ?? false, loud: json.bool("loud") ?? true, final: json.bool("final") ?? false)
    }

    /// The same message has the same name, however often a push service brings it. Nil when it can't be told.
    var name: String? { (ackURL ?? arrivedURL).map(Self.name) }

    /// The page that this address acknowledges.
    public static func name(_ acknowledge: URL) -> String { String(hash(acknowledge.absoluteString).prefix(32)) }
}

/// Alerts can contain anything. Control characters go, and so do the marks that turn the direction of text around.
func cleaned(_ text: String, lines: Bool) -> String {
    var kept = String.UnicodeScalarView()
    for mark in text.unicodeScalars {
        switch mark.properties.generalCategory {
        case .control where !(lines && mark == "\n"): continue
        case .lineSeparator, .paragraphSeparator: if lines { kept.append("\n") }
        case _ where mark.properties.isBidiControl: continue
        default: kept.append(mark)
        }
    }
    return String(kept).trimmingCharacters(in: .whitespacesAndNewlines)
}
