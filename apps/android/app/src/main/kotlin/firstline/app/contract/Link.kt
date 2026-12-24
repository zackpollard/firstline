package firstline.app.contract

import java.net.IDN
import java.net.URLDecoder

/** A code from the console, which says where Firstline is and pairs this phone once. */
data class Link(val server: String, val code: String)

/** Why something isn't a code to pair with. */
enum class LinkProblem(val says: String) {
    NotFirstline("This isn't a code from Firstline."),
    Incomplete("This code isn't complete. Show a new one in Firstline."),
    NotHttps("Firstline has to be reachable over HTTPS."),
}

class LinkException(val problem: LinkProblem) : Exception(problem.says)

private val pairing = Regex("""firstline://pair/?(?:\?([^#]*))?(?:#.*)?""", RegexOption.IGNORE_CASE)

/** Reads what a QR code or a link says. A debug build also takes a server on the developer's own computer. */
fun readLink(text: String, local: Boolean): Link {
    val match = pairing.matchEntire(text.trim()) ?: throw LinkException(LinkProblem.NotFirstline)
    val said = mutableMapOf<String, String>()
    for (pair in match.groupValues[1].split('&')) {
        val name = decoded(pair.substringBefore('=')) ?: continue
        said.putIfAbsent(name, decoded(pair.substringAfter('=', "")).orEmpty())
    }
    return link(said["server"].orEmpty(), said["code"].orEmpty(), local)
}

/** The same, from two fields that somebody typed into. A whole link in one of them is fine too. */
fun readTyped(address: String, code: String, local: Boolean): Link {
    listOf(address, code).firstOrNull { it.trim().startsWith("firstline:", ignoreCase = true) }?.let { return readLink(it, local) }
    val typed = address.trim()
    return link(if ("://" in typed || typed.isEmpty()) typed else "https://$typed", code.trim(), local)
}

private fun link(server: String, code: String, local: Boolean): Link {
    if (server.isEmpty() || code.isEmpty()) throw LinkException(LinkProblem.Incomplete)
    return Link(origin(server.removeSuffix("/"), local) ?: throw LinkException(LinkProblem.NotHttps), code)
}

private fun decoded(text: String) = runCatching { URLDecoder.decode(text, "UTF-8") }.getOrNull()

private val address = Regex("""(https?)://(\[[0-9a-f:.]+]|[^\s/?#@:%\\\[\]]+)(?::(\d{1,5}))?""", RegexOption.IGNORE_CASE)

/**
 * The address of a server in the form in which it's saved, shown and compared, or null when it's more
 * than that or not encrypted. Letters of other alphabets become `xn--…`, so that no address can look
 * like another one.
 */
fun origin(text: String, local: Boolean): String? {
    val (scheme, host, port) = address.matchEntire(text)?.destructured ?: return null
    val name = if (host.startsWith("[")) host else runCatching { IDN.toASCII(host) }.getOrNull() ?: return null
    val clean = name.lowercase()
    if (!scheme.equals("https", ignoreCase = true) && !(local && clean == "localhost")) return null
    val usual = if (scheme.equals("https", ignoreCase = true)) "443" else "80"
    return "${scheme.lowercase()}://$clean" + if (port.isEmpty() || port == usual) "" else ":$port"
}

/** Where a link in a message leads, to compare it with the server's address. */
fun originOf(link: String, local: Boolean): String? = Regex("""^https?://[^/?#]+""", RegexOption.IGNORE_CASE).find(link)?.let { origin(it.value, local) }

/** What people see of an address. */
fun hostOf(server: String) = server.substringAfter("://")
