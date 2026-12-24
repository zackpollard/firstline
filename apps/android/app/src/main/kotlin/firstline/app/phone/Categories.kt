package firstline.app.phone

import android.app.NotificationChannel
import android.app.NotificationManager
import android.content.ContentResolver
import android.content.Context
import android.media.AudioAttributes
import android.net.Uri
import firstline.app.R

/** The two categories of messages that people can set each by itself. */
object Categories {
    const val LOUD = "loud"
    const val QUIET = "quiet"

    fun of(loud: Boolean) = if (loud) LOUD else QUIET

    /** Called at every start, and again when the access to Do Not Disturb changes: only then may a category go through it. */
    fun make(context: Context) {
        val loud = NotificationChannel(LOUD, "Loud pages", NotificationManager.IMPORTANCE_HIGH).apply {
            description = "Pages that have to wake you. They sound at the volume of your alarms."
            // The app has a sound of its own, because the phone's alarm sound can be set to none. A category keeps
            // its sound for good, so it's named by its name: the number changes from one version to the next.
            val sound = Uri.Builder().scheme(ContentResolver.SCHEME_ANDROID_RESOURCE).authority(context.packageName)
                .appendPath("raw").appendPath(context.resources.getResourceEntryName(R.raw.page)).build()
            setSound(sound, AudioAttributes.Builder().setUsage(AudioAttributes.USAGE_ALARM).setContentType(AudioAttributes.CONTENT_TYPE_SONIFICATION).build())
            enableVibration(true)
            vibrationPattern = longArrayOf(0, 500, 200, 500, 200, 1000)
            enableLights(true)
            setBypassDnd(true)
        }
        val quiet = NotificationChannel(QUIET, "Quiet pages", NotificationManager.IMPORTANCE_DEFAULT).apply {
            description = "Pages that can wait, and what became of others."
        }
        context.getSystemService(NotificationManager::class.java).createNotificationChannels(listOf(loud, quiet))
    }
}
