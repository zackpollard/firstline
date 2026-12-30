package firstline.app.pager

import firstline.app.Words
import firstline.app.contract.Link
import firstline.app.contract.jsonObject
import firstline.app.contract.text
import firstline.app.keep.Safe
import firstline.app.keep.Store
import java.io.File
import kotlin.time.Duration.Companion.days
import kotlin.time.Duration.Companion.hours
import kotlin.time.Duration.Companion.minutes
import kotlin.time.Duration.Companion.seconds
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.jsonObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Test

private const val HOME = "https://firstline.example.com"
private val LINK = Link(HOME, "pair_a")
private val again = json(502, "<h1>Bad Gateway</h1>")
private fun no(status: Int, error: String, message: String = "No.") = json(status, """{"error":"$error","message":"$message"}""")

class ServersTest {
    private val FakeHttp.Asked.said: JsonObject get() = jsonObject(body!!)!!
    private val FakeHttp.Asked.endpoint get() = said["subscription"]!!.jsonObject.text("endpoint")!!
    private val World.server get() = store.now.servers.single()

    /** A push service that gives an address for each instance, and a server that takes whatever it's told. */
    private class Firstline(val w: World) {
        var endpoint = ""
        var enabled = true
        var problem = ""
        var pushKey = PUSH_KEY
        var keys = 0
        var override: (FakeHttp.Asked) -> firstline.app.contract.Reply? = { null }

        init {
            w.phone.onRegister = { instance, _ -> w.servers.gotAddress(instance, "https://push.example.com/$instance") }
            w.http.answers = { asked -> override(asked) ?: reply(asked) }
        }

        private fun reply(asked: FakeHttp.Asked) = when ("${asked.method} ${java.net.URI(asked.url).path}") {
            "GET /device/server" -> json(200, """{"v":1,"pushKey":"$pushKey"}""")
            "POST /device/pair" -> take(asked).let { channel(endpoint, key = "dev_${++keys}", status = 201) }
            "PUT /device/channel" -> take(asked).let { state() }
            "DELETE /device/channel" -> json(200, "{}")
            else -> state()
        }

        private fun take(asked: FakeHttp.Asked) {
            endpoint = jsonObject(asked.body!!)!!["subscription"]!!.jsonObject.text("endpoint")!!
            problem = ""
        }

        private fun state() = channel(endpoint, enabled, problem, pushKey)
    }

    private suspend fun trouble(run: suspend () -> Unit): Trouble {
        try {
            run()
        } catch (trouble: Trouble) {
            return trouble
        }
        fail("It worked.")
        throw IllegalStateException()
    }

    @Test
    fun `pairing hands in the address and saves the key`() = world { w ->
        val firstline = Firstline(w)
        w.servers.pair(LINK, "Ada's phone")
        val pair = w.http.asked.single { it.method == "POST" }
        assertEquals("pair_a", pair.said.text("code"))
        assertEquals("Ada's phone", pair.said.text("name"))
        assertEquals("android", pair.said.text("platform"))
        assertTrue("only the phone's own channel gets the key", w.http.asked.all { it.key == null })
        assertEquals("dev_1", w.server.key)
        assertEquals("Ada", w.server.owner)
        assertEquals(PUSH_KEY, w.phone.registered[w.server.instance])
        assertEquals(firstline.endpoint, w.store.now.registration(w.server.instance)!!.endpoint)
        w.servers.test(w.server.id)
        assertEquals("dev_1", w.http.asked.last().key)
    }

    @Test
    fun `pairing tries three times, then says that nobody answers`() = world { w ->
        w.http.answers = { null }
        val trouble = trouble { w.servers.pair(LINK, "Phone") }
        assertEquals(Words.NO_ANSWER, trouble.message)
        assertEquals(listOf(0L, 2, 7), w.http.times("GET", "/device/server"))
        assertTrue(w.store.now.servers.isEmpty())
    }

