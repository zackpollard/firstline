package firstline.app.ui

import android.text.format.DateFormat
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.WindowInsetsSides
import androidx.compose.foundation.layout.asPaddingValues
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.only
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import firstline.app.Words
import firstline.app.contract.Message
import firstline.app.contract.hostOf
import firstline.app.keep.Outcome
import firstline.app.keep.Page
import firstline.app.keep.Server
import firstline.app.keep.State
import firstline.app.pager.LATE
import firstline.app.pager.says
import firstline.app.phone.Check
import firstline.app.phone.browse
import java.time.ZoneId
import kotlin.time.Duration.Companion.days
import kotlin.time.Duration.Companion.minutes
import kotlinx.coroutines.delay

/** How many pages there are before somebody asks for the rest. */
private const val FEW = 5

/** The time, for words like “3 minutes”. */
@Composable
fun rememberNow(every: Long = 1_000): Long {
    var now by remember { mutableLongStateOf(System.currentTimeMillis()) }
    LaunchedEffect(every) {
        while (true) {
            delay(every)
            now = System.currentTimeMillis()
        }
    }
    return now
}

@Composable
fun rememberTimes(): Times {
    val context = LocalContext.current
    return Times(ZoneId.systemDefault(), DateFormat.is24HourFormat(context))
}

@Composable
fun HomeScreen(model: Model) {
    val state by model.state.collectAsStateWithLifecycle()
    if (state.servers.isEmpty()) return StartScreen(model, state)
    val now = rememberNow()
    val times = rememberTimes()
    var all by rememberSaveable { mutableStateOf(false) }
    val pages = state.pages.filterIndexed { i, page -> all || i < FEW || state.asks(page, now) }
    LazyColumn(Modifier.fillMaxSize(), contentPadding = WindowInsets.safeDrawing.only(WindowInsetsSides.Horizontal + WindowInsetsSides.Bottom).asPaddingValues(), horizontalAlignment = Alignment.CenterHorizontally) {
        item { Narrow(top = 20) { Head(model, state) } }
        item { Narrow(top = 24) { Section(Words.PAGES) } }
        if (state.pages.isEmpty()) item { Narrow(top = 4) { Say("**${Words.NO_PAGES}.** ${Words.NO_PAGES_MEANING}") } }
        items(pages, key = { it.number }) { page ->
            Narrow { PageRow(page, state, times, now, { model.acknowledge(page) }, { model.opened(page) }) }
        }
        if (pages.size < state.pages.size) item { Narrow(top = 14) { Press("Show all ${state.pages.size} pages") { all = true } } }
        item { Narrow(top = 24) { Section(Words.THIS_PHONE) } }
        items(state.servers, key = { it.id }) { server ->
            Narrow { Way(hostOf(server.address), describe(server, state, times, now)) { model.go(Screen.Paired(server.id)) } }
        }
        item {
            Narrow(bottom = 24) {
                val open = model.checks.count { !it.good }
                Way(Words.NIGHT, if (open == 0) Words.NOTHING_IN_THE_WAY else "${Words.inTheWay(open)}.") { model.go(Screen.Night) }
                Way(Words.PAIR_ANOTHER, "Or with the same one, for somebody else.") { model.go(Screen.Scan) }
                Privacy()
            }
        }
    }
}

@Composable
fun Privacy() {
    val context = LocalContext.current
    Press("Privacy policy") { context.browse("https://github.com/zackpollard/firstline/blob/main/docs/privacy.md") }
}

@Composable
private fun Narrow(top: Int = 0, bottom: Int = 0, content: @Composable () -> Unit) =
    Column(Modifier.widthIn(max = 600.dp).fillMaxWidth().padding(PaddingValues(20.dp, top.dp, 20.dp, bottom.dp))) { content() }

/** Whether this phone gets pages, and what's in the way of it. */
@Composable
private fun Head(model: Model, state: State) = Column(verticalArrangement = Arrangement.spacedBy(12.dp)) {
    val grave = model.checks.any { !it.good && it.grave }
    val off = state.servers.filter { !it.enabled }
    val owners = state.servers.filter { it.enabled }.map { it.owner }.filter { it.isNotEmpty() }.distinct()
    Title("Firstline")
    Problem(model)
    when {
        grave || off.size == state.servers.size -> Marked(Glyph.Stop, "This phone gets no pages")
        state.servers.any { it.enabled && state.isDeaf(it) } -> Marked(Glyph.Warn, "Pages may not arrive")
        else -> Marked(Glyph.Ok, if (owners.isEmpty()) "This phone gets your pages" else "This phone gets ${owners.joinToString(" and ")}'s pages")
    }
    model.warnings.forEach { check ->
        Warning(check, onPutAside = { model.putAside(check) }.takeUnless { check.grave })
    }
    off.forEach { server -> Say(Words.switchedOff(hostOf(server.address))) }
}

