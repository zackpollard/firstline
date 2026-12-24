package firstline.app.contract

import java.security.MessageDigest

/** What came back over the network, whoever it's from. */
data class Reply(val status: Int, val text: String, val retryAfterSeconds: Long? = null)

/** What to do with a reply. The words are those of docs/apps.md. */
enum class Does { GoOn, Renew, Off, Unpaired, Again, Show, Acknowledged, Waiting, Ended, Stop }

/** Everything that the app reads from a reply. Texts are ready to show. */
data class Answer(
    val does: Does,
    /** The state of the channel, when the reply has it. */
    val channel: ChannelState? = null,
    val pushKey: String? = null,
    /** From pairing. It's what the phone shows to the server from then on. */
    val key: String? = null,
    /** Who acknowledged. */
    val by: String? = null,
    /** The server's sentence for the person. */
    val message: String? = null,
    /** Its word for the app. */
    val error: String? = null,
    val retryAfterSeconds: Long? = null,
)

data class ChannelState(
    val name: String,
    val owner: String,
    val pushKey: String,
    val endpointHash: String,
    val enabled: Boolean,
    val urgentOnly: Boolean,
    val problem: String,
)

enum class Request(val method: String, val path: String) {
    Server("GET", "/device/server"),
    Pair("POST", "/device/pair"),
    Channel("GET", "/device/channel"),
    Tell("PUT", "/device/channel"),
    Unpair("DELETE", "/device/channel"),
    Test("POST", "/device/test"),
    Ask("GET", ""),
    Acknowledge("POST", ""),
}

/** The push address that this phone gave the server, and the server's key that it was made with. */
data class Address(val endpoint: String, val pushKey: String)

/** Decides by the table in docs/apps.md, from top to bottom. */
fun answer(request: Request, reply: Reply?, mine: Address? = null): Answer {
    val said = reply?.takeIf { it.status in 200..299 || it.status in 400..599 }?.let { jsonObject(it.text) } ?: return Answer(Does.Again)
    if (reply.status in 200..299) {
        val pushKey = said.text("pushKey")
        return when (request) {
            Request.Unpair -> Answer(Does.GoOn)
            Request.Server -> if (pushKey.isNullOrEmpty()) Answer(Does.Again) else Answer(Does.GoOn, pushKey = pushKey)
            Request.Ask, Request.Acknowledge -> when (said.text("status")) {
                null -> Answer(Does.Again)
                "acknowledged" -> Answer(Does.Acknowledged, by = said.text("by")?.let(::line)?.ifEmpty { null })
                else -> Answer(Does.Waiting)
            }
            else -> {
                val hash = said.text("endpointHash")
                val enabled = said.flag("enabled")
                val key = said.text("key")
                if (pushKey.isNullOrEmpty() || hash == null || enabled == null || request == Request.Pair && key.isNullOrEmpty()) return Answer(Does.Again)
                val state = ChannelState(
                    line(said.text("name").orEmpty()), line(said.text("owner").orEmpty()), pushKey, hash, enabled,
                    said.flag("urgentOnly") ?: false, line(said.text("problem").orEmpty()),
                )
                Answer(judge(state, mine), channel = state, pushKey = pushKey, key = key)
            }
        }
    }
    val error = said.text("error")
    val message = said.text("message")
    // Something in between speaks JSON too. What it says is nothing about the page or the pairing.
    if (error.isNullOrEmpty() || message == null) return Answer(Does.Again)
    val does = when {
        error == "unpaired" -> Does.Unpaired
        error == "ended" -> Does.Ended
        error == "push" -> Does.Show
        reply.status == 429 || reply.status >= 500 || reply.status == 409 && request != Request.Unpair -> Does.Again
        else -> Does.Show
    }
    return Answer(does, message = lines(message), error = error, retryAfterSeconds = reply.retryAfterSeconds)
}

private fun judge(state: ChannelState, mine: Address?) = when {
    state.problem.isNotEmpty() || mine != null && (state.pushKey != mine.pushKey || state.endpointHash != hash(mine.endpoint)) -> Does.Renew
    !state.enabled -> Does.Off
    else -> Does.GoOn
}

fun hash(text: String) = MessageDigest.getInstance("SHA-256").digest(text.toByteArray()).joinToString("") { "%02x".format(it) }

/** The table for "it arrived". An error there is plain text. */
fun arrivedAnswer(reply: Reply?): Does = when {
    reply?.status == 204 -> Does.GoOn
    reply != null && reply.status in 400..499 && reply.status != 429 -> Does.Stop
    else -> Does.Again
}