    @Test
    fun `a lost answer doesn't make a second address for the next code`() = world { w ->
        val firstline = Firstline(w)
        var asked = 0
        firstline.override = { if (it.method == "POST") (if (asked++ == 0) again else no(403, "code", "This code has expired.")) else null }
        val trouble = trouble { w.servers.pair(LINK, "Phone") }
        assertTrue(trouble.code)
        assertEquals("This code has expired.", trouble.message)
        firstline.override = { null }
        w.servers.pair(LINK.copy(code = "pair_b"), "Phone")
        assertEquals("one address for all of it", 1, w.http.asked.filter { it.method == "POST" }.map { it.endpoint }.toSet().size)
        assertEquals(1, w.store.now.registrations.size)
    }

    @Test
    fun `an address from a pairing that never worked goes back after a day`() = world { w ->
        val firstline = Firstline(w)
        firstline.override = { if (it.method == "POST") no(403, "code") else null }
        trouble { w.servers.pair(LINK, "Phone") }
        val left = w.store.now.registrations.single().instance
        delay(25.hours)
        w.servers.lookAfter()
        assertEquals(listOf(left), w.phone.givenBack)
        assertTrue(w.store.now.registrations.isEmpty())
    }

    @Test
    fun `without anything that brings messages, it says what to install`() = world { w ->
        Firstline(w)
        w.phone.pushThere = false
        assertTrue(trouble { w.servers.pair(LINK, "Phone") }.message.contains("UnifiedPush"))
        w.phone.pushThere = true
        w.phone.onRegister = { instance, _ -> w.servers.gotNoAddress(instance, "ACTION_REQUIRED") }
        assertTrue(trouble { w.servers.pair(LINK, "Phone") }.message.contains("needs something from you"))
        w.phone.onRegister = { _, _ -> }
        assertTrue(trouble { w.servers.pair(LINK, "Phone") }.message.contains("got no address"))
    }

    @Test
    fun `an address that fails for lack of a network is asked for again`() = world { w ->
        val firstline = Firstline(w)
        var tries = 0
        w.phone.onRegister = { instance, _ -> if (++tries < 3) w.servers.gotNoAddress(instance, "INTERNAL_ERROR") else w.servers.gotAddress(instance, "https://push.example.com/late") }
        w.servers.pair(LINK, "Phone")
        assertEquals("https://push.example.com/late", firstline.endpoint)
    }

    @Test
    fun `pairing again removes the old channel, or tries later while a page waits there`() = world { w ->
        val firstline = Firstline(w)
        w.servers.pair(LINK, "Phone")
        val old = w.server
        firstline.override = { if (it.method == "DELETE") no(409, "conflict") else null }
        w.servers.pair(LINK.copy(code = "pair_b"), "Phone")
        assertNotEquals(old.instance, w.server.instance)
        assertEquals("dev_2", w.server.key)
        assertEquals("dev_1", w.http.asked.last { it.method == "DELETE" }.key)
        assertTrue("the old address stays as long as its channel", w.phone.givenBack.isEmpty())
        firstline.override = { null }
        delay(1.days)
        w.servers.lookAfter()
        assertEquals("dev_1", w.http.asked.last { it.method == "DELETE" }.key)
        assertEquals(listOf(old.instance), w.phone.givenBack)
        assertTrue(w.store.now.leaving.isEmpty())
        assertEquals("dev_2", w.server.key)
    }

    @Test
    fun `a gone address is renewed, and the old one stays for an hour`() = world { w ->
        val firstline = Firstline(w)
        w.servers.pair(LINK, "Phone")
        val old = w.server
        firstline.problem = "the push address expired"
        firstline.enabled = false
        delay(1.days)
        w.servers.lookAfter()
        assertNotEquals(old.instance, w.server.instance)
        assertEquals("https://push.example.com/${w.server.instance}", firstline.endpoint)
        assertTrue(w.phone.givenBack.isEmpty())
        assertEquals("the job comes back for the old address", w.clock() + 1.hours.inWholeMilliseconds, w.phone.lookAfterAt)
        delay(1.hours)
        w.servers.lookAfter()
        assertEquals(listOf(old.instance), w.phone.givenBack)
        // The server still calls it a problem. That mustn't become a new address every time.
        val fresh = w.server.instance
        w.store.update { state -> state.changeServer(old.id) { it.copy(renewedAt = w.clock(), nextAt = 0) } }
        firstline.problem = "still"
        w.servers.lookAfter()
        assertEquals(fresh, w.server.instance)
    }

