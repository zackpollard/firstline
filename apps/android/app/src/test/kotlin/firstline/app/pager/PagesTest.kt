package firstline.app.pager

import firstline.app.keep.Outcome
import firstline.app.pager.Notice.Button
import firstline.app.pager.Notice.Sound
import java.time.Instant
import kotlin.time.Duration.Companion.minutes
import kotlin.time.Duration.Companion.seconds
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

private const val HOME = "https://firstline.example.com"
private val waiting = json(200, """{"v":1,"status":"waiting"}""")
private val byAda = json(200, """{"v":1,"status":"acknowledged","by":"Ada"}""")
private val ended = json(410, """{"error":"ended","message":"This page has ended."}""")
private val arrived = json(204, "")

private fun page(ack: String, incident: Int = 9, sent: Long = START, loud: Boolean = true, title: String = "Photos is down", place: String = "") =
    """{"title":"$title","body":"For 13 minutes.","url":"$HOME/app/incidents/$incident$place","ackUrl":"$HOME/ack/$ack","arrivedUrl":"$HOME/ack/$ack/arrived","sentAt":"${Instant.ofEpochMilli(sent)}","urgent":$loud,"loud":$loud,"final":false}"""

private const val TEST = """{"title":"Firstline test","url":"","arrivedUrl":"$HOME/ack/test.a/arrived","loud":true,"final":true}"""

class PagesTest {
    private val World.notice get() = phone.screen.values.single()

    /** Answers arrivals, and everything else with [reply]. */
    private fun World.server(reply: (FakeHttp.Asked) -> firstline.app.contract.Reply?) {
        http.answers = { if (it.url.endsWith("/arrived")) arrived else reply(it) }
    }

    @Test
    fun `a loud page sounds until it's touched, for two minutes at most`() = world { w ->
        w.server { waiting }
        w.pages.arrived("i", page("a"))
        assertEquals(Sound.UntilTouched, w.notice.sound)
        assertEquals(listOf(Button.Acknowledge, Button.Open), w.notice.buttons)
        assertEquals(START + 125_000, w.phone.alarm)
        delay(119.seconds)
        assertEquals(Sound.UntilTouched, w.notice.sound)
        delay(2.seconds)
        assertEquals("the page stays without its sound", Sound.None, w.notice.sound)
        assertEquals(listOf(Button.Acknowledge, Button.Open), w.notice.buttons)
        assertNull(w.phone.alarm)
        assertEquals(listOf(15L, 30L, 45L, 60L, 75L, 90L), w.http.times("GET", "/ack/a").filter { it <= 90 })
        assertEquals(1, w.phone.heard.size)
    }

    @Test
    fun `sounds again when another app's notification cut it off, but not once it's been touched`() = world { w ->
        w.server { waiting }
        w.pages.arrived("i", page("a", incident = 1, title = "Mail is slow"))
        w.pages.arrived("i", page("b", incident = 2))
        delay(5.seconds)
        w.phone.soundCut.emit(Unit)
        assertEquals("only the newest one", listOf(0L to "Mail is slow", 0L to "Photos is down", 5_000L to "Photos is down"), w.phone.heard)
        delay(116.seconds)
        w.phone.soundCut.emit(Unit)
        assertEquals("its two minutes are over", 3, w.phone.heard.size)
        assertEquals(0, w.phone.soundCut.subscriptionCount.value)

        w.pages.arrived("i", page("c", incident = 3))
        w.pages.dismissed(w.store.now.pages.first().number)
        w.phone.soundCut.emit(Unit)
        assertEquals(4, w.phone.heard.size)
    }

