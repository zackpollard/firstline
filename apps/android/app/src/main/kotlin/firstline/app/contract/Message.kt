package firstline.app.contract

import firstline.app.Words
import java.time.OffsetDateTime
import java.time.format.DateTimeParseException
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive

/** What Firstline sends, as docs/apps.md describes it. Whatever is missing or makes no sense is null or has its default. */
@Serializable
data class Message(
    val title: String,
    val body: String = "",
    val url: String? = null,
    val ackUrl: String? = null,
    val arrivedUrl: String? = null,
    /** In milliseconds since 1970, like every time in the app. */
    val sentAt: Long? = null,
    val urgent: Boolean = false,
    val loud: Boolean = true,
    val final: Boolean = false,
) {
    /** The same for a message that a push service brings twice, and for no other one. */
    val id get() = ackUrl ?: arrivedUrl

    companion object {
        /** Something woke the phone. It's better to look once for nothing. */
        val unreadable = Message(Words.NEEDS_YOU, Words.OPEN_TO_SEE)

        /** Reads what was unsealed, or null when it couldn't be. */
        fun read(text: String?, local: Boolean): Message {
            val sent = text?.let(::jsonObject) ?: return unreadable
            val title = line(sent.text("title").orEmpty())
            if (title.isBlank()) return unreadable
            fun link(name: String) = sent.text(name)?.takeIf { originOf(it, local) != null }
            return Message(
                title = title,
                body = lines(sent.text("body").orEmpty()),
                url = link("url"),
                ackUrl = link("ackUrl"),
                arrivedUrl = link("arrivedUrl"),
                sentAt = sent.text("sentAt")?.let(::time),
                urgent = sent.flag("urgent") ?: false,
                loud = sent.flag("loud") ?: true,
                final = sent.flag("final") ?: false,
            )
        }
    }
}

/** The object in a text, or null when it holds something else. */
fun jsonObject(text: String): JsonObject? =
    try {
        Json.parseToJsonElement(text) as? JsonObject
    } catch (_: IllegalArgumentException) {
        null
    }

// A value of the wrong type counts as missing, so nothing is converted.

fun JsonObject.text(name: String): String? = (get(name) as? JsonPrimitive)?.takeIf { it.isString }?.content

fun JsonObject.flag(name: String): Boolean? = get(name).literal()?.let {
    when (it) {
        "true" -> true
        "false" -> false
        else -> null
    }
}

private fun JsonElement?.literal() = (this as? JsonPrimitive)?.takeIf { !it.isString }?.content

private fun time(text: String): Long? =
    try {
        OffsetDateTime.parse(text).toInstant().toEpochMilli()
    } catch (_: DateTimeParseException) {
        null
    } catch (_: ArithmeticException) {
        null // a year that no number of milliseconds can hold
    }

// Alerts can contain anything. Marks that turn the direction of text around could make it say something else.
private val hidden = Regex("[\\p{Cc}\\u061c\\u200e\\u200f\\u202a-\\u202e\\u2066-\\u2069]")

fun line(text: String) = text.replace(Regex("[\\r\\n\\t]+"), " ").replace(hidden, "").trim()

fun lines(text: String) = text.replace("\r\n", "\n").split('\n').joinToString("\n") { it.replace('\t', ' ').replace(hidden, "") }.trim()
