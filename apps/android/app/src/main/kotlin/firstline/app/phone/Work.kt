package firstline.app.phone

import android.app.job.JobParameters
import android.app.job.JobService
import firstline.app.app
import kotlin.time.Duration.Companion.seconds
import kotlinx.coroutines.joinAll
import kotlinx.coroutines.launch
import kotlinx.coroutines.withTimeoutOrNull

/** Holds the app awake while it works. The work itself doesn't know about it, and also goes on without it for as long as it can. */
class Work : JobService() {
    override fun onStartJob(params: JobParameters): Boolean {
        val page = params.extras.getInt(PAGE)
        app.scope.launch {
            if (page == 0) app.lookAfterServers()
            // The system stops work after three minutes, and an app that lets that happen twice a day may not hurry any more.
            val left = page != 0 && withTimeoutOrNull(LONGEST) { app.pages.follow(page).joinAll() } == null
            jobFinished(params, false)
            if (left) app.phone.work(page, waits = true)
        }
        return true
    }

    /** Comes back later if there's something left. */
    override fun onStopJob(params: JobParameters): Boolean = params.extras.getInt(PAGE).let { it != 0 && app.store.now.page(it)?.unfinished == true }

    companion object {
        const val DAILY = 1
        const val SOON = 2

        /** Pages have the numbers above. */
        const val PAGES = 1000
        const val PAGE = "page"
        private val LONGEST = 165.seconds
    }
}
