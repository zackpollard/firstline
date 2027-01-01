import Foundation

/// What the code in the console says. docs/apps.md calls the reasons to refuse one by these names.
public struct PairingLink: Equatable, Sendable {
    public let server: ServerAddress
    public let code: String

    public enum Refused: String, Error, Sendable {
        case notFirstline = "not_firstline"
        case incomplete
        case notHTTPS = "not_https"
    }

    public init(_ text: String, localhost: Bool = Build.takesLocalhost) throws(Refused) {
        // Text that was copied often brings a space or a line break along.
        guard let parts = URLComponents(string: text.trimmingCharacters(in: .whitespacesAndNewlines)),
            parts.scheme?.lowercased() == "firstline", parts.host?.lowercased() == "pair"
        else { throw .notFirstline }
        let says = { (name: String) in parts.queryItems?.first { $0.name == name }?.value ?? "" }
        let (code, server) = (says("code"), says("server"))
        guard !code.isEmpty, !server.isEmpty else { throw .incomplete }
        guard let address = ServerAddress(server, localhost: localhost) else { throw .notHTTPS }
        (self.code, self.server) = (code, address)
    }

    /// The same, from two fields that somebody typed into. A whole link in one of them is fine too.
    public init(address: String, code: String, localhost: Bool = Build.takesLocalhost) throws(Refused) {
        let (address, code) = (
            address.trimmingCharacters(in: .whitespacesAndNewlines),
            code.trimmingCharacters(in: .whitespacesAndNewlines)
        )
        if let link = [address, code].first(where: { $0.lowercased().hasPrefix("firstline:") }) {
            let whole = try PairingLink(link, localhost: localhost)
            (self.code, self.server) = (whole.code, whole.server)
            return
        }
        guard !address.isEmpty, !code.isEmpty else { throw .incomplete }
        guard let server = ServerAddress(address.contains("://") ? address : "https://" + address, localhost: localhost)
        else { throw .notHTTPS }
        (self.code, self.server) = (code, server)
    }
}
