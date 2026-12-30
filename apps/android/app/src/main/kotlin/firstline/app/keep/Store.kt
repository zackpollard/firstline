package firstline.app.keep

import java.io.File
import java.io.FileOutputStream
import java.nio.file.Files
import java.nio.file.StandardCopyOption.ATOMIC_MOVE
import java.nio.file.StandardCopyOption.REPLACE_EXISTING
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.serialization.json.Json

/** Seals the file with a key that never leaves the phone. */
interface Safe {
    fun seal(open: ByteArray): ByteArray
    fun open(sealed: ByteArray): ByteArray
}

/**
 * Keeps what the app remembers in one sealed file. It's a few hundred kilobytes at most, so it's always written whole.
 *
 * When that fails, for example because the phone is full, the app goes on with what it has in memory: a page has
 * to be shown and acknowledged all the same.
 */
class Store(private val file: File, private val safe: Safe) {
    private val json = Json { ignoreUnknownKeys = true }

    /** What couldn't be opened. A key store that fails today can work tomorrow, so it stays until the phone is paired again. */
    private val aside = File(file.path + ".aside")
    private val current = MutableStateFlow(read())
    val state: StateFlow<State> = current.asStateFlow()
    val now: State get() = current.value

    /** What's in memory is in the file too. If not, a restart forgets it. */
    @Volatile
    var saved = true
        private set

    /** Changes what's remembered, and tries to have it in the file when this returns. Never call the UnifiedPush library in [change]: it asks this store back. */
    @Synchronized
    fun update(change: (State) -> State): State {
        val was = current.value
        val next = change(was)
        if (next != was || !saved) {
            current.value = next
            saved = write(next)
            if (saved && was.lost && !next.lost) aside.delete()
        }
        return next
    }

    /** Looks once more at what couldn't be opened, for as long as the phone isn't paired again. */
    fun recover() {
        if (!now.lost) return
        val before = open(aside) ?: return
        update { state -> if (state.lost) before.copy(lost = false, pages = state.pages + before.pages) else state }
    }

    /** Tries again if the last change isn't in the file yet, and says whether it is now. */
    fun save(): Boolean {
        update { it }
        return saved
    }

    private fun write(state: State): Boolean {
        val fresh = File(file.path + ".new")
        return try {
            FileOutputStream(fresh).use {
                it.write(safe.seal(json.encodeToString(state).toByteArray()))
                it.fd.sync()
            }
            Files.move(fresh.toPath(), file.toPath(), REPLACE_EXISTING, ATOMIC_MOVE)
            true
        } catch (_: Exception) {
            // There's no room, or the key store fails. The file is still the last one that worked, and the next change tries again.
            fresh.delete()
            false
        }
    }

    private fun read(): State {
        val state = patiently(file)
        if (state != null && !state.lost) {
            aside.delete()
            return state
        }
        patiently(aside)?.let { return it }
        if (state != null) return state
        if (!file.exists() && !aside.exists()) return State()
        // Either the key store fails for longer, or the key is gone and this is noise. The first one that was put aside is the
        // one with the pairings: the app has begun anew since.
        if (aside.exists()) file.delete() else file.renameTo(aside)
        return State(lost = true, next = afresh())
    }

    private fun patiently(from: File): State? {
        if (!from.exists()) return null
        // A key store that's busy can fail and work a moment later.
        repeat(TRIES) { open(from)?.let { return it } ?: Thread.sleep(200) }
        return null
    }

    private fun open(from: File): State? = try {
        json.decodeFromString<State>(safe.open(from.readBytes()).decodeToString())
    } catch (_: Exception) {
        null
    }

    /** Where the numbers of pages go on when nobody knows which there were. The ones from before may come back. */
    private fun afresh() = (System.currentTimeMillis() / 1000).toInt()

    private companion object {
        const val TRIES = 3
    }
}
