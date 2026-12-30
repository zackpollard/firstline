package firstline.app

import android.app.Application
import android.content.Context
import firstline.app.keep.Store
import firstline.app.pager.Notice
import firstline.app.pager.Pages
import firstline.app.pager.RealHttp
import firstline.app.pager.Servers
import firstline.app.pager.Trouble
import firstline.app.phone.AndroidPhone
import firstline.app.phone.Categories
import firstline.app.phone.Check
import firstline.app.phone.KeystoreSafe
import firstline.app.phone.PushKeys
import firstline.app.phone.checks
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.launch

/** Puts the parts together. There's one of each for as long as the app runs. */
class App : Application() {
    val scope = CoroutineScope(SupervisorJob() + Dispatchers.Default)
    lateinit var store: Store private set
    lateinit var pushKeys: PushKeys private set
    lateinit var phone: AndroidPhone private set
    lateinit var pages: Pages private set
    lateinit var servers: Servers private set

    override fun onCreate() {
        super.onCreate()
        Categories.make(this)
        // Nothing of it goes into a backup: a second phone with the same keys would be a pager that nobody knows about.
        store = Store(noBackupFilesDir.resolve("state"), KeystoreSafe())
        pushKeys = PushKeys(store)
        phone = AndroidPhone(this)
        val http = RealHttp("Firstline/${phone.version} (android)")
        servers = Servers(store, http, phone, scope, System::currentTimeMillis)
        pages = Pages(store, http, phone, scope, System::currentTimeMillis, local = BuildConfig.DEBUG).apply {
            onOtherOrigin = { server, origin -> scope.launch { servers.moved(server, origin) } }
        }
        phone.daily()
        pages.resume()
    }

    /** What happens once a day, and whenever there's a reason for it. */
    suspend fun lookAfterServers(opened: Boolean = false) {
        pages.tidy()
        try {
            phone.nextPushApp()?.let { servers.use(it) }
        } catch (_: Trouble) {
            // The warnings and the server's page say so, and it's tried again the next time.
        }
        servers.lookAfter(opened)
        val bad = lookAtSettings().filter { !it.good }
        val state = store.now
        if (state.servers.isEmpty()) return
        // Nobody opens a pager for months, so a setting that changed has to come to them. Once is enough.
        bad.firstOrNull { !opened && it.id !in state.putAside && it.id !in state.warned }?.let {
            phone.show(Notice("settings", null, it.title, it.why.replace("**", ""), at = System.currentTimeMillis(), sound = Notice.Sound.Once, loud = false))
        }
        store.update { it.copy(warned = bad.map(Check::id).toSet()) }
    }

    /** Looks through the phone's settings. A warning that was put aside comes back once its setting was right in between. */
    fun lookAtSettings(): List<Check> {
        // An access that was just given only counts for a category that's made again.
        Categories.make(this)
        val checks = checks()
        val good = checks.filter { it.good }.map { it.id }.toSet()
        store.update { it.copy(putAside = it.putAside - good, warned = it.warned - good) }
        return checks
    }
}

val Context.app get() = applicationContext as App
