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
import firstline.app.app
import firstline.app.contract.hostOf
import firstline.app.phone.Check
import firstline.app.phone.browse

/** Which of the phone's settings would keep somebody asleep, and a test that says whether one does. */
@Composable
fun NightScreen(model: Model) {
    val state by model.state.collectAsStateWithLifecycle()
    Page {
        Title("Will it wake you?")
        Settings(model)
        Section("Try it")
        Say("Switch the phone to silent, press this button and lock the phone. The test comes 5 seconds later, like an urgent page and just as loud. It pages nobody else.")
        if (model.progress == null) {
            Buttons {
                state.servers.forEach { server ->
                    Press(if (state.servers.size == 1) "Send a test" else "Send a test from ${hostOf(server.address)}", look = ButtonLook.Primary) { model.test(server.id, lock = true) }
                }
            }
        } else {
            Testing(model)
        }
        Say("A phone that has been lying still for an hour or two sleeps deeper than one you've just locked. In Firstline, press **Night** beside this phone and then **Page me in 2 hours**, to find out what a page does then.")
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
    if (bad.isEmpty()) Say("Nothing on this phone is in the way of a page.") else Say("These settings of the phone would keep a page quiet:")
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
        is Progress.Sending -> {
            Text(if (progress.lock) "Lock the phone now" else "Waiting for the test", words, style = Type.strong)
            Say(if (progress.lock) "The test comes in 5 seconds." else "Firstline sends it now. It takes a few seconds.")
        }
        is Progress.Arrived -> if (quiet) {
            Marked(Glyph.Warn, "It arrived, but quietly", words)
            Say("It sounds at the volume of your alarms. Turn that up, then send another test.")
            Buttons {
                model.checks.find { it.id == "volume" }?.let { check -> Press(check.action) { context.open(check) } }
                Press("Send another test") { model.test(progress.page.server!!) }
            }
        } else {
            Marked(Glyph.Ok, "It works. The test is here", words)
            Say("Was it loud?")
            Buttons {
                Press("Yes") { model.endTest() }
                Press("No") { quiet = true }
            }
        }
        is Progress.Nothing -> {
            Marked(Glyph.Stop, "Nothing arrived", words)
            val other = model.pushApp?.takeIf { it != context.packageName }
            val name = other?.let(context.app.phone::nameOf)
            val todo = if (name == null) "Check that this phone is online, then send another one." else "Check that this phone is online and open $name, which may not be running. Then send another one."
            Say("Firstline sent the test 30 seconds ago. $todo If that doesn't arrive either, no page will.")
            Buttons {
                other?.let(context.packageManager::getLaunchIntentForPackage)?.let { start -> Press("Open $name") { context.startActivity(start) } }
                Press("Send another test") { model.test(progress.server) }
            }
        }
        is Progress.Failed -> {
            Marked(Glyph.Stop, progress.trouble.message, words)
            progress.server?.let { Press("Send another test") { model.test(it) } }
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
            Fact("Pages of", server.owner)
            Fact("This phone is called", server.name)
            Fact("What it gets", if (!server.enabled) "Nothing. It's switched off there." else if (server.urgentOnly) "Only urgent pages" else "Every page")
            Fact("It last answered", times.moment(server.heardAt, now))
            server.note?.let { Fact("It said", it) }
        }
        if (model.progress == null) Press("Send a test") { model.test(id) } else Testing(model)
        Press("Open Firstline") { context.browse(server.address) }
        Section("How pages get here")
        Ways(model)
        Section("Unpair")
        Say("This phone then gets no more pages from $host, and forgets the ones it has.")
        if (silent) {
            Marked(Glyph.Stop, "$host doesn't answer, so this phone is still paired", Modifier.semantics { liveRegion = LiveRegionMode.Assertive })
            Say("It can also forget $host without telling it. Then delete this phone there too, under **On call > Channels**.")
            Press("Forget it anyway", look = ButtonLook.Danger) { model.forget(id) }
        }
        Buttons {
            Press(if (model.busy) "One moment…" else "Unpair this phone", look = if (silent) ButtonLook.Plain else ButtonLook.Danger, enabled = !model.busy) { asking = true }
            Press("Back") { model.back() }
        }
    }
    if (asking) {
        AlertDialog(
            onDismissRequest = { asking = false },
            title = { Text("Unpair this phone from $host?") },
            text = { Text("No page from there will reach it any more. To pair it again, you need a new code.") },
            confirmButton = {
                Press("Unpair", look = ButtonLook.Danger) {
                    asking = false
                    model.unpair(id) { unreachable -> silent = unreachable }
                }
            },
            dismissButton = { Press("Cancel") { asking = false } },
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
