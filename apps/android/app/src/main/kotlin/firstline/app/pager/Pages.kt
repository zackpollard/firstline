package firstline.app.pager

import firstline.app.contract.Answer
import firstline.app.contract.Does
import firstline.app.contract.Message
import firstline.app.contract.Request
import firstline.app.contract.answer
import firstline.app.contract.arrivedAnswer
import firstline.app.contract.originOf
import firstline.app.keep.Outcome
import firstline.app.keep.PRESS_PATIENCE
import firstline.app.keep.Page
import firstline.app.keep.State
import firstline.app.keep.Store
import firstline.app.keep.deadline
import firstline.app.keep.kept
import kotlin.time.Duration
import kotlin.time.Duration.Companion.milliseconds
import kotlin.time.Duration.Companion.minutes
import kotlin.time.Duration.Companion.seconds
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.async
import kotlinx.coroutines.awaitAll
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import kotlinx.coroutines.withTimeoutOrNull

/**
 * Shows what arrives, says that it arrived, stops the sound and acknowledges.
 *
 * The system can stop the app between any two lines. So what's still to do is in the store before it's
 * done, each piece of work looks there for what's left, and starting it twice does no harm.
 */
class Pages(
    private val store: Store,
    private val http: Http,
    private val phone: Phone,
    private val scope: CoroutineScope,
    private val now: () -> Long,
    /** Also takes links to a server on the developer's own computer. */
    private val local: Boolean,
) {
    /** A message came from another address than the server had until now. */
    var onOtherOrigin: (server: String, origin: String) -> Unit = { _, _ -> }

    private val running = mutableMapOf<String, Job>()

    /** Takes what a push brought. [text] is null when it couldn't be unsealed. Returns once it's on the screen, or in the list behind a newer one. */
    suspend fun arrived(instance: String, text: String?) {
        val message = Message.read(text, local)
        val at = now()
        var number: Int? = null
        store.update { state ->
            val twin = message.id?.let { id -> state.pages.find { it.message.id == id } }
            if (twin != null) {
                number = twin.number.takeUnless { twin.shown }
                state
            } else {
                val page = Page(state.next, state.registration(instance)?.server, message, at)
                number = page.number
                state.copy(next = state.next + 1, pages = state.add(page))
            }
        }
        tidy()
        number?.let { show(it).join() }
        val origin = message.arrivedUrl?.let { originOf(it, local) } ?: return
        val server = store.now.registration(instance)?.server?.let(store.now::server) ?: return
        if (origin != server.address) onOtherOrigin(server.id, origin)
    }

    private suspend fun present(number: Int) {
        val page = store.now.page(number) ?: return
        val sentAt = page.message.sentAt
        if (store.now.isNewest(page) && page.message.ackUrl != null && sentAt != null && now() - sentAt > OLD.inWholeMilliseconds) {
            // It may be long over. Nobody should be woken for that.
            ask(page, 5.seconds).outcome()?.takeIf { it.kind == Outcome.Kind.Acknowledged || it.kind == Outcome.Kind.Ended }?.let { outcome ->
                store.update { state -> state.changePage(number) { it.copy(outcome = outcome) } }
            }
        }
        val there = hear(number)
        store.update { state ->
            val seen = phone.canShow(page.message.loud)
            state.changePage(number) { it.copy(shown = true, there = there, reported = !seen || it.message.arrivedUrl == null) }
        }
        phone.work(number)
        follow(number)
        // Others on the screen may be long over by now, and would only be in the way of this one.
        once("others") { look { it.there && it.number != number } }
    }

    /** Shows a page as it is now, and lets it be heard. False when a newer one about the same incident is there, which says all that this one could. */
    private fun hear(number: Int): Boolean {
        val page = store.now.page(number)?.takeIf(store.now::isNewest) ?: return false
        // Android puts several messages together and then hides their buttons. What nobody has to answer is in the list too.
        phone.remove(OVER)
        if (!page.message.final) store.now.pages.filter { it.there && it.message.final }.forEach { opened(it.number) }
        val notice = put(page, fresh = !page.over) ?: return false
        if (notice.sound == Notice.Sound.UntilTouched) {
            store.update { state -> state.changePage(number) { it.copy(soundsUntil = now() + SOUNDS.inWholeMilliseconds) } }
        }
        plan()
        return true
    }

    /** Somebody pressed “Acknowledge”. */
    fun acknowledge(number: Int) {
        val page = store.now.page(number) ?: return
        if (page.message.ackUrl == null || page.over) return
        store.update { state -> state.changePage(number) { it.copy(pressedAt = now(), outcome = null, soundsUntil = null) } }
        refresh(number)
        plan()
        phone.work(number)
        // A second press tries at once, and doesn't wait for the turn of the first one.
        for (name in listOf("press $number", "late $number")) synchronized(running) { running.remove(name) }?.cancel()
        follow(number)
    }

    /** Somebody removed the notification. */
    fun dismissed(number: Int) {
        store.update { state -> state.changePage(number) { it.copy(soundsUntil = null, there = false) } }
        plan()
    }

    /** Somebody opens the page in the browser, or it makes room for another one. */
    fun opened(number: Int) {
        val tag = store.now.page(number)?.tag ?: return
        phone.remove(tag)
        // A newer page about the same incident went with it.
        store.update { state -> state.copy(pages = state.pages.map { if (it.tag == tag) it.copy(soundsUntil = null, there = false) else it }) }
        plan()
    }

    /** Puts back what still waits. A restart of the phone and an update of the app take every notification away, and a restart the work and the alarm too. */
    fun restore() {
        store.now.pages.filter { it.there && it.waits(now()) && it.tag !in phone.showing() }
            .forEach { put(it, fresh = it.soundsUntil != null) }
        store.now.pages.filter { it.unfinished }.forEach { phone.work(it.number) }
    }

    /** Goes on with everything that isn't finished, after the app was stopped or its alarm rang. */
    fun resume(): List<Job> {
        tidy()
        plan()
        return store.now.pages.filter { it.unfinished }.flatMap { page ->
            if (page.shown) follow(page.number) else listOf(show(page.number))
        }
    }

    /** Forgets what's too old or too much, also when nothing new arrives. A notification goes with its page, or its buttons would do nothing. */
    fun tidy() {
        var gone = emptySet<String>()
        store.update { state ->
            val kept = state.pages.kept(now())
            gone = state.pages.map { it.tag }.toSet() - kept.map { it.tag }.toSet()
            state.copy(pages = kept)
        }
        gone.filter { it in phone.showing() }.forEach(phone::remove)
    }

    // The same message can come a second time while the first one is on its way to the screen.
    private fun show(number: Int) = once("show $number") { present(number) }

    /** Does what's left to do for a page. The jobs end when nothing is. */
    fun follow(number: Int): List<Job> = listOf(
        once("report $number") { report(number) },
        once("sound $number") { sound(number) },
        once("press $number") { press(number) },
        once("late $number") { late(number) },
    )

    /** Asks what became of the pages of the last day. For when somebody looks at the list. */
    suspend fun look(which: (Page) -> Boolean = { true }) = coroutineScope {
        store.now.pages.filter { it.waits(now()) && it.pressedAt == null && which(it) }.map { page ->
            async { ask(page, PATIENCE).outcome()?.let { conclude(page.number, it) } }
        }.awaitAll()
    }

    /** Starts work unless the same is on its way. */
    private fun once(name: String, work: suspend () -> Unit): Job = synchronized(running) {
        running[name]?.takeIf { it.isActive } ?: scope.launch { work() }.also { job ->
            running[name] = job
            job.invokeOnCompletion { synchronized(running) { running.remove(name, job) } }
        }
    }

    private fun plan() = phone.wakeAt(store.now.pages.mapNotNull { it.deadline() }.minOrNull()?.plus(SPARE.inWholeMilliseconds))

    /** Says that a page is on the screen. */
    private suspend fun report(number: Int) {
        val waits = listOf(0, 2, 5, 10, 20)
        for (wait in waits) {
            delay(wait.seconds)
            val page = store.now.page(number) ?: return
            if (page.reported || !page.shown) return
            // A minute after the page it's of no use.
            if (now() - page.arrivedAt > 1.minutes.inWholeMilliseconds) break
            if (arrivedAnswer(http.send("POST", page.message.arrivedUrl!!, null, null, PATIENCE)) != Does.Again) break
        }
        store.update { state -> state.changePage(number) { it.copy(reported = true) } }
    }

    /** Looks after the sound for as long as there is one. */
    private suspend fun sound(number: Int) = coroutineScope {
        if (!store.now.sounds(number)) return@coroutineScope
        val again = launch {
            phone.soundCut.collect {
                // Of several pages, only the newest one sounds.
                val page = store.now.pages.find { it.soundsUntil != null }
                if (page?.number == number) put(page, fresh = true)
            }
        }
        endSound(number)
        again.cancel()
    }

    /** Ends the sound after two minutes, or sooner when somebody else has acknowledged. */
    private suspend fun endSound(number: Int) {
        while (true) {
            val page = store.now.page(number) ?: return
            val left = (page.soundsUntil ?: return) - now()
            if (left <= 0) {
                store.update { state -> state.changePage(number) { it.copy(soundsUntil = null) } }
                refresh(number)
                return plan()
            }
            delay(minOf(left.milliseconds, 15.seconds))
            if (page.message.ackUrl == null || left <= 15.seconds.inWholeMilliseconds || !store.now.sounds(number)) continue
            val outcome = ask(page, minOf(PATIENCE, (left - 15_000).milliseconds)).outcome()
            if (outcome != null && store.now.sounds(number)) conclude(number, outcome)
        }
    }

    /** Sends the acknowledgement until Firstline has it. This matters more than anything else that the app does. */
    private suspend fun press(number: Int) {
        val waits = listOf(2, 5, 10, 20).iterator()
        while (true) {
            val page = store.now.page(number) ?: return
            val until = (page.pressedAt ?: return) + PRESS_PATIENCE
            if (now() >= until) return conclude(number, Outcome(Outcome.Kind.GaveUp))
            val answer = answer(Request.Acknowledge, http.send("POST", page.message.ackUrl!!, null, null, PATIENCE))
            val outcome = answer.outcome() ?: answer.takeIf { it.does == Does.Show }?.let { Outcome(Outcome.Kind.Refused, it.message) }
            if (outcome != null) return conclude(number, outcome)
            val wait = (if (waits.hasNext()) waits.next() else 30).seconds
            withTimeoutOrNull(minOf(wait, (until - now()).milliseconds)) { phone.networkBack.first() }
        }
    }

    /** Says after a while that Firstline hasn't answered yet. */
    private suspend fun late(number: Int) {
        val pressedAt = store.now.page(number)?.pressedAt ?: return
        delay((pressedAt + LATE - now()).milliseconds)
        if (store.now.page(number)?.pressedAt == pressedAt) refresh(number)
    }

    private suspend fun ask(page: Page, patience: Duration): Answer =
        answer(Request.Ask, http.send("GET", page.message.ackUrl!!, null, null, patience))

    private fun Answer.outcome() = when (does) {
        Does.Acknowledged -> Outcome(Outcome.Kind.Acknowledged, by)
        Does.Ended -> Outcome(Outcome.Kind.Ended, message)
        else -> null
    }

    private fun conclude(number: Int, outcome: Outcome) {
        val pressed = store.now.page(number)?.pressedAt != null
        store.update { state -> state.changePage(number) { it.copy(outcome = outcome, pressedAt = null, soundsUntil = null) } }
        val page = store.now.page(number) ?: return
        when {
            outcome.kind == Outcome.Kind.Acknowledged -> {
                // Everything about this incident goes, the newer pages too.
                store.update { state ->
                    state.copy(pages = state.pages.map { if (it.tag == page.tag && it.waits(now())) it.copy(outcome = outcome, pressedAt = null, soundsUntil = null) else it })
                }
                over(page, pressed)
            }
            // A newer page about the same incident has its place on the screen, and still waits.
            !store.now.isNewest(page) -> {}
            page.over -> over(page, pressed)
            else -> {
                hear(number)
                phone.work(number)
                follow(number)
            }
        }
        plan()
    }

    private fun over(page: Page, pressed: Boolean) {
        if (page.tag !in phone.showing()) return
        // While another page sounds, news that nobody asked for would only hide its buttons: a phone puts several messages together.
        if (!pressed && store.now.pages.any { it.soundsUntil != null }) phone.remove(page.tag) else put(page, fresh = false)
    }

    /** Brings the notification up to date, without a sound and only if it's still there. */
    private fun refresh(number: Int) {
        val page = store.now.page(number) ?: return
        if (page.tag in phone.showing()) put(page, fresh = false)
    }

    /** Shows a page in the place of its incident, unless a newer one has that. Two can come at the same moment. */
    @Synchronized
    private fun put(page: Page, fresh: Boolean): Notice? {
        val notice = store.now.notice(page, now(), fresh)
        if (notice.tag == page.tag && !store.now.isNewest(page)) return null
        if (notice.tag != page.tag) phone.remove(page.tag)
        phone.show(notice)
        return notice
    }

    private fun State.sounds(number: Int) = page(number)?.soundsUntil != null

    private companion object {
        /** Older than this, a page may be long over. */
        val OLD = 2.minutes
        val SOUNDS = 2.minutes

        /** How much later than planned the alarm goes off, which is only there in case the app was stopped. */
        val SPARE = 5.seconds
    }
}
