package firstline.app.pager

import firstline.app.contract.Reply
import firstline.app.contract.hash
import firstline.app.keep.Safe
import firstline.app.keep.Store
import java.io.File
import java.io.IOException
import kotlin.time.Duration
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.Job
import kotlinx.coroutines.cancel
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.job
import kotlinx.coroutines.test.TestScope
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.currentTime
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals

class OpenSafe : Safe {
    /** The phone has no room left, or its key store fails. */
    var fails = false

    override fun seal(open: ByteArray) = if (fails) throw IOException("No space left on device") else open
    override fun open(sealed: ByteArray) = sealed
}

const val START = 1_766_545_200_000L // 2025-12-24T03:00:00Z

class FakePhone(private val clock: () -> Long) : Phone {
    override var version = "1.0"
    val screen = linkedMapOf<String, Notice>()

    /** Every notice that made a sound, and when. */
    val heard = mutableListOf<Pair<Long, String>>()
    var allowed = true
    var alarm: Long? = null
    var lookAfterAt: Long? = null
    val works = mutableListOf<Int>()
    val registered = mutableMapOf<String, String>()
    val givenBack = mutableListOf<String>()
    var pushThere = true
    var onRegister: (instance: String, pushKey: String) -> Unit = { _, _ -> }
    override val soundCut = MutableSharedFlow<Unit>()
    override val networkBack = MutableSharedFlow<Unit>()

    override fun show(notice: Notice) {
        screen[notice.tag] = notice
        if (notice.sound != Notice.Sound.None) heard += clock() to notice.title
    }

    override fun remove(tag: String) { screen.remove(tag) }
    override fun showing() = screen.keys.toSet()
    override fun canShow(loud: Boolean) = allowed
    override fun work(page: Int) { works += page }
    override fun wakeAt(time: Long?) { alarm = time }
    override fun lookAfterServersAt(time: Long?) { lookAfterAt = time }
    override fun register(instance: String, pushKey: String): Boolean {
        if (!pushThere) return false
        registered[instance] = pushKey
        onRegister(instance, pushKey)
        return true
    }

    override fun unregister(instance: String) {
        registered.remove(instance)
        givenBack += instance
    }
}

/** A server that answers what the test says, and writes down what it was asked. */
class FakeHttp(private val clock: () -> Long) : Http {
    data class Asked(val at: Long, val method: String, val url: String, val key: String?, val body: String?)

    val asked = mutableListOf<Asked>()
    var takes: Long = 0
    var answers: (Asked) -> Reply? = { null }

    override suspend fun send(method: String, url: String, key: String?, body: String?, patience: Duration): Reply? {
        val ask = Asked(clock(), method, url, key, body)
        asked += ask
        if (takes > patience.inWholeMilliseconds) return null.also { delay(patience) }
        delay(takes)
        return answers(ask)
    }

    fun times(method: String, end: String) = asked.filter { it.method == method && it.url.endsWith(end) }.map { it.at / 1000 }
}

@OptIn(ExperimentalCoroutinesApi::class)
class World(private val test: TestScope, val file: File = File.createTempFile("state", null).also { it.delete() }) {
    val clock = { START + test.currentTime }
    /** Seconds since the test began, which is easier to read in what the fakes write down. */
    val second = { test.currentTime }
    val phone = FakePhone(second)
    val http = FakeHttp(second)
    val safe = OpenSafe()
    val store = Store(file, safe)
    val scope = CoroutineScope(test.backgroundScope.coroutineContext + Job(test.backgroundScope.coroutineContext.job))
    val pages = Pages(store, http, phone, scope, clock, local = false)
    val servers = Servers(store, http, phone, scope, clock)

    /** The same phone after the system has stopped the app. */
    fun restarted() = World(test, file).also { scope.cancel() }
}

@OptIn(ExperimentalCoroutinesApi::class)
fun world(run: suspend TestScope.(World) -> Unit) = runTest(UnconfinedTestDispatcher()) {
    val world = World(this)
    run(world)
    assertEquals("links in a message get neither the phone's key nor anything else", emptyList<FakeHttp.Asked>(), world.http.asked.filter { "/ack/" in it.url && (it.key != null || it.body != null) })
}

fun json(status: Int, text: String) = Reply(status, text)

const val PUSH_KEY = "BGsX0fLhLEJH-Lzm5WOkQPJ3A32BLeszoPShOUXYmMKWT-NC4v4af5uO5-tKfA-eFivOM1drMV7Oy7ZAaDe_UfU"

fun channel(endpoint: String, enabled: Boolean = true, problem: String = "", pushKey: String = PUSH_KEY, key: String? = null, status: Int = 200) = json(
    status,
    """{"v":1,"name":"Pixel","owner":"Ada","pushKey":"$pushKey","endpointHash":"${hash(endpoint)}","enabled":$enabled,"urgentOnly":false,"problem":"$problem"${key?.let { ",\"key\":\"$it\"" }.orEmpty()}}""",
)
