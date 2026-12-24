package firstline.app.contract

import java.io.File
import java.time.Instant
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

/** Reads the examples that the server and the iPhone app are tested with, too. */
class ContractTest {
    private fun examples(file: String): JsonElement = Json.parseToJsonElement(File(System.getProperty("contract"), file).readText())

    private fun JsonArray.each(check: (name: String, example: JsonObject) -> Unit) {
        assertTrue(isNotEmpty())
        forEach { example -> example.jsonObject.let { check(it.text("name")!!, it) } }
    }

    @Test
    fun `pairing links`() = examples("pairing-links.json").jsonArray.each { name, example ->
        val got = runCatching { readLink(example.text("link")!!, local = false) }
        val problem = (got.exceptionOrNull() as LinkException?)?.problem
        val word = mapOf(null to null, LinkProblem.NotFirstline to "not_firstline", LinkProblem.Incomplete to "incomplete", LinkProblem.NotHttps to "not_https")
        assertEquals(name, example.text("error"), word[problem])
        assertEquals(name, example.text("server"), got.getOrNull()?.server)
        assertEquals(name, example.text("code"), got.getOrNull()?.code)
    }

    @Test
    fun messages() = examples("messages.json").jsonArray.each { name, example ->
        val shows = example["shows"]!!.jsonObject
        val expected = Message(
            shows.text("title")!!, shows.text("body")!!, shows.text("url"), shows.text("ackUrl"), shows.text("arrivedUrl"),
            shows.text("sentAt")?.let { Instant.parse(it).toEpochMilli() }, shows.flag("urgent")!!, shows.flag("loud")!!, shows.flag("final")!!,
        )
        assertEquals(name, expected, Message.read(example.text("text"), local = false))
    }

    @Test
    fun `sealed messages`() = examples("sealed.json").jsonArray.each { name, example ->
        val keys = Keys(example.text("private")!!, example.text("public")!!, example.text("auth")!!)
        val got = runCatching { unseal(example.text("sealed")!!.unbase64(), keys).decodeToString() }
        assertEquals(name, example.text("text"), got.getOrNull())
    }

    @Test
    fun answers() {
        val file = examples("answers.json").jsonObject
        val phone = file["phone"]!!.jsonObject.let { Address(it.text("endpoint")!!, it.text("pushKey")!!) }
        val words = Does.entries.associateBy { it.name.replace(Regex("(?<=[a-z])(?=[A-Z])"), "_").lowercase() }
        file["answers"]!!.jsonArray.each { name, example ->
            val (method, path) = example.text("request")!!.split(' ')
            val body = example["body"]?.takeIf { it != JsonNull }?.toString() ?: example.text("text").orEmpty()
            val reply = Reply(example["status"].toString().toInt(), body)
            val does = if (path.endsWith("/arrived")) {
                arrivedAnswer(reply)
            } else {
                answer(Request.entries.single { it.method == method && it.path == path.takeIf { p -> p.startsWith("/device") }.orEmpty() }, reply, phone).does
            }
            assertEquals(name, words[example.text("does")], does)
        }
    }

    @Test
    fun `no reply at all is never the end of anything`() {
        Request.entries.forEach { assertEquals(Does.Again, answer(it, null).does) }
        assertEquals(Does.Again, arrivedAnswer(null))
    }
}
