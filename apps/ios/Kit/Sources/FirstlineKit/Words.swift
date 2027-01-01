import Foundation

/// Everything the app says, in one place, so that the same thing is called the same everywhere. The console and
/// docs/apps.md say it in these words too, and what both apps have to say is in apps/contract/words.json.
public enum Words {
    // Notifications
    static let needsYou = "Firstline needs you"
    static let openToSee = "Open it to see why."
    public static let unreadable =
        "Something came that this phone couldn't read. Open Firstline to see whether it needs you."
    public static let acknowledge = "Acknowledge"
    public static let open = "Open"
    public static let tryAgain = "Try again"
    public static let acknowledging = "Acknowledging…"
    static let notYet = "Not acknowledged yet: no connection to Firstline"
    public static let notAcknowledged = "Not acknowledged"
    public static let goesOnPaging = "Firstline can't be reached, and goes on paging."
    public static func acknowledged(by name: String?) -> String {
        name.map { "Acknowledged by \($0)" } ?? "Acknowledged"
    }
    public static func unpaired(_ server: String) -> String {
        "This phone gets no pages from \(server) any more. To get them again, pair it with a new code."
    }
    public static let unpairedTitle = "This phone isn't paired any more"

    // Answers
    static let noAnswer = "Firstline doesn't answer. Check that this phone can reach it, then try again."
    static let noRelay =
        "The relay that brings pages to iPhones can't be reached. That isn't your Firstline. Try again later."
    public static let noToken =
        "Apple's push service doesn't answer. Check the connection of this phone, then try again."
    public static func switchedOff(_ server: String) -> String {
        "This phone is switched off in \(server), so it gets no pages from there. Switch it on under On call > Channels."
    }
    public static let phoneLocked = "The phone has to be unlocked for that. Try again."

    // Pairing
    public static func refused(_ why: PairingLink.Refused) -> String {
        switch why {
        case .notFirstline: "This isn't a code from Firstline."
        case .incomplete: "This code isn't complete. Show a new one in Firstline."
        case .notHTTPS: "Firstline has to be reachable over HTTPS."
        }
    }
    public static let welcomeTitle = "Get pages on this phone"
    public static let welcome =
        "When something needs you, Firstline pages this phone, also at night. Everything else is in the console, in your browser."
    public static let howToPair = [
        "In Firstline, open On call > Channels.", "Press Pair a phone.", "Scan the code it shows.",
    ]
    public static let scan = "Scan the code"
    public static let cameraRefused = "Firstline only uses the camera for this. Allow it, or type the code in instead."
    public static let noCamera = "This phone has no camera that works for this. Type the code in instead."
    public static let type = "Type the code in"
    public static let typeHint =
        "Press Can't scan it? beside the code in Firstline to see both of these. You can also paste the whole link here."
    public static let address = "Address"
    public static let code = "Code"
    public static let next = "Next"
    public static let cancel = "Cancel"
    public static let done = "Done"
    public static func pairQuestion(_ server: String) -> String { "Get pages from \(server)?" }
    public static let pairWarning =
        "Only go on if you just showed this code yourself. Whoever runs that server can page this phone, at night too."
    public static func pairedAlready(_ owner: String) -> String {
        "This phone is paired with it already\(owner.isEmpty ? "" : ", for \(owner)"). The new code takes its place."
    }
    public static let phoneName = "Name of this phone"
    public static let phoneNameHint = "Firstline shows it in the list of your channels."
    public static let getPages = "Get pages"
    public static let pairing = "Pairing…"
    public static let needsNotifications =
        "A phone that shows no notifications can't page you. Allow them in the settings, then try again."
    public static let newCode = "Scan a new code"

    // The test
    public static let sendTest = "Send a test"
    public static let testComing = "Lock the phone now. The test comes in 5 seconds."
    public static let waitingForTest = "Waiting for the test…"
    public static let works = "It works"
    public static let wasItLoud = "The test arrived. Was it loud?"
    public static let yes = "Yes"
    public static let no = "No"
    public static let nothingArrived = "Nothing arrived"
    public static let nothingArrivedMeaning =
        "The test didn't come within 30 seconds. Check that this phone is online, then send another one. If that doesn't arrive either, no page will."

