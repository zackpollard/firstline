import Foundation

/// JSON from a server that may be older or newer than this app. A value that's missing, null or of another type than
/// expected is nil, and never a reason to fail.
enum JSON: Decodable, Equatable, Sendable {
    case null
    case bool(Bool)
    case number(Double)
    case text(String)
    case list([JSON])
    case object([String: JSON])

    init(from decoder: any Decoder) throws {
        let value = try decoder.singleValueContainer()
        if value.decodeNil() {
            self = .null
        } else if let bool = try? value.decode(Bool.self) {
            self = .bool(bool)
        } else if let number = try? value.decode(Double.self) {
            self = .number(number)
        } else if let text = try? value.decode(String.self) {
            self = .text(text)
        } else if let list = try? value.decode([JSON].self) {
            self = .list(list)
        } else {
            self = .object(try value.decode([String: JSON].self))
        }
    }

    /// Nil unless it's a JSON object.
    static func object(in data: Data) -> JSON? {
        guard let json = try? JSONDecoder().decode(JSON.self, from: data), case .object = json else { return nil }
        return json
    }

    subscript(name: String) -> JSON? {
        guard case .object(let fields) = self else { return nil }
        return fields[name]
    }

    func text(_ name: String) -> String? {
        guard case .text(let text) = self[name] else { return nil }
        return text
    }

    func bool(_ name: String) -> Bool? {
        guard case .bool(let bool) = self[name] else { return nil }
        return bool
    }

    /// For a field that says nothing when it's empty.
    func filled(_ name: String) -> String? {
        guard let text = text(name), !text.isEmpty else { return nil }
        return text
    }
}
