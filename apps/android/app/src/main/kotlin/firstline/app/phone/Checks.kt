package firstline.app.phone

import android.app.ActivityManager
import android.app.NotificationManager
import android.app.NotificationManager.Policy
import android.content.Context
import android.content.Intent
import android.content.pm.ApplicationInfo
import android.media.AudioManager
import android.net.Uri
import android.os.PowerManager
import android.provider.Settings
import androidx.core.net.toUri
import firstline.app.Words
import firstline.app.app

/** Firstline's own page about Do Not Disturb. Android has it since version 11 without giving its name to apps, which only get the list. */
private const val POLICY_ACCESS = "android.settings.NOTIFICATION_POLICY_ACCESS_DETAIL_SETTINGS"

/** A setting of this phone that decides whether a page wakes somebody. */
data class Check(
    val id: String,
    val good: Boolean,
    /** What's so now, and what follows from it or what to do. */
    val title: String,
    val why: String,
    /** The button that leads to the setting. */
    val action: String,
    val settings: Intent,
    /** This phone is no pager like this, so it can't be put aside. */
    val grave: Boolean = false,
)

/** Looks through the phone's settings. A phone never says by itself that it would keep a page quiet. */
fun Context.checks(): List<Check> {
    val notifications = getSystemService(NotificationManager::class.java)
    val audio = getSystemService(AudioManager::class.java)
    val self = Uri.fromParts("package", packageName, null)
    val appSettings = Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, self)
    fun category(id: String) = Intent(Settings.ACTION_CHANNEL_NOTIFICATION_SETTINGS)
        .putExtra(Settings.EXTRA_APP_PACKAGE, packageName).putExtra(Settings.EXTRA_CHANNEL_ID, id)

    val on = notifications.areNotificationsEnabled()
    val checks = mutableListOf(
        Check(
            "notifications", on,
            if (on) "Notifications are on" else Words.OFF,
            if (on) "" else Words.OFF_MEANING,
            "Turn them on", Intent(Settings.ACTION_APP_NOTIFICATION_SETTINGS).putExtra(Settings.EXTRA_APP_PACKAGE, packageName), grave = true,
        ),
    )
    if (!app.store.save()) {
        checks += Check(
            "storage", false, "This phone can't save anything", "Pages still come, but after a restart Firstline forgets them, and maybe who it's paired with. If the storage is full, make some room.",
            "Make room", Intent(Settings.ACTION_INTERNAL_STORAGE_SETTINGS),
        )
    }
    // Without notifications nothing else matters, and Android says nothing sensible about the categories.
    if (!on) return checks

    val loud = notifications.getNotificationChannel(Categories.LOUD)
    val shown = loud.importance != NotificationManager.IMPORTANCE_NONE
    val heard = loud.importance >= NotificationManager.IMPORTANCE_DEFAULT && loud.sound != null
    checks += Check(
        "loud", shown && heard,
        when {
            !shown -> "Loud pages are switched off"
            !heard -> "Loud pages make no sound"
            else -> "Loud pages make a sound"
        },
        when {
            !shown -> "This phone doesn't show them at all, so it can't wake you."
            !heard -> "They're set to silent, or to no sound. Change that in the settings of this category."
            else -> ""
        },
        "Change it", category(Categories.LOUD), grave = !shown,
    )
    val quietShown = notifications.getNotificationChannel(Categories.QUIET).importance != NotificationManager.IMPORTANCE_NONE
    checks += Check(
        "quiet", quietShown,
        if (quietShown) "Quiet pages are shown" else "Quiet pages are switched off",
        if (quietShown) "" else "A page that can wait isn't shown here, so the next person is paged sooner.",
        "Change it", category(Categories.QUIET),
    )
    val access = notifications.isNotificationPolicyAccessGranted
    val through = access && loud.canBypassDnd()
    checks += Check(
        "dnd", through,
        if (through) "Loud pages go through Do Not Disturb" else "Do Not Disturb holds pages back",
        when {
            through -> ""
            access -> "Turn on **Override Do Not Disturb** for loud pages."
            else -> "Allow Firstline to get through. It never changes that mode itself."
        },
        "Allow it",
        if (access) category(Categories.LOUD) else Intent(POLICY_ACCESS, self),
    )
    if (access) {
        val alarms = notifications.notificationPolicy.priorityCategories and Policy.PRIORITY_CATEGORY_ALARMS != 0
        checks += Check(
            "dnd-alarms", alarms,
            if (alarms) "Do Not Disturb lets alarms sound" else "Do Not Disturb silences alarms",
            if (alarms) "" else "A loud page sounds as an alarm, so it stays silent too. Allow alarms in the settings of that mode.",
            "Change it", Intent(Settings.ACTION_ZEN_MODE_PRIORITY_SETTINGS),
        )
    }
    val volume = audio.getStreamVolume(AudioManager.STREAM_ALARM)
    val most = audio.getStreamMaxVolume(AudioManager.STREAM_ALARM)
    val low = volume * 3 < most
    checks += Check(
        "volume", !low,
        when {
            volume == 0 -> "The volume of alarms is at zero"
            low -> "The volume of alarms is low"
            else -> "Alarms are loud enough"
        },
        if (low) "A loud page sounds as an alarm, also in silent mode. Turn the volume of alarms up." else "",
        "Turn it up", Intent(Settings.ACTION_SOUND_SETTINGS),
    )
    val kept = packageManager.isAutoRevokeWhitelisted
    checks += Check(
        "unused", kept,
        if (kept) "Android leaves Firstline alone when you don't open it" else "Android switches off apps that nobody opens",
        if (kept) "" else "After some months without opening Firstline, pages would stop. Turn off **Manage app if unused**, which is called **Pause app activity if unused** on some phones.",
        "Turn it off", appSettings,
    )
    val restricted = getSystemService(ActivityManager::class.java).isBackgroundRestricted
    checks += Check(
        "battery", !restricted,
        if (restricted) "Firstline's battery use is restricted" else "Firstline may work in the background",
        if (restricted) "A page can come late or not at all. Allow background use under **App battery usage**." else "",
        "Change it", appSettings,
    )
    return checks + listOfNotNull(carrier())
}

/** The app that brings the pages. Null for Google's service, which may always work. */
private fun Context.carrier(): Check? {
    val carrier = app.phone.pushApp() ?: return Check(
        "carrier", false, "Nothing brings pages to this phone",
        "It has neither Google Play services nor another app for that. Install one that supports UnifiedPush, such as ntfy.",
        "See which there are", Intent(Intent.ACTION_VIEW, "https://unifiedpush.org/users/distributors/".toUri()), grave = true,
    )
    if (carrier == packageName) return null
    val name = app.phone.nameOf(carrier)
    // Android starts an app for nobody else before somebody has opened it, or after they have stopped it.
    val start = packageManager.getLaunchIntentForPackage(carrier)
    if (start != null && packageManager.getApplicationInfo(carrier, 0).flags and ApplicationInfo.FLAG_STOPPED != 0) {
        return Check("carrier", false, "$name isn't running", "It brings the pages to this phone, and only starts once you open it.", "Open $name", start, grave = true)
    }
    val free = getSystemService(PowerManager::class.java).isIgnoringBatteryOptimizations(carrier)
    return Check(
        "carrier", free,
        if (free) "$name may work while the phone sleeps" else "Android puts $name to sleep",
        if (free) "" else "It brings the pages to this phone, so they can come late or not at all. Choose **Unrestricted** under **App battery usage**.",
        "Change it", Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, Uri.fromParts("package", carrier, null)),
    )
}
