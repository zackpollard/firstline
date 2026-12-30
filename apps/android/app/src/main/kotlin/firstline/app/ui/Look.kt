package firstline.app.ui

import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.WindowInsetsSides
import androidx.compose.foundation.layout.only
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.Typography
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.PathFillType
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.graphics.vector.addPathNodes
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.ExperimentalTextApi
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.Font
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontVariation
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import firstline.app.R

/**
 * The console's colours, from web/src/app.css, with the same names. The one rule that matters: `call`
 * means "this needs you". Nothing else is orange.
 */
@Immutable
data class Colours(
    val ground: Color,
    val surface: Color,
    val line: Color,
    val lineStrong: Color,
    val ink: Color,
    val ink2: Color,
    val call: Color,
    val onCall: Color,
    val ok: Color,
    val warn: Color,
    val warnSoft: Color,
    val bad: Color,
    val onBad: Color,
    val badText: Color,
    val badSoft: Color,
    val idle: Color,
)

private val light = Colours(
    ground = Color(0xfff1f3f3), surface = Color(0xffffffff), line = Color(0xffd0d7d8), lineStrong = Color(0xff818d91),
    ink = Color(0xff12181a), ink2 = Color(0xff414c50), call = Color(0xffcf430d), onCall = Color(0xffffffff),
    ok = Color(0xff0e8474), warn = Color(0xffdd9d00), warnSoft = Color(0xfff7e6b8),
    bad = Color(0xffb90f42), onBad = Color(0xffffffff), badText = Color(0xffa30c39), badSoft = Color(0xfff7d9e1), idle = Color(0xff7a868a),
)
private val dark = Colours(
    ground = Color(0xff111517), surface = Color(0xff1a2023), line = Color(0xff2b3438), lineStrong = Color(0xff5f6d72),
    ink = Color(0xffebefef), ink2 = Color(0xffb4bfc1), call = Color(0xfff4611c), onCall = Color(0xff190a02),
    ok = Color(0xff35ab98), warn = Color(0xffebb020), warnSoft = Color(0xff382c0b),
    bad = Color(0xffea3f68), onBad = Color(0xff1d0209), badText = Color(0xffff90a8), badSoft = Color(0xff431626), idle = Color(0xff7f8c91),
)

private val LocalColours = staticCompositionLocalOf { light }
val colours: Colours @Composable get() = LocalColours.current

@OptIn(ExperimentalTextApi::class)
private fun atkinson(weight: FontWeight) = Font(R.font.atkinson_hyperlegible_next, weight, variationSettings = FontVariation.Settings(FontVariation.weight(weight.weight)))

private val sans = FontFamily(atkinson(FontWeight.Normal), atkinson(FontWeight.SemiBold))

/** Condensed lettering for headings. */
private val sign = FontFamily(Font(R.font.barlow_condensed_semibold, FontWeight.SemiBold))

object Type {
    val title = TextStyle(fontFamily = sign, fontWeight = FontWeight.SemiBold, fontSize = 32.sp, lineHeight = 34.sp)
    val section = TextStyle(fontFamily = sign, fontWeight = FontWeight.SemiBold, fontSize = 23.sp, lineHeight = 27.sp)
    val body = TextStyle(fontFamily = sans, fontSize = 16.sp, lineHeight = 24.sp)
    val strong = body.copy(fontWeight = FontWeight.SemiBold)
    val small = body.copy(fontSize = 14.sp, lineHeight = 20.sp)
}

@Composable
fun Look(content: @Composable () -> Unit) {
    val now = if (isSystemInDarkTheme()) dark else light
    val base = if (isSystemInDarkTheme()) darkColorScheme() else lightColorScheme()
    CompositionLocalProvider(LocalColours provides now) {
        MaterialTheme(
            // For the few things that Material draws itself: text fields, dialogs and the ripple.
            colorScheme = base.copy(
                primary = now.ink, onPrimary = now.ground, background = now.ground, onBackground = now.ink, surface = now.ground, onSurface = now.ink,
                onSurfaceVariant = now.ink2, surfaceContainerHigh = now.surface, surfaceContainerHighest = now.surface, outline = now.lineStrong,
                outlineVariant = now.line, error = now.bad, onError = now.onBad,
            ),
            typography = Typography().run { copy(bodyLarge = Type.body, bodyMedium = Type.body, bodySmall = Type.small, headlineSmall = Type.section, labelLarge = Type.strong) },
        ) {
            Surface(Modifier.fillMaxSize(), color = now.ground, contentColor = now.ink) {
                // What scrolls goes under the bar at the bottom, but not behind the clock.
                Box(Modifier.windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Top))) { content() }
            }
        }
    }
}

