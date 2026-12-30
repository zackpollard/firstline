package firstline.app.pager

import firstline.app.Words
import firstline.app.contract.Address
import firstline.app.contract.Answer
import firstline.app.contract.ChannelState
import firstline.app.contract.Does
import firstline.app.contract.Keys
import firstline.app.contract.Link
import firstline.app.contract.Request
import firstline.app.contract.answer
import firstline.app.contract.hostOf
import firstline.app.keep.Registration
import firstline.app.keep.Server
import firstline.app.keep.State
import firstline.app.keep.Store
import java.util.UUID
import kotlin.time.Duration
import kotlin.time.Duration.Companion.days
import kotlin.time.Duration.Companion.hours
import kotlin.time.Duration.Companion.minutes
import kotlin.time.Duration.Companion.seconds
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.flow.map
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withTimeoutOrNull
import kotlinx.serialization.json.JsonObjectBuilder
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlinx.serialization.json.putJsonObject

/** Something didn't work, and [message] says what, ready to show. */
class Trouble(
    override val message: String,
    /** The code is used up, so it takes a new one. */
    val code: Boolean = false,
    /** Nobody answered, so nobody knows. */
    val unreachable: Boolean = false,
) : Exception(message)

/** Pairs this phone with servers, keeps its push addresses in order and lets go of servers again. */
class Servers(
    private val store: Store,
    private val http: Http,
    private val phone: Phone,
    private val scope: CoroutineScope,
    private val now: () -> Long,
) {
    // One at a time, so that no two of them change a server's address.
    private val turn = Mutex()

    /** Pairs this phone. Returns the server's ID. */
    suspend fun pair(link: Link, name: String): String = turn.withLock {
        val about = patiently { call(Request.Server, link.server) }
        val pushKey = about.pushKey ?: throw nobody(about)
        // A code that was used up without an answer leaves an address here. Firstline knows it again, and makes no second channel.
        val waiting = store.now.registrations.find { it.address == link.server && it.pushKey == pushKey && store.now.isSpare(it) }
        val registration = addressFor(waiting?.takeIf { it.endpoint != null } ?: wish(UUID.randomUUID().toString(), link.server, pushKey))
        // Firstline would count on a phone that forgets the pairing with its next restart.
        if (!store.save()) throw Trouble("This phone can't save the pairing. If its storage is full, make some room. Then try again.")
        val answer = patiently {
            call(Request.Pair, link.server, mine = Address(registration.endpoint!!, pushKey)) {
                put("code", link.code)
                put("name", name)
                describe()
                subscription(registration)
            }
        }
        val state = answer.channel
        val key = answer.key
        if (state == null || key == null) throw if (answer.error == "code") Trouble(answer.message!!, code = true) else nobody(answer)
        store.update { was ->
            val server = Server(registration.server, link.server, key, pushKey, registration.instance, told = registration.endpoint, toldVersion = phone.version)
            was.copy(
                // Another pairing with the same Firstline can be another person's, and this phone would get both people's pages.
                servers = was.servers.filter { it.address != link.server } + server.with(state, now()),
                leaving = was.leaving + was.servers.filter { it.address == link.server },
                lost = false,
            )
        }
        leaveOld()
        plan()
        registration.server
    }

    /** Asks for a test page. It's there when it's there. */
    suspend fun test(id: String) {
        val server = store.now.server(id) ?: return
        val answer = patiently { call(Request.Test, server) }
        if (answer.does == Does.Unpaired) return forget(id, tell = true)
        answer.channel?.let { state -> store.update { it.changeServer(id) { old -> old.with(state, now()) } } }
        // The next test should find an address that works.
        if (answer.does == Does.Renew || answer.error == "push") tellSoon(id)
        if (answer.channel == null) throw nobody(answer)
    }

    /** Removes this phone from a server, or fails and says why. */
    suspend fun unpair(id: String): Unit = turn.withLock {
        val server = store.now.server(id) ?: return
        val answer = patiently { call(Request.Unpair, server) }
        when (answer.does) {
            Does.GoOn, Does.Unpaired -> forget(id, tell = false, gone = true)
            else -> throw nobody(answer)
        }
    }

    /**
     * Lets go of a server whatever it says. Its push address goes back, so Firstline finds out with the next message.
     * Unless this phone is [gone] there already, Firstline hears it every day until it answers.
     */
    fun forget(id: String, tell: Boolean, gone: Boolean = tell) {
        val server = store.now.server(id) ?: return
        letGo(id)
        if (!gone) store.update { it.copy(leaving = it.leaving + server.copy(coming = null)) }
        if (tell) {
            phone.show(Notice("unpaired $id", null, Words.UNPAIRED_TITLE, Words.unpaired(hostOf(server.address)), at = now(), sound = Notice.Sound.Once, loud = false))
        }
        plan()
    }

    /** Leaves nothing of a server on this phone. */
    private fun letGo(id: String) {
        val tags = store.now.pages.filter { it.server == id }.map { it.tag }.toSet()
        val addresses = store.now.registrations.filter { it.server == id }
        store.update { state -> state.copy(servers = state.servers.filter { it.id != id }, pages = state.pages.filter { it.server != id }) }
        addresses.forEach { giveBack(it.instance) }
        (tags + OVER).forEach(phone::remove)
    }

    /** Looks after every server that's due. [opened] is for when somebody opens the app. */
    suspend fun lookAfter(opened: Boolean = false): Unit = turn.withLock {
        store.recover()
        val at = now()
        for (r in store.now.registrations) {
            val over = r.dropAt?.let { it <= at } ?: (store.now.isSpare(r) && at - r.askedAt > 1.days.inWholeMilliseconds)
            // Google drops an address that nothing used for 270 days.
            if (over) giveBack(r.instance) else if (r.endpoint != null && r.dropAt == null && at - r.askedAt > 30.days.inWholeMilliseconds) wish(r)
        }
        for (server in store.now.servers) {
            // Whoever has just made room for messages again wants to see that they come.
            val look = opened && (at - server.askedAt >= 15.minutes.inWholeMilliseconds || store.now.isDeaf(server))
            if (server.nextAt <= at || server.toldVersion != phone.version || look) check(server.id)
        }
        leaveOld()
        plan()
    }

    /** The UnifiedPush library brought a push address. */
    fun gotAddress(instance: String, endpoint: String) {
        val registration = store.now.registration(instance) ?: return
        store.update { state -> state.changeRegistration(instance) { it.copy(endpoint = endpoint, failed = null, offline = false) } }
        val server = store.now.server(registration.server) ?: return
        if (registration.endpoint != endpoint && instance == (server.coming ?: server.instance)) tellSoon(server.id)
    }

    fun gotNoAddress(instance: String, why: String) {
        store.update { state -> state.changeRegistration(instance) { it.copy(failed = why) } }
    }

    fun offline(instance: String) {
        store.update { state -> state.changeRegistration(instance) { it.copy(offline = true) } }
    }

    /** An address is gone, for example because somebody removed the app that brought the messages. */
    fun lostAddress(instance: String) {
        val owner = store.now.servers.find { it.instance == instance || it.coming == instance }
        store.update { state ->
            state.copy(
                registrations = state.registrations.filter { it.instance != instance },
                // Nothing will come of this one, so the next check has to begin again.
                servers = state.servers.map { if (it.coming == instance) it.copy(coming = null) else it },
            )
        }
        if (owner != null) tellSoon(owner.id)
    }

    /** Has pages brought by another app on this phone. If that one can't, they go on coming the way they did. */
    suspend fun use(pushApp: String?): Unit = turn.withLock {
        val before = store.now.pushApp
        try {
            switch(pushApp)
        } catch (trouble: Trouble) {
            if (!trouble.unreachable && before != pushApp) back(before)
            throw trouble
        } finally {
            // Without an address no page comes, so this can't wait for the next daily check.
            store.update { state -> state.copy(servers = state.servers.map { if (state.isDeaf(it) && it.misses == 0) it.missed(now()) else it }) }
            plan()
        }
    }

    private suspend fun back(pushApp: String?) =
        try {
            switch(pushApp)
        } catch (_: Trouble) {
            // The first one is what somebody wants to hear about. The servers are looked after again soon.
        }

    private suspend fun switch(pushApp: String?) {
        // The library works with one app at a time, so the old addresses can't stay for an hour here.
        store.now.registrations.forEach { giveBack(it.instance) }
        store.update { state -> state.copy(pushApp = pushApp, servers = state.servers.map { it.copy(coming = null) }) }
        val silent = store.now.servers.filter { server ->
            renew(server, server.pushKey)
            addressFor(store.now.registration(store.now.server(server.id)?.coming) ?: return@filter false)
            store.now.server(server.id)?.let { tell(it).does } == Does.Again
        }
        if (silent.isEmpty()) return
        val names = silent.joinToString(" and ") { hostOf(it.address) }
        throw Trouble(if (silent.size == 1) "$names doesn't answer, so it doesn't know this phone's new address yet." else "$names don't answer, so they don't know this phone's new address yet.", unreachable = true)
    }

    /** A message from this server had links to another address. If Firstline is there, it has moved. */
    suspend fun moved(id: String, origin: String): Unit = turn.withLock {
        val server = store.now.server(id) ?: return
        val answer = call(Request.Channel, server.copy(address = origin))
        if (answer.channel == null) return
        store.update { state -> state.changeServer(id) { it.copy(address = origin).with(answer.channel, now()) } }
        if (answer.does == Does.Renew) tellSoon(id)
    }

    private fun tellSoon(id: String) {
        store.update { state -> state.changeServer(id) { it.copy(nextAt = 0) } }
        // Whoever has the turn waits for this address and tells the server itself.
        if (!turn.isLocked) scope.launch { lookAfter() } else plan()
    }

    private suspend fun check(id: String) {
        var server = store.now.server(id) ?: return
        val misses = server.misses
        if (store.now.registration(server.instance) == null && server.coming == null) {
            renew(server, server.pushKey)
            server = store.now.server(id) ?: return
        }
        server.coming?.let { store.now.registration(it) }?.takeIf { it.endpoint == null }?.let { wish(it) }
        server.coming?.let { withTimeoutOrNull(ADDRESS) { settled(it) } }

        val fresh = store.now.registration(server.coming)?.endpoint ?: store.now.registration(server.instance)?.endpoint
        val answer = if (fresh != null && (fresh != server.told || server.toldVersion != phone.version)) tell(server) else ask(server)
        val state = answer.channel ?: return
        server = store.now.server(id) ?: return
        if (answer.does != Does.Renew || now() - server.renewedAt < 1.hours.inWholeMilliseconds) return missing(server, misses)
        store.update { was -> was.changeServer(id) { it.copy(renewedAt = now()) } }
        val mine = store.now.mine(server)
        if (mine != null && state.problem.isEmpty() && state.pushKey == mine.pushKey) {
            tell(server) // Firstline has another address than this one, which is fine.
            return
        }
        renew(server, state.pushKey)
        server = store.now.server(id) ?: return
        withTimeoutOrNull(ADDRESS) { settled(server.coming!!) }
        if (store.now.registration(server.coming)?.endpoint != null) tell(server) else missing(server, misses)
    }

    /** Comes back soon if the server is fine but a new address didn't come, and later after each time. */
    private fun missing(server: Server, misses: Int) {
        if (server.coming == null) return
        store.update { state -> state.changeServer(server.id) { it.copy(misses = misses).missed(now()) } }
    }

    private fun Server.missed(at: Long, wait: Duration = WAITS.getOrNull(misses) ?: DAY) =
        copy(askedAt = at, misses = misses + 1, nextAt = at + wait.inWholeMilliseconds)

    /** Starts on a new address. The old one stays until the server knows the new one. */
    private fun renew(server: Server, pushKey: String) {
        server.coming?.let(::giveBack)
        val coming = wish(server.id, server.address, pushKey)
        store.update { state -> state.changeServer(server.id) { it.copy(coming = coming.instance) } }
    }

    private suspend fun ask(server: Server) = call(Request.Channel, server).also { heard(server.id, it) }

    /** Tells the server this phone's newest address and the app's version. */
    private suspend fun tell(server: Server): Answer {
        val registration = store.now.registration(server.coming)?.takeIf { it.endpoint != null } ?: store.now.registration(server.instance)
        val endpoint = registration?.endpoint ?: return ask(server)
        val answer = call(Request.Tell, server.address, server.key, Address(endpoint, registration.pushKey)) {
            describe()
            subscription(registration)
        }
        if (answer.channel != null) {
            store.update { state ->
                val fresh = state.changeServer(server.id) {
                    it.copy(instance = registration.instance, coming = it.coming.takeIf { c -> c != registration.instance }, told = endpoint, toldVersion = phone.version)
                }
                // A message can be on its way to the old address for another hour.
                if (registration.instance == server.instance) fresh
                else fresh.changeRegistration(server.instance) { it.copy(dropAt = now() + 1.hours.inWholeMilliseconds) }
            }
        }
        heard(server.id, answer)
        return answer
    }

    /** Writes down what a server said, and when to ask it again. */
    private fun heard(id: String, answer: Answer) {
        if (answer.does == Does.Unpaired) return forget(id, tell = true)
        val at = now()
        store.update { state ->
            state.changeServer(id) { server ->
                when {
                    answer.channel != null -> server.with(answer.channel, at)
                    answer.does == Does.Again -> answer.retryAfterSeconds?.let { server.missed(at, it.seconds) } ?: server.missed(at)
                    else -> server.copy(askedAt = at, heardAt = at, note = answer.message, nextAt = at + DAY.inWholeMilliseconds)
                }
            }
        }
    }

    /** Removes the channels that another pairing took the place of. One with a page that still waits stays for another day. */
    private suspend fun leaveOld() {
        // If the new pairing isn't in the file, the old one is all that a restart would leave.
        if (!store.save()) return
        for (server in store.now.leaving.filter { it.nextAt <= now() || it.misses == 0 }) {
            val answer = call(Request.Unpair, server)
            val gone = answer.does == Does.GoOn || answer.does == Does.Unpaired
            store.update { state ->
                val later = server.copy(misses = server.misses + 1, nextAt = now() + DAY.inWholeMilliseconds)
                state.copy(leaving = state.leaving.mapNotNull { if (it.id != server.id) it else later.takeUnless { gone } })
            }
            if (gone) letGo(server.id)
        }
    }

    private fun plan() {
        val state = store.now
        val retries = state.servers.filter { it.misses > 0 || it.nextAt == 0L }.map { it.nextAt }
        phone.lookAfterServersAt((retries + state.registrations.mapNotNull { it.dropAt }).minOrNull())
    }

    private fun wish(server: String, address: String, pushKey: String): Registration {
        val made = Registration(UUID.randomUUID().toString(), server, address, pushKey, Keys.new(), askedAt = now())
        store.update { it.copy(registrations = it.registrations + made) }
        ask(made)
        return made
    }

    /** Asks again for one that was asked for before. */
    private fun wish(old: Registration) {
        store.update { state -> state.changeRegistration(old.instance) { it.copy(askedAt = now(), failed = null) } }
        ask(old)
    }

    private fun ask(registration: Registration) {
        if (!phone.register(registration.instance, registration.pushKey)) gotNoAddress(registration.instance, NOTHING_THERE)
    }

    private fun giveBack(instance: String) {
        phone.unregister(instance)
        store.update { state -> state.copy(registrations = state.registrations.filter { it.instance != instance }) }
    }

    /** Waits for the address of a registration while somebody looks on, and says what's wrong when none comes. */
    private suspend fun addressFor(registration: Registration): Registration {
        var last: Registration? = registration
        for (wait in listOf(2, 5, 0)) {
            last = withTimeoutOrNull(ADDRESS) { settled(registration.instance) } ?: break
            if (last.endpoint != null) return last
            if (last.failed != "NETWORK" && last.failed != "INTERNAL_ERROR" || wait == 0) break
            delay(wait.seconds)
            wish(last)
        }
        throw Trouble(
            when (last?.failed) {
                NOTHING_THERE -> "This phone has neither Google Play services nor another app that brings messages. Install one that supports UnifiedPush, such as ntfy, then try again."
                "ACTION_REQUIRED" -> "The app that brings messages to this phone needs something from you first. Open it, then try again."
                else -> "This phone got no address for its pages. Check that it's online, and that the app which brings them is running. Then try again."
            },
        )
    }

    /** The registration once it has an address or can't get one. Null when it's gone. */
    private suspend fun settled(instance: String): Registration? =
        store.state.map { it.registration(instance) }.first { it == null || it.endpoint != null || it.failed != null }

    /** For while somebody looks on. */
    private suspend fun patiently(ask: suspend () -> Answer): Answer {
        for (wait in listOf(2, 5)) {
            ask().let { if (it.does != Does.Again) return it }
            delay(wait.seconds)
        }
        return ask()
    }

    private suspend fun call(request: Request, server: Server) = call(request, server.address, server.key, store.now.mine(server))

    private suspend fun call(request: Request, address: String, key: String? = null, mine: Address? = null, body: (JsonObjectBuilder.() -> Unit)? = null): Answer {
        val patience = if (request == Request.Test) PATIENCE * 2 else PATIENCE
        return answer(request, http.send(request.method, address + request.path, key, body?.let { buildJsonObject(it).toString() }, patience), mine)
    }

    private fun JsonObjectBuilder.describe() {
        put("v", 1)
        put("platform", "android")
        put("version", phone.version)
    }

    private fun JsonObjectBuilder.subscription(registration: Registration) = putJsonObject("subscription") {
        put("endpoint", registration.endpoint)
        putJsonObject("keys") {
            put("p256dh", registration.keys.public)
            put("auth", registration.keys.auth)
        }
    }

    private fun Server.with(state: ChannelState, at: Long) = copy(
        pushKey = state.pushKey, name = state.name, owner = state.owner, enabled = state.enabled, urgentOnly = state.urgentOnly,
        note = null, heardAt = at, askedAt = at, nextAt = at + DAY.inWholeMilliseconds, misses = 0,
    )

    /** No server has this one, and none is going to give it back. It's left over from a pairing that didn't work out. */
    private fun State.isSpare(r: Registration) = r.dropAt == null && (servers + leaving).none { it.id == r.server }

    private fun nobody(answer: Answer) = Trouble(answer.message ?: Words.NO_ANSWER, unreachable = answer.message == null)

    private companion object {
        const val NOTHING_THERE = "NOTHING_THERE"
        val ADDRESS = 30.seconds
        val WAITS = listOf(1.minutes, 5.minutes, 15.minutes, 60.minutes)

        // The daily job comes a little earlier or later each day.
        val DAY = 20.hours
    }
}