    @Test
    fun `after a restart, a page that still waits is back on the screen`() = world { first ->
        first.server { waiting }
        first.pages.arrived("i", page("a", incident = 1, title = "Mail is slow"))
        first.pages.arrived("i", page("b", incident = 2, title = "Old news"))
        first.pages.dismissed(first.store.now.pages.first().number)
        delay(3.minutes)
        first.pages.arrived("i", page("c", incident = 3))
        val second = first.restarted()
        second.server { waiting }
        second.pages.restore()
        second.pages.resume()
        assertEquals(setOf("Mail is slow", "Photos is down"), second.phone.screen.values.map { it.title }.toSet())
        assertEquals("only what was still sounding", listOf("Photos is down"), second.phone.heard.map { it.second })
        assertEquals(listOf(3), second.phone.works)
        assertEquals(START + 305_000, second.phone.alarm)
        second.pages.restore()
        assertEquals("nothing is shown twice", 1, second.phone.heard.size)
    }

    @Test
    fun `what's over doesn't cover what still waits`() = world { w ->
        w.server { if (it.url.endsWith("/ack/c")) waiting else byAda }
        w.pages.arrived("i", page("a", incident = 1, title = "Mail is slow"))
        w.pages.arrived("i", page("b", incident = 2, title = "Backups failed"))
        delay(15.seconds)
        assertEquals("one notice for all that's over", "Acknowledged by Ada", w.notice.title)
        w.pages.arrived("i", page("c", incident = 3))
        assertEquals("Photos is down", w.notice.title)
    }

    @Test
    fun `a test makes room for a page, and no page for a test`() = world { w ->
        w.server { waiting }
        w.pages.arrived("i", TEST)
        w.pages.arrived("i", page("a", incident = 1))
        assertEquals("Photos is down", w.notice.title)
        w.pages.arrived("i", TEST.replace("test.", "test2."))
        assertEquals(listOf("Photos is down", "Firstline test"), w.phone.screen.values.map { it.title })
    }

    @Test
    fun `a new page has the others looked after`() = world { w ->
        w.server { if (it.url.endsWith("/ack/a") && w.second() > 200_000) ended else waiting }
        w.pages.arrived("i", page("a", incident = 1, title = "Mail is slow"))
        delay(5.minutes)
        assertEquals("nobody asks about it any more", "Mail is slow", w.notice.title)
        w.pages.arrived("i", page("b", incident = 2))
        assertEquals("what sounds is alone with its buttons", "Photos is down", w.notice.title)
        assertEquals("This page has ended.", w.store.now.pages.last().outcome?.text)
    }

    @Test
    fun `quiet pages and tests sound once`() = world { w ->
        w.server { waiting }
        w.pages.arrived("i", page("a", loud = false))
        assertEquals(Sound.Once to false, w.notice.sound to w.notice.loud)
        w.phone.screen.clear()
        w.pages.arrived("i", TEST)
        assertEquals(Sound.Once to true, w.notice.sound to w.notice.loud)
        assertEquals(listOf(Button.Open), w.notice.buttons)
        delay(3.minutes)
        assertEquals("only when the next one came", listOf(0L), w.http.times("GET", ""))
    }

    @Test
    fun `the sound ends when somebody else has acknowledged`() = world { w ->
        w.server { if (w.second() < 40_000) waiting else byAda }
        w.pages.arrived("i", page("a"))
        delay(44.seconds)
        assertEquals("Photos is down", w.notice.title)
        delay(2.seconds)
        assertEquals("Acknowledged by Ada", w.notice.title)
        assertEquals(Sound.None, w.notice.sound)
        assertNull(w.phone.alarm)
    }

    @Test
    fun `a message that can't be read is loud`() = world { w ->
        w.pages.arrived("i", null)
        assertEquals("Firstline needs you" to "Open it to see why.", w.notice.title to w.notice.text)
        assertEquals(Sound.UntilTouched, w.notice.sound)
        assertEquals(emptyList<Button>(), w.notice.buttons)
        w.pages.arrived("i", "{}")
        assertEquals("nothing says that they're the same", 2, w.phone.screen.size)
    }

    @Test
    fun `the same message twice is shown and reported once`() = world { w ->
        w.server { waiting }
        repeat(2) { w.pages.arrived("i", page("a")) }
        repeat(2) { w.pages.arrived("i", TEST) }
        assertEquals(2, w.phone.heard.size)
        assertEquals(2, w.http.asked.count { it.url.endsWith("/arrived") })
        assertEquals(2, w.store.now.pages.size)
    }

