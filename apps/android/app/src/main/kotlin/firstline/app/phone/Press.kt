package firstline.app.phone

import android.app.NotificationManager
import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import firstline.app.app
import kotlin.time.Duration.Companion.seconds
import kotlinx.coroutines.joinAll
import kotlinx.coroutines.launch
import kotlinx.coroutines.withTimeoutOrNull

/** The buttons of a notification, the alarm that ends a sound, and what the system says about the app itself. */
class Press : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        val app = context.app
        val page = intent.getIntExtra(PAGE, 0)
        when (intent.action) {
            ACKNOWLEDGE -> app.pages.acknowledge(page)
            DISMISS -> app.pages.dismissed(page)
            NotificationManager.ACTION_NOTIFICATION_POLICY_ACCESS_GRANTED_CHANGED -> Categories.make(context)
            // Starting the app has already gone on with its pages, see App.
            WAKE, Intent.ACTION_BOOT_COMPLETED, Intent.ACTION_MY_PACKAGE_REPLACED -> {
                val pending = goAsync()
                app.scope.launch {
                    if (intent.action != WAKE) app.pages.restore()
                    withTimeoutOrNull(9.seconds) {
                        if (intent.action != WAKE) app.pages.look()
                        app.pages.resume().joinAll()
                    }
                    if (intent.action != WAKE) app.lookAfterServers()
                    pending.finish()
                }
            }
        }
    }

    companion object {
        const val ACKNOWLEDGE = "acknowledge"
        const val DISMISS = "dismiss"
        const val WAKE = "wake"
        private const val PAGE = "page"

        fun intent(context: Context, action: String, page: Int): PendingIntent = PendingIntent.getBroadcast(
            context, page, Intent(context, Press::class.java).setAction(action).putExtra(PAGE, page), PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
        )
    }
}
