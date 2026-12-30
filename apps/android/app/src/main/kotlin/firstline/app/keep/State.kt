package firstline.app.keep

import firstline.app.contract.Address
import firstline.app.contract.Keys
import firstline.app.contract.Message
import firstline.app.contract.hash
import kotlin.time.Duration.Companion.days
import kotlin.time.Duration.Companion.minutes
import kotlinx.serialization.Serializable
import kotlinx.serialization.Transient

/** Everything the app remembers. Times are in milliseconds since 1970. */
@Serializable
data class State(
    /** The number of the next page. Notifications and background work go by it. */
    val next: Int = 1,
    val servers: List<Server> = emptyList(),
    /** Pairings that another one took the place of, and that the server still has to be told to remove. */
    val leaving: List<Server> = emptyList(),
    val registrations: List<Registration> = emptyList(),
    /** What arrived, newest first. A page that comes after a newer one about the same incident is behind that one. */
    val pages: List<Page> = emptyList(),
    /** The UnifiedPush app that somebody chose to bring pages. Null means whatever is there. */
    val pushApp: String? = null,
    /** Warnings about the phone's settings that somebody put aside, until the setting changes. */
    val putAside: Set<String> = emptySet(),
    /** Warnings that a notification has told about already. */
    val warned: Set<String> = emptySet(),
    /** The file couldn't be opened, so all pairings are gone. */
    val lost: Boolean = false,
) {
    fun server(id: String) = servers.find { it.id == id }
    fun registration(instance: String?) = registrations.find { it.instance == instance }
    fun page(number: Int) = pages.find { it.number == number }

    fun changeServer(id: String, change: (Server) -> Server) = copy(servers = servers.map { if (it.id == id) change(it) else it })
    fun changeRegistration(instance: String, change: (Registration) -> Registration) =
        copy(registrations = registrations.map { if (it.instance == instance) change(it) else it })
    fun changePage(number: Int, change: (Page) -> Page) = copy(pages = pages.map { if (it.number == number) change(it) else it })

    /** The address that Firstline has to have for this phone, and the key it was made with. */
    fun mine(server: Server) = registration(server.instance)?.let { r -> r.endpoint?.let { Address(it, r.pushKey) } }

    /** Puts a page where it belongs, and ends the sound of those that it takes the place of. */
    fun add(page: Page): List<Page> {
        // A push service can bring two pages in the wrong order.
        val newer = pages.indexOfLast { it.tag == page.tag && it.sentAt > page.sentAt } + 1
        if (newer > 0) return pages.take(newer) + page + pages.drop(newer)
        return listOf(page) + pages.map { if (it.tag == page.tag) it.copy(soundsUntil = null) else it }
    }

    /** Of several pages about the same incident, the newest one has the place on the screen. */
    fun isNewest(page: Page) = pages.find { it.tag == page.tag }?.number == page.number

    /** Of several pages about the same incident, only the newest one that waits needs an answer. */
    fun asks(page: Page, now: Long) = pages.find { it.tag == page.tag && it.waits(now) } == page

    /** Nothing brings this server's pages here just now. */
    fun isDeaf(server: Server) = registration(server.instance).let { it?.endpoint == null || it.offline }
}

/** A Firstline that this phone is paired with. */
@Serializable
data class Server(
    val id: String,
    /** `https://`, a host and maybe a port. */
    val address: String,
    /** What this phone shows to the server. It's good for this phone's own channel and nothing else. */
    val key: String,
    /** Its public key, which a push address is made with. */
    val pushKey: String,
    /** The registration that pages come through. */
    val instance: String,
    /** The one that takes its place as soon as it has an address and the server knows it. */
    val coming: String? = null,
    /** The push address and the app's version that the server knows. */
    val told: String? = null,
    val toldVersion: String = "",
    val name: String = "",
    val owner: String = "",
    val enabled: Boolean = true,
    val urgentOnly: Boolean = false,
    /** What the server said when it refused something while nobody was looking. */
    val note: String? = null,
    /** When it last answered, was last asked, and is to be asked again. */
    val heardAt: Long = 0,
    val askedAt: Long = 0,
    val nextAt: Long = 0,
    /** How often in a row it didn't answer. */
    val misses: Int = 0,
    val renewedAt: Long = 0,
) {
    override fun toString() = "Server $id"
}

/** One push address, or the wish for one. The UnifiedPush library knows it by its instance. */
@Serializable
data class Registration(
    val instance: String,
    /** The ID of the server that it's for, which it gets when pairing starts, and its address. */
    val server: String,
    val address: String,
    /** The server's public key. Nobody else can send to the address. */
    val pushKey: String,
    val keys: Keys,
    val endpoint: String? = null,
    val askedAt: Long,
    /** Why there's no address, in the word of the UnifiedPush library. */
    val failed: String? = null,
    /** The app that brings the messages has no connection just now. */
    val offline: Boolean = false,
    /** When to give the address back, because another one has taken its place. */
    val dropAt: Long? = null,
)

/** A message that arrived. Most are pages, and some are tests and other words. */
@Serializable
data class Page(
    val number: Int,
    /** The ID of its server. Null when no paired server's keys opened it. */
    val server: String?,
    val message: Message,
    val arrivedAt: Long,
    val shown: Boolean = false,
    /** It's still on the screen, as far as the app was told. */
    val there: Boolean = false,
    /** Nothing is left to say about its arrival. */
    val reported: Boolean = false,
    /** While it's loud and nobody has touched it. */
    val soundsUntil: Long? = null,
    /** When somebody pressed “Acknowledge”, for as long as Firstline hasn't answered. */
    val pressedAt: Long? = null,
    val outcome: Outcome? = null,
) {
    /** What it shares with other messages about the same incident, wherever on its page they lead. They take each other's place on the screen. Android writes it to a log, so it says nothing. */
    @Transient
    val tag = hash("$server ${message.url?.substringBefore('#') ?: number}")
    val sentAt get() = message.sentAt ?: arrivedAt
    val over get() = outcome?.kind == Outcome.Kind.Acknowledged || outcome?.kind == Outcome.Kind.Ended

    /** There's something left to do for it. */
    val unfinished get() = soundsUntil != null || pressedAt != null || !shown || !reported

    /** Whether it makes sense to offer “Acknowledge”. */
    fun waits(now: Long) = message.ackUrl != null && !over && now - arrivedAt < 1.days.inWholeMilliseconds
}

@Serializable
data class Outcome(val kind: Kind, val text: String? = null) {
    enum class Kind {
        /** By whom, if the server said so. */
        Acknowledged,

        /** The incident is resolved, or a newer page replaced this one. */
        Ended,

        /** The server said no, and why. */
        Refused,

        /** Nobody could be reached for ten minutes. */
        GaveUp,
    }
}

private const val MOST = 100

/** The last 100 messages of the last 30 days, and older ones for as long as they sound or are being acknowledged. */
fun List<Page>.kept(now: Long) = filter { now - it.arrivedAt < 30.days.inWholeMilliseconds }
    .filterIndexed { i, page -> i < MOST || page.pressedAt != null || page.soundsUntil != null }

/** When the phone has to wake up for a page if nothing else has dealt with it by then. */
fun Page.deadline(): Long? = listOfNotNull(soundsUntil, pressedAt?.plus(PRESS_PATIENCE)).minOrNull()

val PRESS_PATIENCE = 10.minutes.inWholeMilliseconds
