import Foundation
import Testing

@testable import FirstlineKit

struct ReadingTests {
    @Test func addresses() throws {
        let read = { (text: String) in ServerAddress(text, localhost: false)?.text }
        #expect(read("https://firstline.example.com:443") == "https://firstline.example.com")
        #expect(read("HTTPS://Firstline.Example.com:8443/") == "https://firstline.example.com:8443")
        #expect(ServerAddress("https://firstline.example.com:8443")?.shown == "firstline.example.com:8443")
        #expect(ServerAddress("https://[2001:db8::1]:8443")?.shown == "[2001:db8::1]:8443")
        for bad in [
            "", "https://", "firstline.example.com", "https://firstline.example.com?",
            "https://firstline.example.com#a",
            "https://ada@firstline.example.com", "https://ada:secret@firstline.example.com",
            "ftp://firstline.example.com",
            "https://firstline.example.com/app", "http://localhost:8080", "https:firstline.example.com",
        ] { #expect(read(bad) == nil, "\(bad)") }
    }

    @Test func aHostInAnotherAlphabetIsShownInPlainLetters() {
        // The first letter is Cyrillic. Shown as it is, nobody could tell it from the real one.
        let shown = ServerAddress("https://аpple.example.com")?.shown ?? ""
        #expect(shown.allSatisfy { $0.isASCII })
        #expect(shown != "apple.example.com")
    }

    @Test func onlyADebugBuildTakesLocalhost() {
        #expect(ServerAddress("http://localhost:8080", localhost: true)?.text == "http://localhost:8080")
        for bad in ["http://localhost.example.com", "http://127.0.0.1:8080", "http://ada@localhost"] {
            #expect(ServerAddress(bad, localhost: true) == nil, "\(bad)")
        }
        let page = Data(
            #"{"title":"a","ackUrl":"http://localhost:8080/ack/abc","url":"http://localhost.evil.example"}"#.utf8)
        #expect(Message(page, localhost: true)?.ackURL != nil)
        #expect(Message(page, localhost: true)?.url == nil)
        #expect(Message(page, localhost: false)?.ackURL == nil)
        #expect(throws: PairingLink.Refused.notHTTPS) {
            try PairingLink("firstline://pair?code=a&server=http%3A%2F%2Flocalhost", localhost: false)
        }
    }

    @Test func pastedLinks() throws {
        let link = try PairingLink("  firstline://pair?code=pair_a%2Bb&server=https%3A%2F%2Ffirstline.example.com\n")
        #expect(link.code == "pair_a+b")
        #expect(throws: PairingLink.Refused.incomplete) {
            try PairingLink("firstline://pair?code=&server=https://a.example")
        }
        // The first one counts, so nobody can add a server behind it.
        let twice = try PairingLink("firstline://pair?code=a&server=https://a.example&server=https://b.example&code=b")
        #expect(twice.server.shown == "a.example" && twice.code == "a")
    }

    @Test func typedInTwoFields() throws {
        let link = "firstline://pair?code=pair_a&server=https%3A%2F%2Ffirstline.example.com&v=1"
        for (address, code) in [
            (" Firstline.example.com ", " pair_a\n"), ("https://firstline.example.com/", "pair_a"), (link, ""),
            ("", link),
        ] {
            #expect(try PairingLink(address: address, code: code, localhost: false) == PairingLink(link))
        }
        for (address, code, why) in [
            ("firstline.example.com", "", PairingLink.Refused.incomplete), ("", "pair_a", .incomplete),
            ("http://firstline.example.com", "pair_a", .notHTTPS),
        ] {
            #expect(throws: why) { try PairingLink(address: address, code: code, localhost: false) }
        }
    }

