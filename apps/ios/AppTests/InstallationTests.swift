import AVFoundation
import FirstlineKit
import Foundation
import Testing
import UIKit
import UserNotifications

@testable import Firstline

/// What only a phone can tell: whether the parts of the app were built to fit together. The rest is tested in Kit.
@MainActor struct InstallationTests {
    @Test func theAppAndItsExtensionFitTogether() throws {
        let folder = try #require(Bundle.main.builtInPlugInsURL)
        let extensions = try FileManager.default.contentsOfDirectory(at: folder, includingPropertiesForKeys: nil)
            .filter { $0.pathExtension == "appex" }
        let pages = try #require(extensions.count == 1 ? Bundle(url: extensions[0]) : nil)
        let app = try #require(Bundle.main.bundleIdentifier)
        #expect(pages.bundleIdentifier == app + ".page")
        for name in [
            "FirstlineGroup", "FirstlineRelay", "FirstlineCriticalAlerts", "CFBundleShortVersionString",
            "CFBundleVersion",
        ] {
            let said = try #require(Bundle.main.object(forInfoDictionaryKey: name) as? String)
            #expect(!said.isEmpty && !said.contains("$"))
            #expect(pages.object(forInfoDictionaryKey: name) as? String == said)
        }
        #expect(Installation.here.relay.scheme == "https" && Installation.here.relay.host()?.contains(".") == true)
        #expect(Installation.here.criticalAllowed == Installation(pages).criticalAllowed)
    }

    @Test func theFolderThatBothUse() throws {
        let group = try #require(Bundle.main.object(forInfoDictionaryKey: "FirstlineGroup") as? String)
        let folder = try #require(FileManager.default.containerURL(forSecurityApplicationGroupIdentifier: group))
        #expect(Installation.here.notes.path.hasPrefix(folder.path))
    }

    @Test func theKeychain() throws {
        let group = try #require(Bundle.main.object(forInfoDictionaryKey: "FirstlineGroup") as? String)
        let vault = Keychain(service: "firstline-test", group: group)
        for name in try vault.all().keys { try vault.remove(name) }
        #expect(try vault.all().isEmpty)
        try vault.set("a", to: Data("one".utf8))
        try vault.set("b", to: Data("two".utf8))
        try vault.set("a", to: Data("three".utf8))
        #expect(try vault.all() == ["a": Data("three".utf8), "b": Data("two".utf8)])
        try vault.remove("a")
        try vault.remove("a")
        #expect(try vault.all() == ["b": Data("two".utf8)])
        try vault.remove("b")
        #expect(try vault.all().isEmpty)
    }

    /// iOS plays its short sound in the place of one that it can't read, or that lasts 30 seconds or more.
    @Test func theSoundOfAPage() throws {
        let sound = try AVAudioFile(
            forReading: try #require(Bundle.main.url(forResource: "page", withExtension: "caf")))
        let seconds = Double(sound.length) / sound.fileFormat.sampleRate
        #expect(seconds > 20 && seconds < 30)
    }

    @Test func whatTheScreensNeed() {
        #expect(UIFont(name: "BarlowCondensed-SemiBold", size: 20) != nil)
        #expect(UIImage(named: "Mark") != nil && UIColor(named: "Ground") != nil)
    }

    @Test func namesThatStandInTwoPlaces() throws {
        let tasks = Bundle.main.object(forInfoDictionaryKey: "BGTaskSchedulerPermittedIdentifiers") as? [String]
        #expect(tasks == [Refresh.name])
        let types = Bundle.main.object(forInfoDictionaryKey: "CFBundleURLTypes") as? [[String: Any]]
        #expect(types?.first?["CFBundleURLSchemes"] as? [String] == ["firstline"])
    }

    @Test func theButtonsOfAPage() throws {
        let page = try #require(Notices.categories.first { $0.identifier == Arrival.Shown.Buttons.page.rawValue })
        #expect(page.actions.map(\.title) == [Words.acknowledge, Words.open])
        // Neither the app nor the lock may stand between somebody and the first one.
        #expect(page.actions.map(\.options) == [[], .foreground])
        #expect(Notices.categories.contains { $0.identifier == Arrival.Shown.Buttons.word.rawValue })
    }

    @Test func howLoudAPageStays() {
        let shown = { (sound: Arrival.Shown.Sound) in
            let content = UNMutableNotificationContent()
            // As it comes from the relay.
            content.sound = .criticalSoundNamed(UNNotificationSoundName("page.caf"), withAudioVolume: 1)
            content.interruptionLevel = .critical
            var page = Arrival.Shown.unreadable
            page.sound = sound
            content.show(page)
            return (content.interruptionLevel, content.sound)
        }
        #expect(shown(.loud).0 == .critical && shown(.loud).1 != nil && shown(.loud).1 != .default)
        #expect(shown(.normal).0 == .active && shown(.normal).1 == .default)
        #expect(shown(.none).0 == .passive && shown(.none).1 == nil)
    }
}