    @Test
    fun `a newer page about the same incident takes the place of the older one, and sounds again`() = world { w ->
        w.server { waiting }
        w.pages.arrived("i", page("a"))
        delay(60.seconds)
        w.pages.arrived("i", page("b", sent = START + 60_000, title = "Photos is still down", place = "#needs"))
        assertEquals("Photos is still down", w.notice.title)
        delay(100.seconds)
        assertEquals("the end of the older one doesn't end the newer one's sound", Sound.UntilTouched, w.notice.sound)
        delay(25.seconds)
        assertEquals(Sound.None, w.notice.sound)
        assertEquals(2, w.phone.heard.size)
        assertEquals("only the newer one asks for an answer", listOf(2), w.store.now.run { pages.filter { asks(it, w.clock()) }.map { it.number } })
        w.pages.arrived("i", page("c", incident = 10, sent = START + 180_000))
        assertEquals(2, w.phone.screen.size)
    }

    @Test
    fun `an older page that comes after a newer one changes nothing on the screen`() = world { w ->
        w.server { if (it.url.endsWith("/ack/new")) waiting else ended }
        w.pages.arrived("i", page("new", title = "Photos is still down"))
        val before = w.notice
        for ((ack, sent) in listOf("minute" to START - 60_000, "hour" to START - 3_600_000)) {
            w.pages.arrived("i", page(ack, sent = sent))
            assertEquals(before, w.notice)
        }
        delay(5.seconds)
        w.phone.soundCut.emit(Unit)
        assertEquals("the newer one goes on sounding", listOf(0L to "Photos is still down", 5_000L to "Photos is still down"), w.phone.heard)
        assertEquals("the phone works, so all of them have arrived", 3, w.http.times("POST", "/arrived").size)
        w.store.now.run {
            assertEquals(listOf("new", "hour", "minute").map { "$HOME/ack/$it" }.toSet(), pages.map { it.message.ackUrl }.toSet())
            assertEquals("Photos is still down", pages.first().message.title)
            assertEquals("only the newer one asks for an answer", listOf(1), pages.filter { asks(it, w.clock()) }.map { it.number })
        }
        w.pages.acknowledge(2)
        assertEquals("it can't take the newer one away", before.title, w.notice.title)
        w.phone.screen.clear()
        w.pages.dismissed(1)
        w.pages.arrived("i", page("late", sent = START - 60_000))
        assertTrue("the newer one has been seen", w.phone.screen.isEmpty())
    }

    @Test
    fun `a newer page can come while an old one is being asked about`() = world { w ->
        w.server { if (it.url.endsWith("/ack/old")) ended else waiting }
        w.http.takes = 3_000
        w.scope.launch { w.pages.arrived("i", page("old", sent = START - 600_000)) }
        delay(1.seconds)
        w.pages.arrived("i", page("new", title = "Photos is still down"))
        delay(5.seconds)
        assertEquals("Photos is still down" to Sound.UntilTouched, w.notice.title to w.notice.sound)
        assertEquals(1, w.phone.heard.size)
    }

    @Test
    fun `a phone that can't save anything shows and acknowledges a page all the same`() = world { w ->
        w.server { if (it.method == "POST") byAda else waiting }
        w.safe.fails = true
        w.pages.arrived("i", page("a"))
        assertEquals("Photos is down" to Sound.UntilTouched, w.notice.title to w.notice.sound)
        assertEquals(1, w.http.times("POST", "/arrived").size)
        assertFalse(w.store.saved)
        w.pages.acknowledge(1)
        assertEquals("Acknowledged by Ada", w.notice.title)
        assertTrue("nothing half written takes up what little room there is", w.file.parentFile!!.listFiles()!!.none { it.name.startsWith(w.file.name) })
        w.safe.fails = false
        w.pages.dismissed(1)
        assertTrue(w.store.saved)
        assertEquals("the file has all of it once there's room again", w.store.now, w.restarted().store.now)
    }

