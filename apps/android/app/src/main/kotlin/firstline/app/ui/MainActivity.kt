package firstline.app.ui

import android.content.Intent
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.BackHandler
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.activity.viewModels
import androidx.compose.runtime.Composable
import androidx.compose.runtime.saveable.rememberSaveableStateHolder
import androidx.lifecycle.compose.LifecycleResumeEffect

class MainActivity : ComponentActivity() {
    private val model: Model by viewModels()

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge()
        // After a turn of the phone the link was dealt with already.
        if (savedInstanceState == null) open(intent)
        setContent { Look { Screens(model) } }
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        open(intent)
    }

    private fun open(intent: Intent) {
        // Opened again from the list of recent apps, it has the old link once more.
        if (intent.flags and Intent.FLAG_ACTIVITY_LAUNCHED_FROM_HISTORY == 0) intent.dataString?.let(model::link)
    }
}

@Composable
private fun Screens(model: Model) {
    LifecycleResumeEffect(model) {
        model.opened()
        onPauseOrDispose {}
    }
    BackHandler(enabled = model.screens.size > 1) { model.back() }
    // Whoever comes back to the list finds it where they left it.
    val places = rememberSaveableStateHolder()
    when (val screen = model.screens.last()) {
        Screen.Home -> places.SaveableStateProvider("home") { HomeScreen(model) }
        Screen.Scan -> ScanScreen(model)
        Screen.Type -> TypeScreen(model)
        is Screen.Confirm -> ConfirmScreen(model, screen.link)
        Screen.Joining -> JoiningScreen(model)
        Screen.Night -> NightScreen(model)
        is Screen.Paired -> ServerScreen(model, screen.server)
    }
}