    @Test
    fun `another push key takes a new address, and another address only a word`() = world { w ->
        val firstline = Firstline(w)
        w.servers.pair(LINK, "Phone")
        val first = w.server.instance
        firstline.endpoint = "https://push.example.com/other"
        delay(1.days)
        w.servers.lookAfter()
        assertEquals("the address was fine", first, w.server.instance)
        assertEquals("https://push.example.com/$first", firstline.endpoint)
        firstline.pushKey = PUSH_KEY.reversed()
        delay(1.days)
        w.servers.lookAfter()
        assertNotEquals(first, w.server.instance)
        assertEquals(PUSH_KEY.reversed(), w.phone.registered[w.server.instance])
    }

    @Test
    fun `when a new address doesn't come, the old one stays and it tries again`() = world { w ->
        val firstline = Firstline(w)
        w.servers.pair(LINK, "Phone")
        val old = w.server.instance
        firstline.problem = "HTTP 500"
        w.phone.onRegister = { instance, _ -> w.servers.gotNoAddress(instance, "INTERNAL_ERROR") }
        delay(1.days)
        w.servers.lookAfter()
        assertEquals(old, w.server.instance)
        assertTrue(old in w.phone.registered)
        assertEquals(1.minutes.inWholeMilliseconds, w.phone.lookAfterAt!! - w.clock())
        w.phone.onRegister = { instance, _ -> w.servers.gotAddress(instance, "https://push.example.com/$instance") }
        delay(1.minutes)
        w.servers.lookAfter()
        assertNotEquals(old, w.server.instance)
        assertNull(w.server.coming)
    }

    @Test
    fun `a new address from the push app goes to the server by itself`() = world { w ->
        val firstline = Firstline(w)
        w.servers.pair(LINK, "Phone")
        w.servers.gotAddress(w.server.instance, "https://push.example.com/moved")
        delay(1.seconds)
        assertEquals("https://push.example.com/moved", firstline.endpoint)
        val asked = w.http.asked.size
        w.servers.gotAddress(w.server.instance, "https://push.example.com/moved")
        delay(1.seconds)
        assertEquals("nothing is new", asked, w.http.asked.size)
    }

    @Test
    fun `when the push app is removed, another one takes over`() = world { w ->
        val firstline = Firstline(w)
        w.servers.pair(LINK, "Phone")
        val old = w.server.instance
        w.servers.lostAddress(old)
        delay(1.seconds)
        assertNotEquals(old, w.server.instance)
        assertEquals("https://push.example.com/${w.server.instance}", firstline.endpoint)
    }

    @Test
    fun `with nothing left that brings messages, opening the app tries again at once`() = world { w ->
        val firstline = Firstline(w)
        w.servers.pair(LINK, "Phone")
        w.phone.pushThere = false
        w.servers.lostAddress(w.server.instance)
        delay(10.minutes)
        w.servers.lookAfter()
        assertTrue(w.store.now.isDeaf(w.server))
        w.phone.pushThere = true
        w.servers.lookAfter(opened = true)
        assertFalse(w.store.now.isDeaf(w.server))
        assertEquals("https://push.example.com/${w.server.instance}", firstline.endpoint)
    }

    @Test
    fun `it forgets a server that says so, and none that only seems to`() = world { w ->
        val firstline = Firstline(w)
        w.servers.pair(LINK, "Phone")
        firstline.override = { json(401, "<h1>Unauthorized</h1>") }
        delay(1.days)
        w.servers.lookAfter()
        assertEquals(1, w.store.now.servers.size)
        firstline.override = { no(401, "unpaired") }
        w.pages.arrived(w.server.instance, """{"title":"Photos is down"}""")
        delay(5.minutes)
        w.servers.lookAfter()
        assertTrue(w.store.now.servers.isEmpty() && w.store.now.registrations.isEmpty() && w.store.now.pages.isEmpty())
        w.phone.screen.values.single().let { assertTrue(it.title == Words.UNPAIRED_TITLE && "firstline.example.com" in it.text) }
    }

