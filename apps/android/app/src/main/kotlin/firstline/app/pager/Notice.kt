package firstline.app.pager

import firstline.app.contract.Message
import firstline.app.contract.hostOf
import firstline.app.keep.Outcome
import firstline.app.keep.Page
import firstline.app.keep.State
import kotlin.time.Duration.Companion.seconds

/** A notification, in the app's own words. */
data class Notice(
    val tag: String,
    /** The page it's about, for its buttons. */
    val page: Int? = null,
    val title: String,
    val text: String,
    /** The server's host name, when there's more than one server. */
    val host: String? = null,
    val at: Long,
    val sound: Sound,
    /** Which of the two categories it's in. */
    val loud: Boolean,
    val buttons: List<Button> = emptyList(),
    /** It goes away by itself after a while, because nobody has to do anything about it. */
    val passes: Boolean = false,
) {
    enum class Sound { None, Once, UntilTouched }
    enum class Button(val says: String) { Acknowledge("Acknowledge"), Again("Try again"), Open("Open") }
}

/** The tag of what's over. There's only one such notice, so that nothing covers the pages that still wait. */
const val OVER = "over"

/** Until then it only says that it's trying. */
val LATE = 15.seconds.inWholeMilliseconds

/** What the screen says about a page as it is now. [fresh] makes it heard, if that's how loud it is. */
fun State.notice(page: Page, now: Long, fresh: Boolean): Notice {
    val message = page.message
    val plain = Notice(
        tag = page.tag,
        page = page.number,
        title = message.title,
        text = message.body,
        host = (servers + leaving).takeIf { servers.size > 1 }?.find { it.id == page.server }?.let { hostOf(it.address) },
        at = message.sentAt ?: page.arrivedAt,
        sound = Notice.Sound.None,
        loud = message.loud,
    )
    val heard = when {
        !fresh -> Notice.Sound.None
        message.loud && !message.final -> Notice.Sound.UntilTouched
        else -> Notice.Sound.Once
    }
    if (page.pressedAt != null) {
        val late = now - page.pressedAt >= LATE
        return plain.copy(
            text = (if (late) "Not acknowledged yet: no connection to Firstline" else "Acknowledging…"),
            buttons = listOf(Notice.Button.Open),
        )
    }
    // Somebody believes that it's done, so this has to be heard however quiet the page was.
    val failed = plain.copy(title = "Not acknowledged", loud = true, sound = if (fresh) Notice.Sound.UntilTouched else Notice.Sound.None)
    return when (page.outcome?.kind) {
        Outcome.Kind.Acknowledged -> plain.copy(tag = OVER, title = page.outcome.says(), text = message.title, loud = false, passes = true)
        Outcome.Kind.Ended -> plain.copy(tag = OVER, text = page.outcome.says(), loud = false, passes = true)
        Outcome.Kind.Refused -> failed.copy(text = "${message.title}\n${page.outcome.says()}", buttons = listOf(Notice.Button.Open))
        Outcome.Kind.GaveUp -> failed.copy(
            text = "${message.title}\n${page.outcome.says()}",
            buttons = listOf(Notice.Button.Again, Notice.Button.Open),
        )
        null -> plain.copy(sound = heard, buttons = buttonsFor(page))
    }
}

private fun buttonsFor(page: Page) = when {
    // Nobody knows what it's about. A tap opens the list.
    page.message == Message.unreadable -> emptyList()
    page.message.ackUrl == null -> listOf(Notice.Button.Open)
    else -> listOf(Notice.Button.Acknowledge, Notice.Button.Open)
}

/** What became of a page, in words. */
fun Outcome.says(): String = when (kind) {
    Outcome.Kind.Acknowledged -> if (text == null) "Acknowledged" else "Acknowledged by $text"
    Outcome.Kind.GaveUp -> "Firstline can't be reached, and goes on paging."
    else -> text.orEmpty()
}
