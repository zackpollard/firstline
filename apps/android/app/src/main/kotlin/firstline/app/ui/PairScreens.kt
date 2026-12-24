package firstline.app.ui

import android.Manifest
import android.content.pm.PackageManager
import android.os.Build
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts.RequestPermission
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import firstline.app.contract.Link
import firstline.app.contract.hostOf
import firstline.app.keep.State

/** A phone that isn't paired yet. */
@Composable
fun StartScreen(model: Model, state: State) = Page {
    Title("Get your pages on this phone")
    if (state.lost) Marked(Glyph.Stop, "This phone lost its pairing, so it gets no pages. Pair it again.")
    Problem(model)
    Say("In Firstline, open **On call > Channels** and press **Pair a phone**. Then scan the code it shows.")
    Press("Scan the code", look = ButtonLook.Primary) { model.go(Screen.Scan) }
    Press("Type it in") { model.go(Screen.Type) }
    Say("If Firstline is open on this phone, press **open it from here** beside the code.")
}

/** What went wrong. A screen reader says it as soon as it's there. */
@Composable
fun Problem(model: Model) = Column(Modifier.semantics { liveRegion = LiveRegionMode.Assertive }) {
    model.problem?.let { Marked(Glyph.Stop, it) }
}

@Composable
fun Buttons(content: @Composable () -> Unit) =
    FlowRow(horizontalArrangement = Arrangement.spacedBy(10.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) { content() }

@Composable
fun ScanScreen(model: Model) {
    val context = LocalContext.current
    var allowed by remember { mutableStateOf(context.checkSelfPermission(Manifest.permission.CAMERA) == PackageManager.PERMISSION_GRANTED) }
    var refused by rememberSaveable { mutableStateOf(false) }
    var none by remember { mutableStateOf(false) }
    val ask = rememberLauncherForActivityResult(RequestPermission()) { yes ->
        allowed = yes
        refused = !yes
    }
    LaunchedEffect(Unit) { if (!allowed && !refused) ask.launch(Manifest.permission.CAMERA) }
    Page {
        Title("Scan the code")
        when {
            none -> Say("This phone has no camera that works. Type the code in instead.")
            allowed -> {
                Say("Point the camera at the code in Firstline, under **On call > Channels**.")
                Box(Modifier.fillMaxWidth().heightIn(max = 480.dp).aspectRatio(1f).clip(RoundedCornerShape(4.dp)).semantics { contentDescription = "The camera's picture" }) {
                    Scanner(Modifier, onCode = model::link, onNoCamera = { none = true })
                }
            }
            else -> Say("Firstline only uses the camera for this. Allow it, or type the code in instead.")
        }
        Problem(model)
        Buttons {
            if (!allowed && !none) Press("Allow the camera", look = ButtonLook.Primary) { ask.launch(Manifest.permission.CAMERA) }
            Press("Type it in") { model.go(Screen.Type) }
            Press("Cancel") { model.back() }
        }
    }
}

@Composable
fun TypeScreen(model: Model) {
    var address by rememberSaveable { mutableStateOf("") }
    var code by rememberSaveable { mutableStateOf("") }
    Page {
        Title("Type the code in")
        Say("Press **Can't scan it?** beside the code in Firstline to see both of these. You can also paste the whole link here.")
        Entry("Address", address, KeyboardType.Uri, ImeAction.Next, onDone = {}) { address = it }
        Entry("Code", code, KeyboardType.Password, ImeAction.Done, onDone = { model.typed(address, code) }) { code = it }
        Problem(model)
        Buttons {
            Press("Go on", look = ButtonLook.Primary) { model.typed(address, code) }
            Press("Cancel") { model.back() }
        }
    }
}

/** A field for one line. The keyboard neither corrects nor learns what's typed. */
@Composable
private fun Entry(label: String, value: String, keyboard: KeyboardType, action: ImeAction, onDone: () -> Unit, onChange: (String) -> Unit) = OutlinedTextField(
    value, onChange, Modifier.fillMaxWidth(), label = { Text(label) }, singleLine = true, shape = RoundedCornerShape(4.dp), textStyle = Type.body,
    keyboardOptions = KeyboardOptions(
        KeyboardCapitalization.None, autoCorrectEnabled = false, keyboardType = keyboard, imeAction = action,
    ),
    keyboardActions = KeyboardActions(onDone = { onDone() }),
)

@Composable
fun ConfirmScreen(model: Model, link: Link) {
    val state by model.state.collectAsStateWithLifecycle()
    val context = LocalContext.current
    var name by rememberSaveable { mutableStateOf(model.phoneName) }
    var refused by rememberSaveable { mutableStateOf(false) }
    val ask = rememberLauncherForActivityResult(RequestPermission()) { yes -> if (yes) model.pair(link, name) else refused = true }
    val before = state.servers.find { it.address == link.server }
    Page {
        Title("Get pages from ${hostOf(link.server)}?")
        Say("They can be loud, at night too. Only go on if you know this address and somebody just showed you the code.")
        if (before != null) {
            Marked(Glyph.Warn, "This phone is paired with it already${if (before.owner.isEmpty()) "" else ", for ${before.owner}"}. The new code takes its place.", style = Type.body)
        }
        OutlinedTextField(name, { name = it }, Modifier.fillMaxWidth(), label = { Text("Name of this phone in Firstline") }, singleLine = true, shape = RoundedCornerShape(4.dp), textStyle = Type.body)
        if (refused) Marked(Glyph.Stop, "Without notifications there's nothing to pair for. Allow them, then try again.")
        Buttons {
            Press("Get pages", look = ButtonLook.Primary) {
                val allowed = Build.VERSION.SDK_INT < Build.VERSION_CODES.TIRAMISU ||
                    context.checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) == PackageManager.PERMISSION_GRANTED
                if (allowed) model.pair(link, name) else ask.launch(Manifest.permission.POST_NOTIFICATIONS)
            }
            if (refused) Press("Open the settings") { context.open(model.checks.first()) }
            Press("Cancel") { model.home() }
        }
    }
}

@Composable
fun JoiningScreen(model: Model) = Page {
    val progress = model.progress
    if (progress is Progress.Pairing) {
        Title("Pairing")
        Say("This takes a few seconds.", Modifier.semantics { liveRegion = LiveRegionMode.Polite })
        return@Page
    }
    if (progress is Progress.Failed && progress.server == null) {
        Title("Not paired")
        Marked(Glyph.Stop, progress.trouble.message, Modifier.semantics { liveRegion = LiveRegionMode.Assertive })
        Buttons {
            if (progress.trouble.code) Press("Scan a new code", look = ButtonLook.Primary) {
                model.home()
                model.go(Screen.Scan)
            } else Press("Try again", look = ButtonLook.Primary) { model.again() }
            Press("Cancel") { model.home() }
        }
        return@Page
    }
    Title("This phone is paired")
    Testing(model)
    Settings(model)
    Press("Done", look = ButtonLook.Primary) { model.home() }
}