    @Test
    fun `it asks again after 1, 5, 15 and 60 minutes, then the next day`() = world { w ->
        val firstline = Firstline(w)
        w.servers.pair(LINK, "Phone")
        firstline.override = { again }
        delay(1.days)
        val waits = List(5) {
            w.servers.lookAfter()
            ((w.phone.lookAfterAt!! - w.clock()) / 60_000).also { delay(it.minutes) }
        }
        assertEquals(listOf(1L, 5, 15, 60, 20 * 60), waits)
        firstline.override = { json(429, """{"error":"too_many","message":"Too often."}""").copy(retryAfterSeconds = 90) }
        w.servers.lookAfter()
        assertEquals(90_000L, w.phone.lookAfterAt!! - w.clock())
    }

    @Test
    fun `opening the app asks at most every 15 minutes`() = world { w ->
        Firstline(w)
        w.servers.pair(LINK, "Phone")
        val before = w.http.asked.size
        w.servers.lookAfter(opened = true)
        assertEquals(before, w.http.asked.size)
        delay(15.minutes)
        repeat(2) { w.servers.lookAfter(opened = true) }
        assertEquals(before + 1, w.http.asked.size)
    }

    @Test
    fun `after an update the server hears the new version`() = world { w ->
        Firstline(w)
        w.servers.pair(LINK, "Phone")
        w.phone.version = "1.1"
        w.servers.lookAfter()
        assertEquals("PUT" to "1.1", w.http.asked.last().let { it.method to it.said.text("version") })
        val asked = w.http.asked.size
        w.servers.lookAfter()
        assertEquals(asked, w.http.asked.size)
    }

    @Test
    fun `an address that Google could drop is asked for again after 30 days`() = world { w ->
        Firstline(w)
        w.servers.pair(LINK, "Phone")
        val asked = mutableListOf<String>()
        w.phone.onRegister = { instance, _ -> asked += instance }
        delay(29.days)
        w.servers.lookAfter()
        assertTrue(asked.isEmpty())
        delay(2.days)
        w.servers.lookAfter()
        assertEquals(listOf(w.server.instance), asked)
    }

    @Test
    fun `a page that waits keeps the phone paired, and a silent server can be forgotten`() = world { w ->
        val firstline = Firstline(w)
        w.servers.pair(LINK, "Phone")
        firstline.override = { no(409, "conflict", "Acknowledge the page first.") }
        assertEquals("Acknowledge the page first.", trouble { w.servers.unpair(w.server.id) }.message)
        firstline.override = { again }
        assertTrue(trouble { w.servers.unpair(w.server.id) }.unreachable)
        assertEquals(1, w.store.now.servers.size)
        val instance = w.server.instance
        w.servers.forget(w.server.id, tell = false)
        assertEquals(listOf(instance), w.phone.givenBack)
        assertTrue(w.phone.screen.isEmpty())
    }

    @Test
    fun `it follows a server that moved, and nobody else`() = world { w ->
        val firstline = Firstline(w)
        w.servers.pair(LINK, "Phone")
        w.pages.onOtherOrigin = { id, origin -> w.scope.launch { w.servers.moved(id, origin) } }
        firstline.override = { if ("other" in it.url) again else null }
        w.pages.arrived(w.server.instance, """{"title":"a","arrivedUrl":"https://other.example.com/ack/a/arrived"}""")
        assertEquals(HOME, w.server.address)
        w.pages.arrived(w.server.instance, """{"title":"a","arrivedUrl":"https://new.example.com/ack/b/arrived"}""")
        assertEquals("https://new.example.com", w.server.address)
        assertEquals("dev_1", w.http.asked.last { it.url == "https://new.example.com/device/channel" }.key)
    }

    @Test
    fun `another push app brings every server a new address, or everything stays as it was`() = world { w ->
        val firstline = Firstline(w)
        w.servers.pair(LINK, "Phone")
        w.servers.use("com.example.push")
        assertEquals("com.example.push", w.store.now.pushApp)
        assertEquals("https://push.example.com/${w.server.instance}", firstline.endpoint)
        assertEquals(1, w.phone.registered.size)
        w.phone.onRegister = { instance, _ ->
            if (w.store.now.pushApp == "com.example.broken") w.servers.gotNoAddress(instance, "ACTION_REQUIRED")
            else w.servers.gotAddress(instance, "https://push.example.com/$instance")
        }
        trouble { w.servers.use("com.example.broken") }
        assertEquals("com.example.push", w.store.now.pushApp)
        assertEquals("https://push.example.com/${w.server.instance}", firstline.endpoint)
    }

