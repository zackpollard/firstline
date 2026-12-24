package firstline.app.ui

import firstline.app.contract.Message
import firstline.app.keep.Page
import java.time.Instant
import java.time.ZoneId
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class TimesTest {
    private val now = at("2026-12-24T06:30:00Z")
    private val berlin = Times(ZoneId.of("Europe/Berlin"), hours24 = true)

    private fun at(text: String) = Instant.parse(text).toEpochMilli()
    private fun page(sent: String?, arrived: String) = Page(1, "s", Message.unreadable.copy(sentAt = sent?.let(::at)), at(arrived))

    @Test
    fun `names the day unless it's today, in the phone's zone`() {
        assertEquals("00:10", berlin.moment(at("2026-12-23T23:10:00Z"), now))
        assertEquals("Yesterday, 23:50", berlin.moment(at("2026-12-23T22:50:00Z"), now))
        assertEquals("Mon 21 Dec, 12:00", berlin.moment(at("2026-12-21T11:00:00Z"), now))
        assertEquals("Sun 4 Jan 2026, 12:00", berlin.moment(at("2026-01-04T11:00:00Z"), now))
        assertEquals("12:10 am".uppercase(), Times(ZoneId.of("Europe/Berlin"), hours24 = false).moment(at("2026-12-23T23:10:00Z"), now))
    }

    @Test
    fun `tells when a page came late`() {
        assertNull("a phone's clock is never exact", berlin.late(page("2026-12-24T02:00:00Z", "2026-12-24T02:01:00Z"), now))
        assertNull(berlin.late(page(null, "2026-12-24T02:01:00Z"), now))
        assertEquals("Arrived 1 minute later: 03:01", berlin.late(page("2026-12-24T02:00:00Z", "2026-12-24T02:01:59Z"), now))
        assertEquals("Arrived 2 hours later: 05:20", berlin.late(page("2026-12-24T02:00:00Z", "2026-12-24T04:20:00Z"), now))
        assertEquals("Arrived 3 days later: 05:20", berlin.late(page("2026-12-21T02:00:00Z", "2026-12-24T04:20:00Z"), now))
    }
}
