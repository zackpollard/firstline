import Foundation

public enum Build {
    /// Only a debug build may talk to a server on the developer's own computer without encryption.
    #if DEBUG
        public static let takesLocalhost = true
    #else
        public static let takesLocalhost = false
    #endif
}

/// Where a Firstline is: `https://`, a host and maybe a port, and nothing else.
public struct ServerAddress: Hashable, Sendable, Codable {
    public let text: String

    /// The host, and the port if there is one. That's what people compare before they agree to anything.
    public var shown: String { String(text.drop { $0 != ":" }.dropFirst(3)) }

    /// Nil when it isn't encrypted, or says more than where the server is.
    public init?(_ text: String, localhost: Bool = Build.takesLocalhost) {
        guard let parts = URLComponents(string: text), parts.path.isEmpty || parts.path == "/",
            parts.query == nil, parts.fragment == nil
        else { return nil }
        self.init(parts, localhost: localhost)
    }

    /// The server that a link of its own leads to.
    public init?(of link: URL, localhost: Bool = Build.takesLocalhost) {
        guard let parts = URLComponents(url: link, resolvingAgainstBaseURL: false) else { return nil }
        self.init(parts, localhost: localhost)
    }

    private init?(_ parts: URLComponents, localhost: Bool) {
        guard let scheme = parts.scheme?.lowercased(), let host = parts.encodedHost?.lowercased(), !host.isEmpty,
            parts.user == nil, parts.password == nil,
            scheme == "https" || localhost && scheme == "http" && host == "localhost"
        else { return nil }
        let port = parts.port.flatMap { scheme == "https" && $0 == 443 ? nil : ":\($0)" } ?? ""
        self.text = scheme + "://" + host + port
    }

    public init(from decoder: any Decoder) throws { text = try decoder.singleValueContainer().decode(String.self) }

    public func encode(to encoder: any Encoder) throws {
        var value = encoder.singleValueContainer()
        try value.encode(text)
    }

    public var url: URL? { URL(string: text) }
}

/// An address inside a message, or nil when it isn't one that the app may use.
func link(_ text: String?, localhost: Bool) -> URL? {
    guard let text, text.hasPrefix("https://") || localhost && isLocalhost(text), let url = URL(string: text),
        url.host() != nil
    else { return nil }
    return url
}

private func isLocalhost(_ text: String) -> Bool {
    guard let url = URL(string: text) else { return false }
    return url.scheme == "http" && url.host() == "localhost" && url.user() == nil
}