    @Test
    fun `an old page that's over comes quietly and says so`() = world { w ->
        w.server { byAda }
        w.pages.arrived("i", page("a", sent = START - 121_000))
        assertEquals("Acknowledged by Ada", w.notice.title)
        assertTrue(w.phone.heard.isEmpty())
        w.phone.screen.clear()
        w.server { ended }
        w.pages.arrived("i", page("b", sent = START - 121_000))
        assertEquals("Photos is down" to "This page has ended.", w.notice.title to w.notice.text)
        assertTrue(w.phone.heard.isEmpty())
    }

    @Test
    fun `an old page is as loud as it says when it still waits or nobody answers`() = world { w ->
        w.server { waiting }
        w.pages.arrived("i", page("a", sent = START - 121_000))
        assertEquals(1, w.phone.heard.size)
        w.http.takes = 60_000
        w.pages.arrived("i", page("b", incident = 10, sent = START - 121_000))
        assertEquals("five seconds are all it waits", listOf(0L, 5000L), w.phone.heard.map { it.first })
    }

    @Test
    fun `a page that isn't old is shown before anything is asked`() = world { w ->
        w.http.takes = 60_000
        w.pages.arrived("i", page("a", sent = START - 119_000))
        assertEquals(listOf(0L), w.phone.heard.map { it.first })
    }

    @Test
    fun `it says that a page arrived, and gives up after a while`() = world { w ->
        w.http.answers = { null }
        w.pages.arrived("i", TEST)
        delay(5.minutes)
        assertEquals(listOf(0L, 2, 7, 17, 37), w.http.times("POST", "/arrived"))
        w.http.asked.clear()
        w.http.answers = { json(404, "No.") }
        w.pages.arrived("i", page("a"))
        delay(1.minutes)
        assertEquals(1, w.http.times("POST", "/arrived").size)
    }

    @Test
    fun `nothing is reported that nobody can see`() = world { w ->
        w.server { waiting }
        w.phone.allowed = false
        w.pages.arrived("i", page("a"))
        delay(5.minutes)
        assertTrue(w.http.times("POST", "/arrived").isEmpty())
        assertEquals("it's in the list all the same", 1, w.store.now.pages.size)
    }

    @Test
    fun `an acknowledgement is only shown once Firstline has it`() = world { w ->
        w.http.takes = 1000
        w.server { if (it.method == "POST") byAda else waiting }
        w.pages.arrived("i", page("a"))
        w.pages.acknowledge(1)
        assertEquals("Photos is down" to "Acknowledging…", w.notice.title to w.notice.text)
        assertEquals("the sound stops at once", Sound.None, w.notice.sound)
        delay(2.seconds)
        assertEquals("Acknowledged by Ada" to "Photos is down", w.notice.title to w.notice.text)
        assertEquals(emptyList<Button>(), w.notice.buttons)
        assertTrue(w.notice.passes)
        assertNull(w.phone.alarm)
    }

    @Test
    fun `it goes on trying to acknowledge for ten minutes, then says loudly that it couldn't`() = world { w ->
        w.server { null }
        w.pages.arrived("i", page("a"))
        w.pages.acknowledge(1)
        delay(14.seconds)
        assertEquals("Acknowledging…", w.notice.text)
        delay(2.seconds)
        assertEquals("Not acknowledged yet: no connection to Firstline", w.notice.text)
        assertEquals(START + 605_000, w.phone.alarm)
        delay(9.minutes)
        assertEquals(1, w.phone.heard.size)
        assertEquals(listOf(0L, 2, 7, 17, 37, 67, 97), w.http.times("POST", "/ack/a").take(7))
        delay(1.minutes)
        assertEquals("Not acknowledged", w.notice.title)
        assertEquals("Photos is down\nFirstline can't be reached, and goes on paging.", w.notice.text)
        assertEquals(Sound.UntilTouched to true, w.notice.sound to w.notice.loud)
        assertEquals(listOf(Button.Again, Button.Open), w.notice.buttons)
        w.server { byAda }
        w.pages.acknowledge(1)
        assertEquals("Acknowledged by Ada", w.notice.title)
    }