/** A screen that scrolls. Its text stays narrow enough to read on a tablet. */
@Composable
fun Page(content: @Composable ColumnScope.() -> Unit) {
    Column(Modifier.fillMaxSize().verticalScroll(rememberScrollState()).windowInsetsPadding(WindowInsets.safeDrawing), horizontalAlignment = Alignment.CenterHorizontally) {
        Column(Modifier.widthIn(max = 600.dp).fillMaxWidth().padding(20.dp), verticalArrangement = Arrangement.spacedBy(16.dp), content = content)
    }
}

@Composable
fun Title(text: String, modifier: Modifier = Modifier) = Text(text, modifier.semantics { heading() }, style = Type.title)

/** The heading of a part of a screen, under a heavy rule. */
@Composable
fun Section(text: String) = Column {
    HorizontalDivider(thickness = 2.dp, color = colours.ink)
    Text(text, Modifier.padding(top = 10.dp).semantics { heading() }, style = Type.section)
}

@Composable
fun Rule() = HorizontalDivider(color = colours.line)

/** A paragraph. What's between two ** is the name of something on a screen, and stands out. */
@Composable
fun Say(text: String, modifier: Modifier = Modifier, color: Color = colours.ink2) = Text(
    buildAnnotatedString {
        text.split("**").forEachIndexed { i, part -> if (i % 2 == 0) append(part) else withStyle(SpanStyle(colours.ink, fontWeight = FontWeight.SemiBold)) { append(part) } }
    },
    modifier, color = color, style = Type.body,
)

enum class ButtonLook { Primary, Plain, Danger, Call }

/** A button. In a list, [about] tells somebody who can't see it which thing it's for. */
@Composable
fun Press(text: String, modifier: Modifier = Modifier, look: ButtonLook = ButtonLook.Plain, enabled: Boolean = true, about: String? = null, onClick: () -> Unit) {
    val (ground, ink) = when (look) {
        ButtonLook.Primary -> colours.ink to colours.ground
        ButtonLook.Plain -> colours.surface to colours.ink
        ButtonLook.Danger -> colours.bad to colours.onBad
        ButtonLook.Call -> colours.call to colours.onCall
    }
    Button(
        onClick, modifier.heightIn(min = 48.dp), enabled, RoundedCornerShape(4.dp),
        ButtonDefaults.buttonColors(ground, ink, ground.copy(alpha = 0.5f), ink.copy(alpha = 0.7f)),
        border = if (look == ButtonLook.Plain) BorderStroke(1.dp, colours.lineStrong) else null,
        contentPadding = PaddingValues(horizontal = 16.dp, vertical = 10.dp),
    ) { Text(text, if (about == null) Modifier else Modifier.semantics { contentDescription = "$text: $about" }, style = Type.strong) }
}

/** The console's shapes for how something is. The colour is never the only sign, and there are always words beside them. */
enum class Glyph(path: String) {
    Ok("M8 1a7 7 0 1 0 0 14A7 7 0 0 0 8 1ZM6.9 11.4 3.7 8.2l1.3-1.3 1.9 1.9 4.1-4.1L12.3 6Z"),
    Warn("M8 .9 15.6 14.5H.4ZM7.1 5.7h1.8v4.4H7.1Zm0 5.4h1.8v1.8H7.1Z"),
    Stop("M4.9.7h6.2l4.2 4.2v6.2l-4.2 4.2H4.9L.7 11.1V4.9ZM3.9 6.9v2.2h8.2V6.9Z"),
    Hold("M8 1a7 7 0 1 0 0 14A7 7 0 0 0 8 1ZM5.4 5h1.8v6H5.4Zm3.4 0h1.8v6H8.8Z"),
    ;

    val image = ImageVector.Builder(name, 16.dp, 16.dp, 16f, 16f)
        .addPath(addPathNodes(path), PathFillType.EvenOdd, fill = SolidColor(Color.Black)).build()
}

@Composable
fun Mark(glyph: Glyph, modifier: Modifier = Modifier, size: Dp = 18.dp) = Icon(
    glyph.image, contentDescription = null, modifier.size(size),
    tint = when (glyph) {
        Glyph.Ok -> colours.ok
        Glyph.Warn -> colours.warn
        Glyph.Stop -> colours.bad
        Glyph.Hold -> colours.idle
    },
)

/** A line of text with its mark in front. */
@Composable
fun Marked(glyph: Glyph, text: String, modifier: Modifier = Modifier, style: TextStyle = Type.strong) =
    Row(modifier, horizontalArrangement = Arrangement.spacedBy(10.dp)) {
        // As large as the letters are, so it stays in the middle of the first line.
        with(LocalDensity.current) { Mark(glyph, Modifier.padding(top = 3.sp.toDp()), 18.sp.toDp()) }
        Text(text, style = style)
    }
