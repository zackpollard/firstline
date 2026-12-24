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

/** Keeps what the app remembers in one sealed file. It's a few hundred kilobytes at most, so it's always written whole. */
class Store(private val file: File, private val safe: Safe) {
    private val json = Json { ignoreUnknownKeys = true }
    private val current = MutableStateFlow(read())
    val state: StateFlow<State> = current.asStateFlow()
    val now: State get() = current.value

    /** Changes what's remembered. It's in the file when this returns. Never call the UnifiedPush library in [change]: it asks this store back. */
    @Synchronized
    fun update(change: (State) -> State): State {
        val next = change(current.value)
        if (next != current.value) {
            write(next)
            current.value = next
        }
        return next
    }

    private fun write(state: State) {
        val fresh = File(file.path + ".new")
        FileOutputStream(fresh).use {
            it.write(safe.seal(json.encodeToString(state).toByteArray()))
            it.fd.sync()
        }
        Files.move(fresh.toPath(), file.toPath(), REPLACE_EXISTING, ATOMIC_MOVE)
    }

    private fun read(): State {
        if (!file.exists()) return State()
        repeat(TRIES) {
            // A key store that's busy can fail and work a moment later.
            try {
                return json.decodeFromString<State>(safe.open(file.readBytes()).decodeToString())
            } catch (_: Exception) {
                Thread.sleep(200)
            }
        }
        // Without the key this is noise, and the phone has to be paired again.
        file.delete()
        return State(lost = true)
    }

    private companion object {
        const val TRIES = 3
    }
}