    @Test
    fun `a failed acknowledgement of a quiet page is loud too`() = world { w ->
        w.server { json(404, """{"error":"unknown","message":"This page can't be acknowledged from here."}""") }
        w.pages.arrived("i", page("a", loud = false))
        w.pages.acknowledge(1)
        assertEquals("Not acknowledged" to true, w.notice.title to w.notice.loud)
        assertEquals(listOf(Button.Open), w.notice.buttons)
        assertEquals(Outcome.Kind.Refused, w.store.now.pages.single().outcome?.kind)
    }

    @Test
    fun `it tries at once when the network is back`() = world { w ->
        w.server { null }
        w.pages.arrived("i", page("a"))
        w.pages.acknowledge(1)
        delay(100.seconds)
        w.server { byAda }
        launch { w.phone.networkBack.emit(Unit) }.join()
        assertEquals("Acknowledged by Ada", w.notice.title)
        assertEquals(100L, w.http.times("POST", "/ack/a").last())
    }

    @Test
    fun `what only looks like Firstline acknowledges nothing`() = world { w ->
        w.server { json(200, "<html>Sign in</html>") }
        w.pages.arrived("i", page("a"))
        w.pages.acknowledge(1)
        delay(1.minutes)
        assertEquals("Not acknowledged yet: no connection to Firstline", w.notice.text)
    }

    @Test
    fun `a page that has ended goes, and a newer one about the same incident stays`() = world { w ->
        w.server { if (it.url.endsWith("/a")) ended else waiting }
        w.pages.arrived("i", page("a"))
        w.pages.arrived("i", page("b", title = "Photos is still down"))
        w.pages.acknowledge(1)
        assertEquals("Photos is still down", w.notice.title)
        assertEquals(Sound.UntilTouched, w.notice.sound)
        assertTrue(w.store.now.page(1)!!.over)
        w.server { ended }
        w.pages.acknowledge(2)
        assertEquals("This page has ended.", w.notice.text)
    }

    @Test
    fun `acknowledging goes on after the app was stopped`() = world { w ->
        w.server { null }
        w.pages.arrived("i", page("a"))
        w.pages.acknowledge(1)
        delay(60.seconds)
        val later = w.restarted()
        later.http.answers = { byAda }
        later.pages.resume().forEach { it.join() }
        assertEquals(Outcome.Kind.Acknowledged, later.store.now.page(1)!!.outcome?.kind)
    }

    @Test
    fun `after the app was stopped for long, it says that it couldn't acknowledge`() = world { w ->
        w.server { null }
        w.pages.arrived("i", page("a"))
        w.pages.acknowledge(1)
        delay(1.seconds)
        val later = w.restarted()
        delay(11.minutes)
        later.pages.resume()
        assertEquals("Not acknowledged", later.phone.screen.values.single().title)
        assertEquals(1, later.phone.heard.size)
    }

    @Test
    fun `the sound ends after the app was stopped`() = world { w ->
        w.server { null }
        w.pages.arrived("i", page("a"))
        val later = w.restarted()
        later.phone.show(w.notice)
        delay(3.minutes)
        later.pages.resume()
        assertEquals(Sound.None, later.phone.screen.values.single().sound)
        assertNull(later.phone.alarm)
    }

    @Test
    fun `removing the notification ends the sound, and it doesn't come back`() = world { w ->
        w.server { waiting }
        w.pages.arrived("i", page("a"))
        w.phone.screen.clear()
        w.pages.dismissed(1)
        assertNull(w.phone.alarm)
        delay(5.minutes)
        assertTrue(w.phone.screen.isEmpty())
        assertTrue("nobody is asked about it any more", w.http.times("GET", "/ack/a").isEmpty())
    }

    @Test
    fun `looking at the list finds out what's over, without new notifications`() = world { w ->
        w.server { waiting }
        w.pages.arrived("i", page("a"))
        w.pages.arrived("i", page("b", incident = 10))
        w.phone.screen.clear()
        listOf(1, 2).forEach(w.pages::dismissed)
        w.server { if (it.url.endsWith("/a")) byAda else waiting }
        w.pages.look()
        assertTrue(w.phone.screen.isEmpty())
        assertFalse(w.store.now.page(1)!!.waits(w.clock()))
        assertTrue(w.store.now.page(2)!!.waits(w.clock()))
    }

