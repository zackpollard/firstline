import FirstlineKit
import Foundation
import UserNotifications

/// What the app and its extension both know: how they were built, and where they keep things.
struct Installation {
    static let here = Installation(Bundle.main)

    let version: String
    let relay: URL
    /// Apple lets this app ask for critical alerts.
    let criticalAllowed: Bool
    let pairings: Pairings
    let inbox: Inbox
    /// In the app's folder and not among the pages, so that a restored phone doesn't look like a fresh one.
    let notes: URL

    init(_ bundle: Bundle) {
        let said = { (name: String) in bundle.object(forInfoDictionaryKey: name) as? String ?? "" }
        let group = said("FirstlineGroup")
        version = said("CFBundleShortVersionString")
        relay = URL(string: "https://" + said("FirstlineRelay")) ?? URL(filePath: "/")
        criticalAllowed = said("FirstlineCriticalAlerts") == "YES"
        pairings = Pairings(Keychain(service: "firstline", group: group))
        // Only a build without entitlements has no such folder. There the app works alone, without its extension.
        let folder =
            FileManager.default.containerURL(forSecurityApplicationGroupIdentifier: group)
            ?? URL.applicationSupportDirectory
        inbox = Inbox(folder.appending(path: "pages"))
        notes = folder.appending(path: "notes.json")
    }
}

extension PhoneSettings {
    init(_ settings: UNNotificationSettings) {
        let permission: Permission =
            switch settings.authorizationStatus {
            case .notDetermined: .notAsked
            case .denied: .denied
            case .provisional: .quiet
            default: .allowed
            }
        self.init(
            permission: permission, sounds: Setting(settings.soundSetting),
            lockScreen: Setting(settings.lockScreenSetting), banners: Setting(settings.alertSetting),
            center: Setting(settings.notificationCenterSetting),
            timeSensitive: Setting(settings.timeSensitiveSetting), critical: Setting(settings.criticalAlertSetting))
    }

    static func now() async -> PhoneSettings {
        PhoneSettings(await UNUserNotificationCenter.current().notificationSettings())
    }
}

extension PhoneSettings.Setting {
    init(_ setting: UNNotificationSetting) {
        switch setting {
        case .enabled: self = .on
        case .disabled: self = .off
        default: self = .missing
        }
    }
}

extension UNMutableNotificationContent {
    /// Puts what was unsealed in the place of Apple's fixed text.
    func show(_ shown: Arrival.Shown) {
        (title, subtitle, body) = (shown.title, shown.subtitle, shown.body)
        categoryIdentifier = shown.buttons?.rawValue ?? ""
        threadIdentifier = shown.thread
        userInfo = shown.info.saved
        switch shown.sound {
        // It came as loud as the phone allows, and that stays.
        case .loud: break
        case .normal: (sound, interruptionLevel) = (.default, .active)
        case .none: (sound, interruptionLevel) = (nil, .passive)
        }
    }
}
