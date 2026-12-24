package firstline.app.contract

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Test

/** What the shared examples leave open. */
class ReadingTest {
    private fun problem(read: () -> Unit) = assertThrows(LinkException::class.java) { read() }.problem

    @Test
    fun `only a debug build takes a server without encryption, and only on this computer`() {
        val link = "firstline://pair?code=pair_a&server=http%3A%2F%2Flocalhost%3A8080"
        assertEquals("http://localhost:8080", readLink(link, local = true).server)
        assertEquals(LinkProblem.NotHttps, problem { readLink(link, local = false) })
        assertEquals(LinkProblem.NotHttps, problem { readLink("firstline://pair?code=a&server=http%3A%2F%2Flocalhost.example.com", local = true) })
        assertNull(Message.read("""{"title":"a","ackUrl":"http://localhost/ack/a"}""", local = false).ackUrl)
        assertEquals("http://localhost/ack/a", Message.read("""{"title":"a","ackUrl":"http://localhost/ack/a"}""", local = true).ackUrl)
    }

    @Test
    fun `typing takes a bare host, a whole address and a whole link`() {
        val expected = Link("https://firstline.example.com", "pair_a")
        assertEquals(expected, readTyped(" Firstline.example.com ", " pair_a\n", local = false))
        assertEquals(expected, readTyped("https://firstline.example.com/", "pair_a", local = false))
        val link = "firstline://pair?code=pair_a&server=https%3A%2F%2Ffirstline.example.com&v=1"
        assertEquals(expected, readTyped(link, "", local = false))
        assertEquals(expected, readTyped("", link, local = false))
        assertEquals(LinkProblem.Incomplete, problem { readTyped("firstline.example.com", "", local = false) })
        assertEquals(LinkProblem.Incomplete, problem { readTyped("", "pair_a", local = false) })
        assertEquals(LinkProblem.NotHttps, problem { readTyped("http://firstline.example.com", "pair_a", local = false) })
    }

    @Test
    fun `an address in letters that look like others doesn't look like them`() {
        // The і is Cyrillic.
        assertEquals("https://xn--frstline-thh.example.com", origin("https://fіrstline.example.com", local = false))
        assertEquals("https://firstline.example.com", origin("HTTPS://FIRSTLINE.example.com:443", local = false))
        assertNull(origin("https://firstline.example.com\\@evil.example.net", local = false))
        assertEquals("https://a.example.com", originOf("https://a.example.com/ack/b?c", local = false))
        assertNull(originOf("https://a.example.com@b.example.com/ack", local = false))
    }

    @Test
    fun `the first of two parameters counts, and broken ones are missing`() {
        assertEquals("pair_a", readLink("firstline://pair?code=pair_a&code=pair_b&server=https%3A%2F%2Fa.example.com", local = false).code)
        assertEquals(LinkProblem.Incomplete, problem { readLink("firstline://pair?code=pair_a&server=https%3A%2F%2Fa%", local = false) })
    }

    @Test
    fun `hidden characters leave a message`() {
        val read = Message.read("{\"title\":\"a\\u202eb\\u0000\\nc\",\"body\":\"one\\r\\ntwo\\u2066\\u0007\\tthree\"}", local = false)
        assertEquals("ab c", read.title)
        assertEquals("one\ntwo three", read.body)
        assertEquals(Message.unreadable, Message.read("""{"title":"‮ "}""", local = false))
        assertEquals(Message.unreadable, Message.read(null, local = false))
    }

    @Test
    fun `new keys open what's sealed for them, and are never the same`() {
        val keys = Keys.new()
        assertEquals(32, keys.private.unbase64().size)
        assertEquals(65, keys.public.unbase64().size)
        assertEquals(16, keys.auth.unbase64().size)
        assertNotEquals(keys.private, Keys.new().private)
        assertEquals("Keys", keys.toString())
    }

    @Test
    fun `an answer says when to come back`() {
        val busy = Reply(429, """{"error":"too_many","message":"That was too often."}""", 60)
        assertEquals(60L, answer(Request.Test, busy).retryAfterSeconds)
        assertEquals("That was too often.", answer(Request.Test, busy).message)
        // Somewhere in between, a page is still waiting. Only Firstline can say that it isn't.
        assertEquals(Does.Again, answer(Request.Acknowledge, Reply(302, """{"error":"ended","message":"x"}""")).does)
    }
}