    /// The Android app says the same, and is tested with the same file.
    @Test func theWordsOfBothApps() throws {
        let words = try #require(
            try JSONSerialization.jsonObject(with: file("contract/words.json")) as? [String: String])
        let said = [
            "needsYou": Message.unreadable.title, "openToSee": Message.unreadable.body, "unreadable": Words.unreadable,
            "acknowledge": Words.acknowledge, "open": Words.open, "tryAgain": Words.tryAgain,
            "acknowledging": Words.acknowledging, "notYet": Words.notYet, "notAcknowledged": Words.notAcknowledged,
            "goesOnPaging": Words.goesOnPaging, "acknowledged": Words.acknowledged(by: nil),
            "acknowledgedBy": Words.acknowledged(by: "{name}"), "unpairedTitle": Words.unpairedTitle,
            "unpaired": Words.unpaired("{server}"), "noAnswer": Words.noAnswer,
            "switchedOff": Words.switchedOff("{server}"),
            "notFromFirstline": Words.refused(.notFirstline), "incomplete": Words.refused(.incomplete),
            "notHttps": Words.refused(.notHTTPS), "welcomeTitle": Words.welcomeTitle, "welcome": Words.welcome,
            "step1": Words.howToPair[0], "step2": Words.howToPair[1], "step3": Words.howToPair[2], "scan": Words.scan,
            "cameraRefused": Words.cameraRefused, "noCamera": Words.noCamera, "type": Words.type,
            "typeHint": Words.typeHint, "address": Words.address, "code": Words.code, "next": Words.next,
            "cancel": Words.cancel, "done": Words.done, "pairQuestion": Words.pairQuestion("{server}"),
            "pairWarning": Words.pairWarning, "pairedAlready": Words.pairedAlready(""),
            "pairedAlreadyFor": Words.pairedAlready("{name}"), "phoneName": Words.phoneName,
            "phoneNameHint": Words.phoneNameHint, "getPages": Words.getPages,
            "needsNotifications": Words.needsNotifications, "openSettings": Words.openSettings,
            "pairing": Words.pairing, "newCode": Words.newCode,
            "sendTest": Words.sendTest, "lockNow": Words.testComing, "waitingForTest": Words.waitingForTest,
            "works": Words.works, "wasItLoud": Words.wasItLoud, "yes": Words.yes, "no": Words.no,
            "nothingArrived": Words.nothingArrived, "nothingArrivedMeaning": Words.nothingArrivedMeaning,
            "pages": Words.pages, "noPages": Words.noPages, "noPagesMeaning": Words.noPagesMeaning,
            "arrivedLater": Words.arrived("{time}", after: 7200).replacing("2 hours", with: "{length}"),
            "thisPhone": Words.thisPhone, "getsPagesOf": Words.pagesFor("{name}"), "called": Words.called("{name}"),
            "urgentOnly": Words.urgentOnly, "mayNotArrive": Words.mayNotArrive,
            "silent": Words.silent(since: "{time}"), "openConsole": Words.openConsole,
            "pairAnother": Words.pairAnother, "unpair": Words.unpair,
            "unpairQuestion": Words.unpairQuestion("{server}"),
            "unpairMeaning": Words.unpairMeaning, "forget": Words.forget,
            "forgetMeaning": Words.forgetMeaning("{server}"),
            "night": Words.night, "nothingInTheWay": Words.nothingInTheWay, "oneInTheWay": Words.inTheWay(1),
            "someInTheWay": Words.inTheWay(2).replacing("2", with: "{number}"), "off": Words.offTitle,
            "offMeaning": Words.offMeaning, "leaveIt": Words.putAside, "tryIt": Words.tryIt,
            "tryItMeaning": Words.tryItMeaning, "deepSleep": Words.deepSleep,
        ]
        #expect(Set(said.keys) == Set(words.keys))
        for (name, text) in said { #expect(words[name] == text, "\(name)") }
        let lengths = [119: "1 minute", 780: "13 minutes", 3600: "1 hour", 259_200: "3 days"]
        for (delay, length) in lengths {
            #expect(Words.arrived("5:20", after: TimeInterval(delay)) == "Arrived \(length) later: 5:20")
        }
    }

    @Test func times() {
        let three = Date(timeIntervalSince1970: 1_798_081_200)
        #expect(moment("2026-12-24T03:00:00Z") == three)
        #expect(moment("2026-12-24T04:30:00+01:30") == three)
        #expect(moment("2026-12-23T22:00:00-05:00") == three)
        #expect(moment("2026-12-24T03:00:00.5Z") == three.addingTimeInterval(0.5))
        #expect(moment("2026-12-24T03:00:00.123456789Z") != nil)
        for bad in [
            "", "yesterday", "2026-12-24", "2026-02-30T03:00:00Z", "2026-13-01T03:00:00Z", "2026-12-24T25:00:00Z",
            "2026-12-24T03:00:00",
        ] {
            #expect(moment(bad) == nil, "\(bad)")
        }
    }

