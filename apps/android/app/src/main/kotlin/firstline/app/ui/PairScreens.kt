package firstline.app.ui

import android.Manifest
import android.app.NotificationManager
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
import firstline.app.Words
import firstline.app.contract.Link
import firstline.app.contract.hostOf
import firstline.app.keep.State

/** A phone that isn't paired yet. */
@Composable
fun StartScreen(model: Model, state: State) = Page {
    Title(Words.WELCOME_TITLE)
    if (state.lost) Marked(Glyph.Stop, "This phone lost its pairing, so it gets no pages. Pair it again.")
    Problem(model)
    Say(Words.WELCOME)
    Words.howToPair.forEachIndexed { i, step -> Say("${i + 1}. $step", color = colours.ink) }
    Press(Words.SCAN, look = ButtonLook.Primary) { model.go(Screen.Scan) }
    Press(Words.TYPE) { model.go(Screen.Type) }
    Say("If Firstline is open on this phone, press **open it from here** beside the code.")
    Privacy()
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
        Title(Words.SCAN)
        when {
            none -> Say(Words.NO_CAMERA)
            allowed -> {
                Say("Point the camera at the code in Firstline, under **On call > Channels**.")
                Box(Modifier.fillMaxWidth().heightIn(max = 480.dp).aspectRatio(1f).clip(RoundedCornerShape(4.dp)).semantics { contentDescription = "The camera's picture" }) {
                    Scanner(Modifier, onCode = model::link, onNoCamera = { none = true })
                }
            }
            else -> Say(Words.CAMERA_REFUSED)
        }
        Problem(model)
        Buttons {
            if (!allowed && !none) Press("Allow the camera", look = ButtonLook.Primary) { ask.launch(Manifest.permission.CAMERA) }
            Press(Words.TYPE) { model.go(Screen.Type) }
            Press(Words.CANCEL) { model.back() }
        }
    }
}

@Composable
fun TypeScreen(model: Model) {
    var address by rememberSaveable { mutableStateOf("") }
    var code by rememberSaveable { mutableStateOf("") }
    Page {
        Title(Words.TYPE)
        Say(Words.TYPE_HINT)
        Entry(Words.ADDRESS, address, KeyboardType.Uri, ImeAction.Next, onDone = {}) { address = it }
        Entry(Words.CODE, code, KeyboardType.Password, ImeAction.Done, onDone = { model.typed(address, code) }) { code = it }
        Problem(model)
        Buttons {
            Press(Words.NEXT, look = ButtonLook.Primary) { model.typed(address, code) }
            Press(Words.CANCEL) { model.back() }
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
        Title(Words.pairQuestion(hostOf(link.server)))
        Say(Words.PAIR_WARNING)
        if (before != null) Marked(Glyph.Warn, Words.pairedAlready(before.owner), style = Type.body)
        OutlinedTextField(name, { name = it }, Modifier.fillMaxWidth(), label = { Text(Words.PHONE_NAME) }, supportingText = { Text(Words.PHONE_NAME_HINT) }, singleLine = true, shape = RoundedCornerShape(4.dp), textStyle = Type.body)
        if (refused) Marked(Glyph.Stop, Words.NEEDS_NOTIFICATIONS)
        Buttons {
            Press(Words.GET_PAGES, look = ButtonLook.Primary) {
                when {
                    context.getSystemService(NotificationManager::class.java).areNotificationsEnabled() -> model.pair(link, name)
                    Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU -> ask.launch(Manifest.permission.POST_NOTIFICATIONS)
                    else -> refused = true
                }
            }
            if (refused) Press(Words.OPEN_SETTINGS) { context.open(model.checks.first()) }
            Press(Words.CANCEL) { model.home() }
        }
    }
}

@Composable
fun JoiningScreen(model: Model) = Page {
    val progress = model.progress
    if (progress is Progress.Pairing) {
        Title(Words.PAIRING)
        Say("This takes a few seconds.", Modifier.semantics { liveRegion = LiveRegionMode.Polite })
        return@Page
    }
    if (progress is Progress.Failed && progress.server == null) {
        Title("Not paired")
        Marked(Glyph.Stop, progress.trouble.message, Modifier.semantics { liveRegion = LiveRegionMode.Assertive })
        Buttons {
            if (progress.trouble.code) Press(Words.NEW_CODE, look = ButtonLook.Primary) {
                model.home()
                model.go(Screen.Scan)
            } else Press(Words.TRY_AGAIN, look = ButtonLook.Primary) { model.again() }
            Press(Words.CANCEL) { model.home() }
        }
        return@Page
    }
    Title("This phone is paired")
    Testing(model)
    Settings(model)
    Press(Words.DONE, look = ButtonLook.Primary) { model.home() }
}
