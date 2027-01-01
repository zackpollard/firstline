import Foundation

/// What iOS says about the notifications of this app.
public struct PhoneSettings: Equatable, Sendable {
    public enum Permission: Sendable { case notAsked, denied, quiet, allowed }

    /// `missing` means that this build of the app can't have it.
    public enum Setting: Sendable { case on, off, missing }

    public var permission: Permission
    public var sounds, lockScreen, banners, center, timeSensitive, critical: Setting

    public init(
        permission: Permission, sounds: Setting, lockScreen: Setting, banners: Setting, center: Setting,
        timeSensitive: Setting, critical: Setting
    ) {
        (self.permission, self.sounds, self.lockScreen, self.banners) = (permission, sounds, lockScreen, banners)
        (self.center, self.timeSensitive, self.critical) = (center, timeSensitive, critical)
    }

    /// Whether somebody could notice a page at all. If not, the phone mustn't say that one arrived.
    public var isVisible: Bool {
        permission == .allowed && [sounds, lockScreen, banners, center].contains(.on)
    }
}

/// Something on this phone that would keep somebody asleep.
public struct Obstacle: Equatable, Identifiable, Sendable {
    public enum Kind: String, Codable, Sendable {
        case notifications, quiet, sounds, lockScreen, banners, timeSensitive, critical
    }

    public enum Button: Sendable {
        /// iOS asks the person.
        case ask
        /// iOS only asks once. After that it's a switch in the phone's settings.
        case settings
    }

    public let id: Kind
    public let title: String
    public let meaning: String
    public let button: Button

    /// Without notifications this phone is no pager, and nobody may overlook that.
    public var canBePutAside: Bool { id != .notifications }

    /// `criticalAllowed` is whether Apple lets this app ask for critical alerts.
    public static func all(_ phone: PhoneSettings, criticalAllowed: Bool) -> [Obstacle] {
        switch phone.permission {
        case .notAsked: return [notifications(.ask)]
        case .denied: return [notifications(.settings)]
        case .quiet, .allowed: break
        }
        var found: [Obstacle] = []
        let add = { (kind: Kind, title: String, meaning: String, button: Button) in
            found.append(Obstacle(id: kind, title: title, meaning: meaning, button: button))
        }
        if phone.permission == .quiet { add(.quiet, Words.quietTitle, Words.quietMeaning, .ask) }
        if criticalAllowed, phone.critical != .on { add(.critical, Words.silentTitle, Words.criticalMeaning, .ask) }
        if phone.sounds == .off { add(.sounds, Words.soundsTitle, Words.soundsMeaning, .settings) }
        if phone.lockScreen == .off { add(.lockScreen, Words.lockScreenTitle, Words.lockScreenMeaning, .settings) }
        if phone.banners == .off { add(.banners, Words.bannersTitle, Words.bannersMeaning, .settings) }
        // A critical alert gets through a Focus by itself.
        if phone.timeSensitive == .off, phone.critical != .on {
            add(.timeSensitive, Words.focusTitle, Words.focusMeaning, .settings)
        }
        return found
    }

    private static func notifications(_ button: Button) -> Obstacle {
        Obstacle(id: .notifications, title: Words.offTitle, meaning: Words.offMeaning, button: button)
    }

    /// What people have put aside comes back when it was all right in between.
    public static func stillAside(_ aside: Set<Kind>, _ found: [Obstacle]) -> Set<Kind> {
        aside.intersection(found.map(\.id))
    }
}

/// What the app keeps for itself. None of it is secret.
public struct Notes: Codable, Equatable, Sendable {
    public var aside: Set<Obstacle.Kind> = []

    public init() {}

    /// Nil when there are none, which is so after the app was installed.
    public static func read(_ file: URL) -> Notes? {
        (try? Data(contentsOf: file)).map { (try? JSONDecoder().decode(Notes.self, from: $0)) ?? Notes() }
    }

    public func write(_ file: URL) throws { try JSONEncoder().encode(self).write(to: file, options: .atomic) }
}