    // Pages
    public static let pages = "Pages"
    public static let noPages = "No pages yet"
    public static let noPagesMeaning = "What arrives stays here for 30 days."
    public static let waits = "Waits for somebody"
    public static func sent(_ time: String) -> String { "Sent \(time)" }
    public static func arrived(_ time: String, after delay: TimeInterval) -> String {
        let minutes = Int(delay / 60)
        let some = { (count: Int, unit: String) in count == 1 ? "1 \(unit)" : "\(count) \(unit)s" }
        let length =
            minutes < 60
            ? some(minutes, "minute")
            : minutes < 48 * 60 ? some(minutes / 60, "hour") : some(minutes / (24 * 60), "day")
        return "Arrived \(length) later: \(time)"
    }

    // This phone
    public static let thisPhone = "This phone"
    public static func pagesFor(_ owner: String) -> String { owner.isEmpty ? "Gets pages" : "Gets \(owner)'s pages" }
    public static func called(_ name: String) -> String { "Called “\(name)” in Firstline" }
    public static let urgentOnly = "Only urgent pages come here."
    public static let mayNotArrive = "Pages may not arrive."
    public static func silent(since day: String) -> String {
        "This phone hasn't reached Firstline since \(day). Pages can still arrive, but the phone can't acknowledge them."
    }
    public static let reached = "Firstline knows how to reach this phone"
    public static let openConsole = "Open Firstline"
    public static let pairAnother = "Pair with another Firstline"
    public static let unpair = "Unpair"
    public static func unpairQuestion(_ server: String) -> String { "Unpair this phone from \(server)?" }
    public static let unpairMeaning =
        "It gets no more pages from there, and forgets the ones it has. To get them again, pair it with a new code."
    public static let forget = "Forget it anyway"
    public static func forgetMeaning(_ server: String) -> String {
        "\(server) doesn't answer, so this phone is still paired. If you forget it here, also delete this phone there, under On call > Channels."
    }

    static let forgottenTitle = "A page from a server that this phone forgot"
    static func forgottenMeaning(_ server: String) -> String {
        "\(server) still sends pages here. Delete this phone there, under On call > Channels."
    }

    // What would keep somebody asleep
    public static let night = "Will it wake you?"
    public static let nothingInTheWay = "Nothing on this phone is in the way of a page."
    public static func inTheWay(_ count: Int) -> String {
        count == 1 ? "One setting would keep a page quiet" : "\(count) settings would keep a page quiet"
    }
    public static let offTitle = "Notifications are off"
    public static let offMeaning = "This phone shows no page until you allow them, so it can't wake you."
    static let quietTitle = "Pages come without a sound"
    static let quietMeaning = "iOS delivers them quietly, and they never light up the screen."
    static let soundsTitle = "Sounds are off"
    static let soundsMeaning = "A page only lights up the screen. Turn on Sounds."
    static let lockScreenTitle = "Pages don't show on the lock screen"
    static let lockScreenMeaning = "You'd hear a page and not see what it is, or acknowledge it. Turn on Lock Screen."
    static let bannersTitle = "Banners are off"
    static let bannersMeaning =
        "iOS may then not let the app open a page, and only says that Firstline needs you. Turn on Banners."
    static let focusTitle = "A Focus holds pages back"
    static let focusMeaning = "Turn on Time Sensitive Notifications, and a page gets through most of them."
    public static let silentTitle = "A silent iPhone stays silent"
    static let criticalMeaning = "Allow critical alerts, and a page sounds in silent mode and through every Focus."
    public static let silentMeaning =
        "Apple hasn't allowed this app to sound in silent mode. Turn silent mode off at night, or add Pushover or ntfy as a second channel in Firstline."
    public static let focusAdviceTitle = "Let pages through your Focus"
    public static let focusAdvice =
        "In Settings, open Focus, then the one you sleep with, then Apps, and add Firstline. The app can't see whether you did."
    public static let allow = "Allow"
    public static let openSettings = "Open settings"
    public static let putAside = "Leave it"
    public static let tryIt = "Try it"
    public static let tryItMeaning =
        "Press this button and lock the phone. The test comes 5 seconds later, like an urgent page and just as loud. It pages nobody else."
    public static let deepSleep =
        "A phone that has been lying still for an hour or two sleeps deeper than one you've just locked. In Firstline, press Night beside this phone and then Page me in 2 hours, to find out what a page does then."
}