    @Test
    fun `another push app without a network leaves no phone without an address for long`() = world { w ->
        val firstline = Firstline(w)
        w.servers.pair(LINK, "Phone")
        val works = w.phone.onRegister
        w.phone.onRegister = { instance, _ -> w.servers.gotNoAddress(instance, "NETWORK") }
        firstline.override = { null }
        trouble { w.servers.use("com.example.push") }
        assertTrue(w.store.now.isDeaf(w.server))
        // The server answers all the while. Only the address is missing.
        val waits = List(5) { ((w.phone.lookAfterAt!! - w.clock()) / 60_000).also { delay(it.minutes); w.servers.lookAfter() } }
        assertEquals(listOf(1L, 5, 15, 60, 20 * 60), waits)
        w.phone.onRegister = works
        w.servers.lookAfter(opened = true)
        assertEquals("https://push.example.com/${w.server.instance}", firstline.endpoint)
        assertFalse(w.store.now.isDeaf(w.server))
    }

    @Test
    fun `a server that doesn't answer keeps no other one from getting the new address`() = world { w ->
        val firstline = Firstline(w)
        w.servers.pair(Link("https://two.example.com", "pair_a"), "Phone")
        w.servers.pair(LINK, "Phone")
        firstline.override = { again.takeIf { _ -> "two." in it.url } }
        assertEquals("two.example.com doesn't answer, so it doesn't know this phone's new address yet.", trouble { w.servers.use("com.example.push") }.message)
        val (two, one) = w.store.now.servers
        assertEquals("https://push.example.com/${one.instance}", firstline.endpoint)
        assertFalse(w.store.now.isDeaf(one))
        assertEquals(1.minutes.inWholeMilliseconds, w.phone.lookAfterAt!! - w.clock())
        firstline.override = { null }
        delay(1.minutes)
        w.servers.lookAfter()
        assertFalse(w.store.now.isDeaf(w.store.now.server(two.id)!!))
    }

    @Test
    fun `a test that finds something wrong with the address has it renewed`() = world { w ->
        val firstline = Firstline(w)
        w.servers.pair(LINK, "Phone")
        val old = w.server.instance
        firstline.pushKey = PUSH_KEY.reversed()
        w.servers.test(w.server.id)
        delay(1.seconds)
        assertNotEquals(old, w.server.instance)
        assertEquals("https://push.example.com/${w.server.instance}", firstline.endpoint)

        delay(2.hours)
        val second = w.server.instance
        firstline.problem = "the push address expired"
        firstline.override = { if (it.url.endsWith("/test")) no(502, "push", "The push address expired.") else null }
        assertEquals("The push address expired.", trouble { w.servers.test(w.server.id) }.message)
        delay(1.seconds)
        assertNotEquals(second, w.server.instance)

        val third = w.server.instance
        firstline.problem = "still"
        trouble { w.servers.test(w.server.id) }
        delay(1.seconds)
        assertEquals("once an hour is enough", third, w.server.instance)
    }

    @Test
    fun `a phone that can't save anything isn't paired`() = world { w ->
        Firstline(w)
        w.safe.fails = true
        assertTrue(trouble { w.servers.pair(LINK, "Phone") }.message.contains("can't save"))
        assertTrue("the code is still good", w.http.asked.none { it.method == "POST" })
        w.safe.fails = false
        w.servers.pair(LINK, "Phone")
        assertEquals("dev_1", w.restarted().server.key)
    }

    @Test
    fun `with more than one server, a page says where it's from`() = world { w ->
        Firstline(w)
        w.servers.pair(LINK, "Phone")
        val first = w.server
        w.pages.arrived(first.instance, """{"title":"a"}""")
        assertNull(w.phone.screen.values.last().host)
        w.servers.pair(Link("https://two.example.com:8443", "pair_b"), "Phone")
        w.pages.arrived(first.instance, """{"title":"b"}""")
        assertEquals("firstline.example.com", w.phone.screen.values.last().host)
        w.pages.arrived(w.store.now.servers.last().instance, """{"title":"c"}""")
        assertEquals("two.example.com:8443", w.phone.screen.values.last().host)
    }

