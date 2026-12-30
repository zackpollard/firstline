package firstline.app.ui

import android.content.ActivityNotFoundException
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.provider.Settings
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.RadioButton
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import firstline.app.Words
import firstline.app.app
import firstline.app.contract.hostOf
import firstline.app.phone.Check
import firstline.app.phone.browse

/** Which of the phone's settings would keep somebody asleep, and a test that says whether one does. */
@Composable
fun NightScreen(model: Model) {
    val state by model.state.collectAsStateWithLifecycle()
    Page {
        Title(Words.NIGHT)
        Settings(model)
        Section(Words.TRY_IT)
        Say("Switch the phone to silent first. ${Words.TRY_IT_MEANING}")
        if (model.progress == null) {
            Buttons {
                state.servers.forEach { server ->
                    Press(if (state.servers.size == 1) Words.SEND_TEST else "${Words.SEND_TEST} from ${hostOf(server.address)}", look = ButtonLook.Primary) { model.test(server.id, lock = true) }
                }
            }
        } else {
            Testing(model)
        }
        Say(Words.DEEP_SLEEP)
        Section("What the app can't see")
        Say("Some makers have battery savers of their own, with lists of apps that sleep. If a test comes late, look for Firstline there and take it off the list.")
        Say("After a restart, no page arrives until you've unlocked the phone once.")
        Press("Back") { model.back() }
    }
}

/** Every setting that matters, with the ones that are in the way first. */
@Composable
fun Settings(model: Model) = Column(verticalArrangement = Arrangement.spacedBy(12.dp)) {
    val (good, bad) = model.checks.partition { it.good }
    if (bad.isEmpty()) Say(Words.NOTHING_IN_THE_WAY) else Say("${Words.inTheWay(bad.size)}:")
    bad.forEach { Warning(it) }
    good.forEach { Marked(Glyph.Ok, it.title, style = Type.body) }
}

/** How a test is going, in words. */
@Composable
fun Testing(model: Model) = Column(verticalArrangement = Arrangement.spacedBy(12.dp)) {
    val progress = model.progress
    val context = LocalContext.current
    var quiet by rememberSaveable(progress is Progress.Arrived) { mutableStateOf(false) }
    val words = Modifier.semantics { liveRegion = LiveRegionMode.Polite }
    when (progress) {
        null, Progress.Pairing -> {}
        is Progress.Sending -> Text(if (progress.lock) Words.LOCK_NOW else Words.WAITING_FOR_TEST, words, style = Type.strong)
        is Progress.Arrived -> if (quiet) {
            Marked(Glyph.Warn, "It arrived, but quietly", words)
            Say("It sounds at the volume of your alarms. Turn that up, then send another one.")
            Buttons {
                model.checks.find { it.id == "volume" }?.let { check -> Press(check.action) { context.open(check) } }
                Press(Words.SEND_TEST) { model.test(progress.page.server!!) }
            }
        } else {
            Marked(Glyph.Ok, Words.WORKS, words)
            Say(Words.WAS_IT_LOUD)
            Buttons {
                Press(Words.YES) { model.endTest() }
                Press(Words.NO) { quiet = true }
            }
        }
        is Progress.Nothing -> {
            Marked(Glyph.Stop, Words.NOTHING_ARRIVED, words)
            val other = model.pushApp?.takeIf { it != context.packageName }
            val name = other?.let(context.app.phone::nameOf)
            Say(if (name == null) Words.nothingArrived() else Words.nothingArrived("Check that this phone is online and that $name is running"))
            Buttons {
                other?.let(context.packageManager::getLaunchIntentForPackage)?.let { start -> Press("Open $name") { context.startActivity(start) } }
                Press(Words.SEND_TEST) { model.test(progress.server) }
            }
        }
        is Progress.Failed -> {
            Marked(Glyph.Stop, progress.trouble.message, words)
            progress.server?.let { Press(Words.SEND_TEST) { model.test(it) } }
        }
    }
}

