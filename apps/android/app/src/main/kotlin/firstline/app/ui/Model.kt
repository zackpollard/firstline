package firstline.app.ui

import android.app.Application
import android.provider.Settings
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.lifecycle.AndroidViewModel
import androidx.lifecycle.viewModelScope
import firstline.app.App
import firstline.app.BuildConfig
import firstline.app.contract.Link
import firstline.app.contract.LinkException
import firstline.app.contract.readLink
import firstline.app.contract.readTyped
import firstline.app.keep.Page
import firstline.app.keep.State
import firstline.app.pager.Trouble
import firstline.app.phone.Check
import firstline.app.phone.checks
import kotlin.time.Duration.Companion.seconds
import kotlinx.coroutines.Job
import kotlinx.coroutines.async
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.flow.mapNotNull
import kotlinx.coroutines.launch
import kotlinx.coroutines.withTimeoutOrNull

/** Where somebody is in the app. The last one is on the screen, and going back takes it away. */
sealed interface Screen {
    data object Home : Screen
    data object Scan : Screen
    data object Type : Screen
    data class Confirm(val link: Link) : Screen

    /** Pairing, and the test that comes with it. */
    data object Joining : Screen

    /** What this phone does with a page at night. */
    data object Night : Screen
    data class Paired(val server: String) : Screen
}

/** How far a pairing or a test is. */
sealed interface Progress {
    data object Pairing : Progress
    /** With [lock], there's still time to lock the phone. */
    data class Sending(val server: String, val lock: Boolean) : Progress
    data class Arrived(val page: Page) : Progress
    data class Nothing(val server: String) : Progress

    /** With no server when it's the pairing that failed. */
    data class Failed(val server: String?, val trouble: Trouble) : Progress
}

/** Long enough to lock the phone, and shorter than what Android takes to stop an app that's out of sight. */
private val LOCKING = 5.seconds

class Model(application: Application) : AndroidViewModel(application) {
    private val app = application as App
    val state = app.store.state

    var screens by mutableStateOf(listOf<Screen>(Screen.Home))
        private set
    var checks by mutableStateOf(app.checks())
        private set
    var pushApps by mutableStateOf(emptyList<String>())
        private set
    var pushApp by mutableStateOf<String?>(null)
        private set
    var progress by mutableStateOf<Progress?>(null)
        private set

    /** What went wrong with the last thing somebody did. It's on the screen until they do the next. */
    var problem by mutableStateOf<String?>(null)
    var busy by mutableStateOf(false)
        private set
    private var last: Pair<Link, String>? = null

    /** Waits for a pairing or a test, for as long as somebody is looking. */
    private var waiting: Job? = null

    /** What this phone is called in Firstline if nobody says otherwise. */
    val phoneName: String = Settings.Global.getString(app.contentResolver, Settings.Global.DEVICE_NAME) ?: android.os.Build.MODEL

    val warnings: List<Check> get() = checks.filter { !it.good && (it.grave || it.id !in state.value.putAside) }

    fun go(screen: Screen) {
        problem = null
        screens = screens + screen
    }

    fun back() {
        endTest()
        problem = null
        screens = screens.dropLast(1).ifEmpty { listOf(Screen.Home) }
    }

    fun home() {
        endTest()
        problem = null
        screens = listOf(Screen.Home)
    }

    /** Somebody came back to the app, maybe from the settings. */
    fun opened() {
        look()
        // Each answer is written to the disk, which the screen shouldn't wait for.
        app.scope.launch { app.pages.look() }
        app.scope.launch { app.lookAfterServers(opened = true) }
    }

    private fun look() {
        checks = app.lookAtSettings()
        pushApps = app.phone.pushApps()
        pushApp = app.phone.pushApp()
    }

    /** Takes what a code, a link or two fields say. Nothing is sent before somebody agrees. */
    fun link(text: String) = confirm { readLink(text, BuildConfig.DEBUG) }

    fun typed(address: String, code: String) = confirm { readTyped(address, code, BuildConfig.DEBUG) }

    private fun confirm(read: () -> Link) {
        try {
            val link = read()
            problem = null
            screens = listOf(Screen.Home, Screen.Confirm(link))
        } catch (e: LinkException) {
            problem = e.problem.says
        }
    }

    fun pair(link: Link, name: String) {
        last = link to name
        screens = listOf(Screen.Home, Screen.Joining)
        progress = Progress.Pairing
        // Not even closing the app should leave a phone behind that Firstline knows and that doesn't know it.
        val pairing = app.scope.async { app.servers.pair(link, name.trim().ifEmpty { phoneName }) }
        waiting = viewModelScope.launch {
            try {
                test(pairing.await())
            } catch (trouble: Trouble) {
                progress = Progress.Failed(null, trouble)
            }
        }
    }

    fun again() = last?.let { (link, name) -> pair(link, name) }

    /** Asks Firstline for a test and waits until it's on the screen. With [lock], it leaves a moment to lock the phone. */
    fun test(server: String, lock: Boolean = false) {
        progress = Progress.Sending(server, lock)
        waiting = viewModelScope.launch {
            try {
                if (lock) delay(LOCKING)
                val since = System.currentTimeMillis()
                fun State.found() = pages.find { it.server == server && it.message.final && it.message.loud && it.arrivedAt >= since && it.shown }
                app.servers.test(server)
                val page = withTimeoutOrNull(30.seconds) { state.mapNotNull { it.found() }.first() }
                // A locked phone can stop the app for a while, and then both have happened when it goes on.
                val found = page ?: state.value.found()
                progress = when {
                    found == null -> Progress.Nothing(server)
                    app.phone.canShow(loud = true) -> Progress.Arrived(found)
                    // It came, and nobody could see it.
                    else -> Progress.Failed(server, Trouble(app.checks().first { !it.good && it.grave }.let { "${it.title}. ${it.why}" }))
                }
            } catch (trouble: Trouble) {
                progress = Progress.Failed(server, trouble)
            }
            look()
        }
    }

    fun endTest() {
        waiting?.cancel()
        progress = null
    }

    fun putAside(check: Check) {
        app.store.update { it.copy(putAside = it.putAside + check.id) }
    }

    fun acknowledge(page: Page) = app.pages.acknowledge(page.number)

    fun opened(page: Page) = app.pages.opened(page.number)

    fun use(pushApp: String) = work {
        app.servers.use(pushApp)
        look()
    }

    fun unpair(server: String, then: (unreachable: Boolean) -> Unit) = work {
        try {
            app.servers.unpair(server)
            home()
        } catch (trouble: Trouble) {
            then(trouble.unreachable)
            if (!trouble.unreachable) throw trouble
        }
    }

    fun forget(server: String) {
        app.servers.forget(server, tell = false)
        home()
    }

    private fun work(run: suspend () -> Unit) {
        problem = null
        busy = true
        viewModelScope.launch {
            try {
                run()
            } catch (trouble: Trouble) {
                problem = trouble.message
            } finally {
                busy = false
            }
        }
    }
}
