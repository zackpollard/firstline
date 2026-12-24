package firstline.app.pager

import firstline.app.contract.Reply
import java.io.InputStream
import java.net.HttpURLConnection
import java.net.URL
import kotlin.time.Duration
import kotlin.time.Duration.Companion.seconds
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.async
import kotlinx.coroutines.withTimeoutOrNull

/** One request. Null means that nothing came back in time. */
fun interface Http {
    suspend fun send(method: String, url: String, key: String?, body: String?, patience: Duration): Reply?
}

val PATIENCE = 10.seconds

/** What goes over the network. It trusts what the phone trusts, see res/xml/network.xml. */
class RealHttp(private val userAgent: String) : Http {
    // A look-up of a name can't be called off, so a request that took too long is left behind here.
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)

    override suspend fun send(method: String, url: String, key: String?, body: String?, patience: Duration): Reply? {
        val connection = runCatching { URL(url).openConnection() as HttpURLConnection }.getOrNull() ?: return null
        val request = scope.async { runCatching { connection.ask(method, key, body, patience) }.getOrNull() }
        val reply = withTimeoutOrNull(patience) { request.await() }
        if (reply == null) scope.async { connection.disconnect() }
        return reply
    }

    private fun HttpURLConnection.ask(method: String, key: String?, body: String?, patience: Duration): Reply {
        requestMethod = method
        connectTimeout = patience.inWholeMilliseconds.toInt()
        readTimeout = connectTimeout
        // A redirect here is somebody's sign-in page.
        instanceFollowRedirects = false
        useCaches = false
        setRequestProperty("Accept", "application/json")
        setRequestProperty("User-Agent", userAgent)
        // Hours can lie between two requests. A connection that was kept is dead by then, and only says so after ten seconds.
        setRequestProperty("Connection", "close")
        if (key != null) setRequestProperty("Authorization", "Bearer $key")
        if (body != null) {
            doOutput = true
            setRequestProperty("Content-Type", "application/json")
            outputStream.use { it.write(body.toByteArray()) }
        }
        val status = responseCode
        val stream = if (status < 400) inputStream else errorStream
        return Reply(status, stream?.use { it.readAtMost(MOST) }?.decodeToString().orEmpty(), getHeaderField("Retry-After")?.toLongOrNull())
    }

    /** What's longer is cut, so it isn't JSON any more and counts as nothing from Firstline. */
    private fun InputStream.readAtMost(size: Int): ByteArray {
        val bytes = ByteArray(size)
        var read = 0
        while (read < size) {
            val more = read(bytes, read, size - read)
            if (more < 0) break
            read += more
        }
        return bytes.copyOf(read)
    }

    private companion object {
        const val MOST = 64 * 1024
    }
}
