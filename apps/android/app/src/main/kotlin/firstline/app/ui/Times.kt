package firstline.app.ui

import firstline.app.Words
import firstline.app.keep.Page
import java.time.Instant
import java.time.LocalDate
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.time.temporal.ChronoUnit
import java.util.Locale
import kotlin.time.Duration.Companion.minutes

/** How times are written here, in the phone's zone and with its 12 or 24 hours. */
class Times(private val zone: ZoneId, hours24: Boolean) {
    private val clock = DateTimeFormatter.ofPattern(if (hours24) "HH:mm" else "h:mm a", Locale.ENGLISH)
    private val date = DateTimeFormatter.ofPattern("EEE d MMM", Locale.ENGLISH)

    /** The time alone for today, and the day in front of it for everything else. */
    fun moment(at: Long, now: Long): String {
        val then = Instant.ofEpochMilli(at).atZone(zone)
        val today = Instant.ofEpochMilli(now).atZone(zone).toLocalDate()
        val time = clock.format(then)
        return when (then.toLocalDate()) {
            today -> time
            today.minusDays(1) -> "Yesterday, $time"
            else -> "${day(then.toLocalDate(), today)}, $time"
        }
    }

    private fun day(day: LocalDate, today: LocalDate) =
        date.format(day) + if (ChronoUnit.DAYS.between(day, today) > 300) " ${day.year}" else ""

    /** When a page came late, that's how people see in the morning that their phone slept through it. Null when it didn't. */
    fun late(page: Page, now: Long): String? {
        val sentAt = page.message.sentAt ?: return null
        val delay = page.arrivedAt - sentAt
        if (delay <= 1.minutes.inWholeMilliseconds) return null
        return Words.arrived(length(delay), moment(page.arrivedAt, now))
    }

    companion object {
        fun length(milliseconds: Long): String {
            val minutes = milliseconds / 60_000
            fun some(count: Long, unit: String) = if (count == 1L) "1 $unit" else "$count ${unit}s"
            return when {
                minutes < 60 -> some(minutes, "minute")
                minutes < 48 * 60 -> some(minutes / 60, "hour")
                else -> some(minutes / (24 * 60), "day")
            }
        }
    }
}