    @Test
    fun `a file that can't be opened leaves an app that says so`() = world { w ->
        Firstline(w)
        w.servers.pair(LINK, "Phone")
        assertEquals("dev_1", w.restarted().server.key)
        w.file.writeText("noise")
        assertTrue(w.restarted().store.now.lost)
    }

    /** A key store that can't be used for a while. */
    private class Busy(var fails: Int) : Safe {
        override fun seal(open: ByteArray) = open
        override fun open(sealed: ByteArray) = if (fails-- > 0) throw java.security.KeyStoreException("busy") else sealed
    }

    @Test
    fun `a key store that fails for a while costs no pairing`() = world { w ->
        Firstline(w)
        w.servers.pair(LINK, "Phone")
        repeat(3) {
            val store = Store(w.file, Busy(Int.MAX_VALUE))
            assertTrue(store.now.lost)
            assertTrue("a page can still come", store.update { it.copy(next = it.next + 1) }.next > 1_000_000)
        }
        // The next start finds it again, and so does a check of an app that has been running since.
        assertEquals("dev_1", Store(w.file, Busy(0)).now.servers.single().key)
        val busy = Busy(6)
        val running = Store(w.file, busy)
        assertTrue(running.now.lost)
        running.recover()
        assertEquals("dev_1", running.now.servers.single().key)
        assertFalse(running.now.lost)
        assertEquals("dev_1", Store(w.file, Busy(0)).now.servers.single().key)
    }

    @Test
    fun `a new pairing ends the search for the old one`() = world { w ->
        val before = File(w.file.path + ".aside")
        w.file.writeText("noise")
        val next = w.restarted()
        assertTrue(next.store.now.lost && before.exists())
        Firstline(next)
        next.servers.pair(LINK, "Phone")
        assertFalse(next.store.now.lost)
        assertFalse(before.exists())
        assertEquals("dev_1", next.restarted().server.key)
    }

    @Test
    fun `a server that was forgotten while it was away hears it later`() = world { w ->
        val firstline = Firstline(w)
        w.servers.pair(LINK, "Phone")
        firstline.override = { again }
        w.servers.forget(w.server.id, tell = false)
        assertTrue(w.store.now.servers.isEmpty())
        assertTrue("its address is gone", w.phone.registered.isEmpty())
        w.servers.lookAfter()
        firstline.override = { null }
        val before = w.http.times("DELETE", "/device/channel").size
        repeat(3) {
            delay(1.days)
            w.servers.lookAfter()
        }
        assertEquals("once, with the key it had", listOf("dev_1"), w.http.asked.filter { it.method == "DELETE" }.drop(before).map { it.key })
        assertTrue(w.store.now.leaving.isEmpty())
    }

    @Test
    fun `losing the address that was to come begins a new one`() = world { w ->
        val firstline = Firstline(w)
        w.servers.pair(LINK, "Phone")
        firstline.override = { again }
        trouble { w.servers.use("com.example.push") }
        w.servers.lostAddress(w.server.coming!!)
        delay(1.seconds)
        firstline.override = { null }
        delay(1.days)
        w.servers.lookAfter()
        assertFalse(w.store.now.isDeaf(w.server))
        assertEquals("https://push.example.com/${w.server.instance}", firstline.endpoint)
    }

    @Test
    fun `the old channel stays for as long as the new pairing isn't in the file`() = world { w ->
        val firstline = Firstline(w)
        w.servers.pair(LINK, "Phone")
        firstline.override = {
            if (it.method == "POST") w.safe.fails = true
            null
        }
        w.servers.pair(LINK.copy(code = "pair_b"), "Phone")
        assertTrue(w.http.times("DELETE", "/device/channel").isEmpty())
        w.safe.fails = false
        delay(1.days)
        w.servers.lookAfter()
        assertEquals(listOf("dev_1"), w.http.asked.filter { it.method == "DELETE" }.map { it.key })
        assertEquals("dev_2", w.restarted().server.key)
    }
}