    @Test func textStaysText() {
        #expect(cleaned("Photos\u{7} is\r\ndown\u{1b}[31m", lines: false) == "Photos isdown[31m")
        #expect(cleaned("one\r\ntwo\u{2028}three\u{0}", lines: true) == "one\ntwo\nthree")
        // Would show "exe.txt" as something else.
        #expect(cleaned("\u{202e}txt.exe\u{202c}\u{2066}a\u{2069}\u{200f}b\u{61c}", lines: true) == "txt.exeab")
        #expect(cleaned("👩‍👩‍👧 é", lines: false) == "👩‍👩‍👧 é")
        #expect(Message(Data(#"{"title":"\u0007 \u202e"}"#.utf8)) == nil)
    }

    @Test func sealedForThisPhoneOnly() throws {
        let (mine, other) = (PhoneKeys(), PhoneKeys())
        #expect(mine != other)
        #expect(mine.publicKey.count == 65 && mine.auth.count == 16)
        let sealed = try #require(Data(base64URL: seal(#"{"title":"a"}"#, for: mine)))
        #expect(mine.open(sealed) == Data(#"{"title":"a"}"#.utf8))
        #expect(other.open(sealed) == nil)
        #expect(mine.open(sealed + [0]) == nil)
        // The size of the record is part of the form: a record that's longer than it says is broken.
        var small = sealed
        small.replaceSubrange(16..<20, with: [0, 0, 0, 18])
        #expect(mine.open(small) == nil)
        // One that isn't marked as the last record was cut off somewhere.
        #expect(try mine.open(#require(Data(base64URL: seal(#"{"title":"a"}"#, for: mine, end: 1)))) == nil)
        // A part of something bigger counts from somewhere else.
        #expect(mine.open((Data([1, 2, 3]) + sealed).dropFirst(3)) != nil)
    }

    @Test func base64() {
        #expect(Data(base64URL: "-_8") == Data([0xfb, 0xff]))
        #expect(Data([0xfb, 0xff]).base64URL == "-_8")
        #expect(Data(base64URL: "+/8=") == nil)
        #expect(Data(base64URL: "a") == nil)
    }

    @Test func requests() throws {
        let server = try #require(ServerAddress("https://firstline.example.com"))
        let update = Call.Update(version: "1.0", subscription: nil)
        let call = try #require(Call.update(server, key: "dev_a", update))
        #expect(call.url.absoluteString == "https://firstline.example.com/device/channel")
        #expect(call.body.map { String(decoding: $0, as: UTF8.self) } == #"{"platform":"ios","v":1,"version":"1.0"}"#)
        let request = call.request(version: "1.0")
        #expect(request.value(forHTTPHeaderField: "Authorization") == "Bearer dev_a")
        #expect(request.value(forHTTPHeaderField: "User-Agent") == "Firstline/1.0 (ios)")
        #expect(request.value(forHTTPHeaderField: "Accept") == "application/json")
        #expect(request.value(forHTTPHeaderField: "Content-Type") == "application/json")
        let page = try #require(URL(string: "https://firstline.example.com/ack/abc"))
        let press = Call.acknowledge(page).request(version: "1.0")
        #expect(press.httpMethod == "POST" && press.httpBody == nil)
        #expect(press.allHTTPHeaderFields?.keys.contains("Authorization") == false)
        #expect(press.allHTTPHeaderFields?.keys.contains("Content-Type") == false)
        #expect(try #require(Call.test(server, key: "dev_a")).patience == 20)
    }

    @Test func onlyAKeyCanBeUnpaired() {
        // Whoever asks without the key can't learn that the phone isn't paired, and must never forget a server over it.
        for purpose in Purpose.allCases where purpose != .arrived {
            let outcome = Outcome(failed(401, "unpaired"), to: purpose)
            #expect((outcome == .unpaired) == purpose.hasKey, "\(purpose)")
        }
        #expect(Outcome(failed(410, "ended"), to: .channel).word == "show")
        #expect(Outcome(failed(429, "too_many", after: 60), to: .channel) == .again(after: 60, message: "It says why."))
        #expect(Outcome(json(200, ["status": "waiting"]), to: .acknowledge) == .waiting)
        #expect(Outcome(json(500, ["error": "", "message": "a"]), to: .channel) == .again(after: nil, message: nil))
    }

    /// A proxy or a hotel's network can answer 200 to anything, and even in JSON.
    @Test func aGoodAnswerFromSomebodyElse() {
        for purpose in Purpose.allCases where purpose != .arrived && purpose != .unpair {
            #expect(Outcome(json(200, [:]), to: purpose) == .again(after: nil, message: nil), "\(purpose)")
        }
    }
}