/** One server: whose pages come from there and how, a test, and the way out. */
@Composable
fun ServerScreen(model: Model, id: String) {
    val state by model.state.collectAsStateWithLifecycle()
    val context = LocalContext.current
    val times = rememberTimes()
    val now = rememberNow(10_000)
    var asking by rememberSaveable { mutableStateOf(false) }
    var silent by rememberSaveable { mutableStateOf(false) }
    val server = state.server(id) ?: return model.home()
    val host = hostOf(server.address)
    Page {
        Title(host)
        Problem(model)
        Column {
            if (server.enabled) Say("${Words.pagesOf(server.owner)}.", color = colours.ink) else Say(Words.switchedOff(host), color = colours.ink)
            if (server.name.isNotEmpty()) Say("${Words.called(server.name)}.")
            if (server.urgentOnly) Say(Words.URGENT_ONLY)
            Fact("It last answered", times.moment(server.heardAt, now))
            server.note?.let { Fact("It said", it) }
        }
        if (model.progress == null) Press(Words.SEND_TEST) { model.test(id) } else Testing(model)
        Press(Words.OPEN_CONSOLE) { context.browse(server.address) }
        Section("How pages get here")
        Ways(model)
        Section(Words.UNPAIR)
        Say(Words.UNPAIR_MEANING)
        if (silent) {
            Say(Words.forgetMeaning(host), Modifier.semantics { liveRegion = LiveRegionMode.Assertive }, colours.ink)
            Press(Words.FORGET, look = ButtonLook.Danger) { model.forget(id) }
        }
        Buttons {
            Press(if (model.busy) "One moment…" else Words.UNPAIR, look = if (silent) ButtonLook.Plain else ButtonLook.Danger, enabled = !model.busy) { asking = true }
            Press("Back") { model.back() }
        }
    }
    if (asking) {
        AlertDialog(
            onDismissRequest = { asking = false },
            title = { Text(Words.unpairQuestion(host)) },
            text = { Text(Words.UNPAIR_MEANING) },
            confirmButton = {
                Press(Words.UNPAIR, look = ButtonLook.Danger) {
                    asking = false
                    model.unpair(id) { unreachable -> silent = unreachable }
                }
            },
            dismissButton = { Press(Words.CANCEL) { asking = false } },
        )
    }
}

@Composable
private fun Fact(name: String, value: String) = Column(Modifier.fillMaxWidth().padding(vertical = 6.dp).semantics(mergeDescendants = true) {}) {
    Text(name, color = colours.ink2, style = Type.small)
    Text(value.ifEmpty { "Not known" }, style = Type.body)
}

/** Google's service, or another app that brings messages. */
@Composable
private fun Ways(model: Model) = Column(Modifier.selectableGroup()) {
    val context = LocalContext.current
    model.pushApps.forEach { app ->
        val chosen = app == model.pushApp
        Row(
            Modifier.fillMaxWidth().selectable(chosen, enabled = !model.busy, role = Role.RadioButton) { if (!chosen) model.use(app) }.heightIn(min = 48.dp),
            verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            RadioButton(chosen, onClick = null)
            Text(context.app.phone.nameOf(app), style = Type.body)
        }
    }
    when {
        model.pushApps.isEmpty() -> Marked(Glyph.Stop, "Nothing on this phone brings messages. Install an app that supports UnifiedPush, such as ntfy.")
        model.pushApps.size == 1 && model.pushApp == context.packageName ->
            Say("Google carries them, but can't read them. If they shouldn't go through Google at all, install an app that supports UnifiedPush, such as ntfy, and choose it here.")
        else -> Say("Whoever carries them can't read them. This goes for all servers.")
    }
}

/** Opens the setting, or the app's own page in the settings on a phone that doesn't have that one. */
fun Context.open(check: Check) {
    try {
        startActivity(Intent(check.settings).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
    } catch (_: ActivityNotFoundException) {
        startActivity(Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, Uri.fromParts("package", packageName, null)).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
    }
}
