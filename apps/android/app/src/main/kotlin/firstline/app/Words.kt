package firstline.app

/**
 * What the app calls a page and its buttons. They're tested against apps/contract/words.json. What's
 * between two ** is the name of something on a screen, see `Say`.
 */
object Words {
    // Notifications
    const val NEEDS_YOU = "Firstline needs you"
    const val OPEN_TO_SEE = "Open it to see why."
    const val UNREADABLE = "Something came that this phone couldn't read. Open Firstline to see whether it needs you."
    const val ACKNOWLEDGE = "Acknowledge"
    const val OPEN = "Open"
    const val TRY_AGAIN = "Try again"
    const val ACKNOWLEDGING = "Acknowledging…"
    const val NOT_YET = "Not acknowledged yet: no connection to Firstline"
    const val NOT_ACKNOWLEDGED = "Not acknowledged"
    const val GOES_ON_PAGING = "Firstline can't be reached, and goes on paging."
    fun acknowledged(by: String?) = if (by == null) "Acknowledged" else "Acknowledged by $by"
    const val UNPAIRED_TITLE = "This phone isn't paired any more"
    fun unpaired(server: String) = "This phone gets no pages from $server any more. To get them again, pair it with a new code."

    // Answers
    const val NO_ANSWER = "Firstline doesn't answer. Check that this phone can reach it, then try again."
    fun switchedOff(server: String) = "This phone is switched off in $server, so it gets no pages from there. Switch it on under **On call > Channels**."

    // Pairing
    const val WELCOME_TITLE = "Get pages on this phone"
    const val WELCOME = "When something needs you, Firstline pages this phone, also at night. Everything else is in the console, in your browser."
    val howToPair = listOf("In Firstline, open **On call > Channels**.", "Press **Pair a phone**.", "Scan the code it shows.")
    const val SCAN = "Scan the code"
    const val CAMERA_REFUSED = "Firstline only uses the camera for this. Allow it, or type the code in instead."
    const val NO_CAMERA = "This phone has no camera that works for this. Type the code in instead."
    const val TYPE = "Type the code in"
    const val TYPE_HINT = "Press **Can't scan it?** beside the code in Firstline to see both of these. You can also paste the whole link here."
    const val ADDRESS = "Address"
    const val CODE = "Code"
    const val NEXT = "Next"
    const val CANCEL = "Cancel"
    const val DONE = "Done"
    fun pairQuestion(server: String) = "Get pages from $server?"
    const val PAIR_WARNING = "Only go on if you just showed this code yourself. Whoever runs that server can page this phone, at night too."
    fun pairedAlready(owner: String) = "This phone is paired with it already${if (owner.isEmpty()) "" else ", for $owner"}. The new code takes its place."
    const val PHONE_NAME = "Name of this phone"
    const val PHONE_NAME_HINT = "Firstline shows it in the list of your channels."
    const val GET_PAGES = "Get pages"
    const val NEEDS_NOTIFICATIONS = "A phone that shows no notifications can't page you. Allow them in the settings, then try again."
    const val OPEN_SETTINGS = "Open settings"
    const val PAIRING = "Pairing…"
    const val NEW_CODE = "Scan a new code"

    // The test
    const val SEND_TEST = "Send a test"
    const val LOCK_NOW = "Lock the phone now. The test comes in 5 seconds."
    const val WAITING_FOR_TEST = "Waiting for the test…"
    const val WORKS = "It works"
    const val WAS_IT_LOUD = "The test arrived. Was it loud?"
    const val YES = "Yes"
    const val NO = "No"
    const val NOTHING_ARRIVED = "Nothing arrived"
    fun nothingArrived(check: String = "Check that this phone is online") =
        "The test didn't come within 30 seconds. $check, then send another one. If that doesn't arrive either, no page will."

    // Pages
    const val PAGES = "Pages"
    const val NO_PAGES = "No pages yet"
    const val NO_PAGES_MEANING = "What arrives stays here for 30 days."
    fun arrived(length: String, time: String) = "Arrived $length later: $time"

    // This phone
    const val THIS_PHONE = "This phone"
    fun pagesOf(owner: String) = if (owner.isEmpty()) "Gets pages" else "Gets $owner's pages"
    fun called(name: String) = "Called “$name” in Firstline"
    const val URGENT_ONLY = "Only urgent pages come here."
    const val MAY_NOT_ARRIVE = "Pages may not arrive."
    fun silent(since: String) = "This phone hasn't reached Firstline since $since. Pages can still arrive, but the phone can't acknowledge them."
    const val OPEN_CONSOLE = "Open Firstline"
    const val PAIR_ANOTHER = "Pair with another Firstline"
    const val UNPAIR = "Unpair"
    fun unpairQuestion(server: String) = "Unpair this phone from $server?"
    const val UNPAIR_MEANING = "It gets no more pages from there, and forgets the ones it has. To get them again, pair it with a new code."
    const val FORGET = "Forget it anyway"
    fun forgetMeaning(server: String) =
        "$server doesn't answer, so this phone is still paired. If you forget it here, also delete this phone there, under **On call > Channels**."

    // What would keep somebody asleep
    const val NIGHT = "Will it wake you?"
    const val NOTHING_IN_THE_WAY = "Nothing on this phone is in the way of a page."
    fun inTheWay(count: Int) = if (count == 1) "One setting would keep a page quiet" else "$count settings would keep a page quiet"
    const val OFF = "Notifications are off"
    const val OFF_MEANING = "This phone shows no page until you allow them, so it can't wake you."
    const val LEAVE_IT = "Leave it"
    const val TRY_IT = "Try it"
    const val TRY_IT_MEANING = "Press this button and lock the phone. The test comes 5 seconds later, like an urgent page and just as loud. It pages nobody else."
    const val DEEP_SLEEP =
        "A phone that has been lying still for an hour or two sleeps deeper than one you've just locked. In Firstline, press **Night** beside this phone and then **Page me in 2 hours**, to find out what a page does then."
}
