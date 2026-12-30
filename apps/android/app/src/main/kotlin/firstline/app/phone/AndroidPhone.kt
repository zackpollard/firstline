package firstline.app.phone

import android.app.AlarmManager
import android.app.Notification
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.job.JobInfo
import android.app.job.JobScheduler
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.media.AudioAttributes
import android.media.AudioManager
import android.media.AudioPlaybackConfiguration
import android.net.ConnectivityManager
import android.net.Network
import android.os.PersistableBundle
import android.os.SystemClock
import androidx.core.app.NotificationCompat
import firstline.app.App
import firstline.app.BuildConfig
import firstline.app.R
import firstline.app.Words
import firstline.app.pager.Notice
import firstline.app.pager.Phone
import firstline.app.ui.MainActivity
import java.util.concurrent.ConcurrentHashMap
import kotlin.time.Duration.Companion.hours
import kotlin.time.Duration.Companion.minutes
import kotlin.time.Duration.Companion.seconds
import kotlinx.coroutines.channels.awaitClose
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.callbackFlow
import org.unifiedpush.android.connector.UnifiedPush

class AndroidPhone(private val app: App) : Phone {
    private val notifications = app.getSystemService(NotificationManager::class.java)
    private val alarms = app.getSystemService(AlarmManager::class.java)
    private val jobs = app.getSystemService(JobScheduler::class.java)
    private val audio = app.getSystemService(AudioManager::class.java)
    private val connectivity = app.getSystemService(ConnectivityManager::class.java)

    /** What was shown within the last seconds, and when. The system takes a moment until it lists a notification, and a server on the same network answers sooner. */
    private val justShown = ConcurrentHashMap<String, Long>()

    override val version: String = BuildConfig.VERSION_NAME

    override fun show(notice: Notice) {
        val silent = notice.sound == Notice.Sound.None
        // The system goes on with a repeating sound until its notification is gone. Changing it isn't enough.
        if (silent) remove(notice.tag)
        val built = NotificationCompat.Builder(app, Categories.of(notice.loud)).apply {
            setSmallIcon(R.drawable.page)
            setColor(app.getColor(R.color.call))
            setContentTitle(notice.title)
            setContentText(notice.text)
            setStyle(NotificationCompat.BigTextStyle().bigText(notice.text))
            setSubText(notice.host)
            setWhen(notice.at)
            setShowWhen(true)
            setCategory(if (notice.loud) NotificationCompat.CATEGORY_ALARM else NotificationCompat.CATEGORY_STATUS)
            setSilent(silent)
            setAutoCancel(true)
            // Android puts several messages of one app together, and then hides their buttons. In a group of its own, each keeps them.
            setGroup(notice.tag)
            if (notice.passes) setTimeoutAfter(1.hours.inWholeMilliseconds)
            val opens = notice.page != null && Notice.Button.Open in notice.buttons
            setContentIntent(if (opens) open(notice.page) else list())
            if (notice.page != null) {
                setDeleteIntent(Press.intent(app, Press.DISMISS, notice.page))
                notice.buttons.forEach { addAction(button(it, notice.page)) }
            }
            // What a phone that hides details shows while it's locked. The buttons don't say anything about the page.
            val hidden = NotificationCompat.Builder(app, Categories.of(notice.loud)).setSmallIcon(R.drawable.page).setColor(app.getColor(R.color.call))
                .setContentTitle(if (notice.passes) "A page is over" else Words.NEEDS_YOU).setWhen(notice.at).setShowWhen(true)
            if (notice.page != null) notice.buttons.forEach { hidden.addAction(button(it, notice.page)) }
            setVisibility(NotificationCompat.VISIBILITY_PRIVATE)
            setPublicVersion(hidden.build())
        }.build()
        if (notice.sound == Notice.Sound.UntilTouched) built.flags = built.flags or Notification.FLAG_INSISTENT
        justShown[notice.tag] = SystemClock.elapsedRealtime()
        notifications.notify(notice.tag, ID, built)
    }

    private fun button(button: Notice.Button, page: Int) = when (button) {
        Notice.Button.Open -> NotificationCompat.Action.Builder(null, button.says, open(page)).setAuthenticationRequired(true)
        // Speed matters more at night than who holds the phone. Firstline says how it was acknowledged.
        else -> NotificationCompat.Action.Builder(null, button.says, Press.intent(app, Press.ACKNOWLEDGE, page)).setAuthenticationRequired(false)
    }.build()

    private fun open(page: Int): PendingIntent = PendingIntent.getActivity(
        app, page, Intent(app, OpenActivity::class.java).putExtra(OpenActivity.PAGE, page), PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
    )

    private fun list(): PendingIntent = PendingIntent.getActivity(app, 0, Intent(app, MainActivity::class.java), PendingIntent.FLAG_IMMUTABLE)

    override fun remove(tag: String) {
        justShown.remove(tag)
        notifications.cancel(tag, ID)
    }

    override fun showing(): Set<String> {
        val now = SystemClock.elapsedRealtime()
        justShown.values.removeIf { now - it > 5.seconds.inWholeMilliseconds }
        return justShown.keys + notifications.activeNotifications.mapNotNull { it.tag }
    }

    override fun canShow(loud: Boolean) = notifications.areNotificationsEnabled() &&
        notifications.getNotificationChannel(Categories.of(loud))?.importance != NotificationManager.IMPORTANCE_NONE

    override fun work(page: Int) = work(page, waits = false)