@Composable
fun Warning(check: Check, onPutAside: (() -> Unit)? = null) {
    val context = LocalContext.current
    Column(
        Modifier.fillMaxWidth().background(if (check.grave) colours.badSoft else colours.warnSoft, RoundedCornerShape(4.dp)).padding(14.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Marked(if (check.grave) Glyph.Stop else Glyph.Warn, check.title)
        Say(check.why, color = colours.ink)
        FlowRow(horizontalArrangement = Arrangement.spacedBy(10.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
            Press(check.action) { context.open(check) }
            if (onPutAside != null) Press(Words.LEAVE_IT, onClick = onPutAside)
        }
    }
}

@Composable
private fun PageRow(page: Page, state: State, times: Times, now: Long, onAcknowledge: () -> Unit, onOpen: () -> Unit) {
    val context = LocalContext.current
    var whole by rememberSaveable(page.number) { mutableStateOf(false) }
    var cut by remember(page.number) { mutableStateOf(false) }
    val server = page.server?.let(state::server)
    Column(Modifier.padding(vertical = 14.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
        Text(
            listOfNotNull(times.moment(page.message.sentAt ?: page.arrivedAt, now), server?.takeIf { state.servers.size > 1 }?.let { hostOf(it.address) }).joinToString(" · "),
            color = colours.ink2, style = Type.small,
        )
        Text(page.message.title, style = Type.strong)
        val unreadable = page.message == Message.unreadable
        if (unreadable) Say(Words.UNREADABLE) else if (page.message.body.isNotEmpty()) {
            Text(
                page.message.body,
                if (cut || whole) Modifier.clickable(onClickLabel = if (whole) "Show less" else "Show all of it") { whole = !whole } else Modifier,
                style = Type.body, maxLines = if (whole) Int.MAX_VALUE else 3, overflow = TextOverflow.Ellipsis, onTextLayout = { cut = it.hasVisualOverflow },
            )
        }
        times.late(page, now)?.let { Marked(Glyph.Warn, it, style = Type.small) }
        Column(Modifier.semantics { liveRegion = LiveRegionMode.Polite }) {
            when {
                page.pressedAt != null -> Say(if (now - page.pressedAt < LATE) Words.ACKNOWLEDGING else Words.NOT_YET)
                page.outcome?.kind == Outcome.Kind.Acknowledged -> Marked(Glyph.Ok, page.outcome.says(), style = Type.body)
                page.outcome?.kind == Outcome.Kind.Ended -> Marked(Glyph.Hold, page.outcome.says(), style = Type.body)
                page.outcome != null -> Marked(Glyph.Stop, "${Words.NOT_ACKNOWLEDGED}. ${page.outcome.says()}", style = Type.body)
            }
        }
        val waits = state.asks(page, now) && page.pressedAt == null
        val url = page.message.url ?: server?.address
        if (waits || unreadable || page.message.url != null) {
            FlowRow(Modifier.padding(top = 4.dp), horizontalArrangement = Arrangement.spacedBy(10.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
                if (waits) Press(if (page.outcome == null) Words.ACKNOWLEDGE else Words.TRY_AGAIN, look = ButtonLook.Call, about = page.message.title, onClick = onAcknowledge)
                if (url != null) {
                    Press(if (unreadable) Words.OPEN_CONSOLE else Words.OPEN, about = page.message.title) {
                        onOpen()
                        context.browse(url)
                    }
                }
            }
        }
    }
    Rule()
}

/** What's worth saying about a server in one line. */
private fun describe(server: Server, state: State, times: Times, now: Long): String {
    return when {
        !server.enabled -> Words.switchedOff(hostOf(server.address))
        state.isDeaf(server) -> "${Words.MAY_NOT_ARRIVE} Nothing brings them to this phone just now."
        server.coming != null && now - server.askedAt > 1.minutes.inWholeMilliseconds -> "${Words.MAY_NOT_ARRIVE} The phone is trying to get a new address for them."
        server.note != null -> server.note
        now - server.heardAt > 3.days.inWholeMilliseconds -> Words.silent(times.moment(server.heardAt, now))
        else -> listOfNotNull(Words.pagesOf(server.owner) + ".", Words.URGENT_ONLY.takeIf { server.urgentOnly }).joinToString(" ")
    }
}

/** A row that leads somewhere. */
@Composable
fun Way(title: String, text: String, onClick: () -> Unit) {
    Row(
        Modifier.fillMaxWidth().clickable(role = Role.Button, onClick = onClick).heightIn(min = 56.dp).padding(vertical = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Column(Modifier.weight(1f)) {
            Text(title, style = Type.strong)
            Say(text)
        }
        Text("›", Modifier.padding(start = 12.dp).clearAndSetSemantics {}, color = colours.ink2, style = Type.section)
    }
    Rule()
}