    @Test
    fun `the list holds 100 messages and forgets them after 30 days`() = world { w ->
        w.server { waiting }
        repeat(105) { w.pages.arrived("i", page("p$it", incident = it, loud = false)) }
        assertEquals(100, w.store.now.pages.size)
        assertEquals(105, w.store.now.pages.first().number)
        delay((31 * 24 * 60).minutes)
        w.pages.arrived("i", TEST)
        assertEquals(1, w.store.now.pages.size)
    }

    @Test
    fun `a message is forgotten after 30 days, also when no other one comes`() = world { first ->
        first.server { byAda }
        first.pages.arrived("i", page("a"))
        delay((29 * 24 * 60).minutes)
        first.pages.tidy()
        assertEquals(1, first.store.now.pages.size)
        delay((2 * 24 * 60).minutes)
        val second = first.restarted()
        second.pages.resume()
        assertEquals(0, second.store.now.pages.size)
    }

    @Test
    fun `a notification goes with its page`() = world { w ->
        w.server { waiting }
        w.pages.arrived("i", page("old", incident = 1, title = "Mail is slow", loud = false))
        w.pages.arrived("i", page("older", incident = 2, title = "Photos is down", loud = false))
        assertEquals(setOf("Mail is slow", "Photos is down"), w.phone.screen.values.map { it.title }.toSet())
        delay((20 * 24 * 60).minutes)
        w.pages.arrived("i", page("newer", incident = 2, title = "Photos is still down", loud = false))
        delay((11 * 24 * 60).minutes)
        w.pages.tidy()
        assertEquals("the newer page about that incident keeps its place", listOf("Photos is still down"), w.phone.screen.values.map { it.title })
    }

    @Test
    fun `opening an incident from an older page ends the newer one's sound for good`() = world { w ->
        w.server { waiting }
        w.pages.arrived("i", page("a"))
        delay(60.seconds)
        w.pages.arrived("i", page("b", sent = START + 60_000))
        w.pages.opened(1)
        assertTrue(w.phone.screen.isEmpty())
        assertNull(w.phone.alarm)
        val next = w.restarted()
        next.server { waiting }
        next.pages.restore()
        assertTrue("nothing comes back after a restart", next.phone.screen.isEmpty())
    }

    @Test
    fun `an acknowledgement counts for the newer page about the same incident too`() = world { w ->
        w.server { if (it.method == "POST") null else waiting }
        w.pages.arrived("i", page("a"))
        w.pages.acknowledge(1)
        delay(60.seconds)
        w.pages.arrived("i", page("b", sent = START + 60_000))
        w.server { byAda }
        delay(60.seconds)
        assertEquals(listOf(true, true), w.store.now.pages.map { it.over })
        val offline = w.restarted()
        offline.server { null }
        offline.pages.restore()
        assertTrue(offline.phone.screen.isEmpty())
    }

    @Test
    fun `a page that's being acknowledged stays however many come after it`() = world { w ->
        w.server { null }
        w.pages.arrived("i", page("first", incident = 1000))
        w.pages.acknowledge(1)
        repeat(100) { w.pages.arrived("i", page("p$it", incident = it, loud = false)) }
        delay(13.minutes) // ten to acknowledge, and two for the sound that says it didn't work
        assertEquals(Outcome.Kind.GaveUp, w.store.now.page(1)?.outcome?.kind)
        w.pages.arrived("i", TEST)
        assertNull("then it goes like the others", w.store.now.page(1))
        assertEquals(100, w.store.now.pages.size)
    }

    @Test
    fun `what Android writes down about a page doesn't say where it's from`() = world { w ->
        w.server { waiting }
        w.pages.arrived("i", page("a"))
        assertTrue(w.phone.screen.keys.none { "example" in it || "/" in it })
    }
}