    /** With [waits], the work begins when there's a network. In deep sleep too, other than ordinary work. */
    fun work(page: Int, waits: Boolean) {
        val job = JobInfo.Builder(Work.PAGES + page, ComponentName(app, Work::class.java))
            .setExtras(PersistableBundle().apply { putInt(Work.PAGE, page) })
            .setRequiredNetworkType(if (waits) JobInfo.NETWORK_TYPE_ANY else JobInfo.NETWORK_TYPE_NONE)
        // The system can refuse to hurry when the app has used up its share. Then the work waits its turn.
        if (jobs.schedule(job.setExpedited(true).build()) != JobScheduler.RESULT_SUCCESS) {
            jobs.schedule(job.setExpedited(false).setRequiredNetworkType(JobInfo.NETWORK_TYPE_ANY).build())
        }
    }

    override fun wakeAt(time: Long?) {
        val alarm = Press.intent(app, Press.WAKE, 0)
        if (time == null) return alarms.cancel(alarm)
        // The system can be late by three quarters of the wait. A long one is cut up, and the app asks for the rest when it's awake.
        val wait = time - System.currentTimeMillis()
        alarms.setAndAllowWhileIdle(AlarmManager.RTC_WAKEUP, if (wait < 3.minutes.inWholeMilliseconds) time else time - wait * 3 / 7, alarm)
    }

    override fun lookAfterServersAt(time: Long?) {
        if (time == null) return jobs.cancel(Work.SOON)
        val wait = (time - System.currentTimeMillis()).coerceAtLeast(0)
        jobs.schedule(
            JobInfo.Builder(Work.SOON, ComponentName(app, Work::class.java))
                .setMinimumLatency(wait).setRequiredNetworkType(JobInfo.NETWORK_TYPE_ANY).setPersisted(true).build(),
        )
    }

    /** Looks after everything once a day, whatever else happens. */
    fun daily() {
        if (jobs.getPendingJob(Work.DAILY) != null) return
        jobs.schedule(
            JobInfo.Builder(Work.DAILY, ComponentName(app, Work::class.java))
                .setPeriodic(24.hours.inWholeMilliseconds).setRequiredNetworkType(JobInfo.NETWORK_TYPE_ANY).setPersisted(true).build(),
        )
    }

    override val soundCut: Flow<Unit> = callbackFlow {
        var ours = AudioAttributes.USAGE_ALARM in audio.activePlaybackConfigurations.usages()
        var cut = false
        val callback = object : AudioManager.AudioPlaybackCallback() {
            override fun onPlaybackConfigChanged(configs: List<AudioPlaybackConfiguration>) {
                val usages = configs.usages()
                val other = usages.any { it == AudioAttributes.USAGE_NOTIFICATION || it == AudioAttributes.USAGE_NOTIFICATION_EVENT }
                // When nothing takes its place, somebody has touched the phone and heard enough.
                if (AudioAttributes.USAGE_ALARM in usages) cut = false else if (ours && other) cut = true
                ours = AudioAttributes.USAGE_ALARM in usages
                if (cut && !other) {
                    cut = false
                    trySend(Unit)
                }
            }
        }
        audio.registerAudioPlaybackCallback(callback, null)
        awaitClose { audio.unregisterAudioPlaybackCallback(callback) }
    }

    private fun List<AudioPlaybackConfiguration>.usages() = map { it.audioAttributes.usage }

    override val networkBack: Flow<Unit> = callbackFlow {
        // Android calls back at once with the network that's there already, which isn't news.
        val before = connectivity.activeNetwork
        val callback = object : ConnectivityManager.NetworkCallback() {
            private var blocked = false

            override fun onAvailable(network: Network) {
                if (network != before) trySend(Unit)
            }

            override fun onBlockedStatusChanged(network: Network, isBlocked: Boolean) {
                if (blocked && !isBlocked) trySend(Unit)
                blocked = isBlocked
            }
        }
        connectivity.registerDefaultNetworkCallback(callback)
        awaitClose { connectivity.unregisterNetworkCallback(callback) }
    }

    /** The apps on this phone that could bring messages. Play services come through a part of this app, so they have its name. */
    fun pushApps(): List<String> = UnifiedPush.getDistributors(app).filter { it != app.packageName || playServices() }

    /** On many phones without Google they're there, but switched off. The library doesn't look at that. */
    private fun playServices() = app.packageManager.runCatching { getApplicationInfo("com.google.android.gms", 0).enabled }.getOrDefault(false)

    /** The one that does. */
    fun pushApp(): String? = pushApps().let { there -> app.store.now.pushApp?.takeIf { it in there } ?: app.packageName.takeIf { it in there } ?: there.firstOrNull() }

    fun nameOf(pushApp: String): String = if (pushApp == app.packageName) "Google Play services" else
        app.packageManager.runCatching { getApplicationLabel(getApplicationInfo(pushApp, 0)).toString() }.getOrDefault(pushApp)

    /**
     * Lets the library notice that the app which brought the messages was removed. It then tells [Push] so.
     * One that's only switched off, it doesn't notice. Then this returns the one to go on with, if there is one.
     */
    fun nextPushApp(): String? {
        val before = UnifiedPush.getSavedDistributor(app) ?: return null
        return pushApp()?.takeIf { before !in pushApps() }
    }

    override fun register(instance: String, pushKey: String): Boolean {
        val wanted = pushApp() ?: return false
        if (UnifiedPush.getSavedDistributor(app) != wanted) UnifiedPush.saveDistributor(app, wanted)
        return try {
            UnifiedPush.register(app, instance, "Pages from Firstline", pushKey, app.pushKeys)
            true
        } catch (_: UnifiedPush.VapidNotValidException) {
            app.servers.gotNoAddress(instance, "VAPID_REQUIRED")
            true
        }
    }

    override fun unregister(instance: String) = UnifiedPush.unregister(app, instance, app.pushKeys)

    private companion object {
        const val ID = 1
    }
}
