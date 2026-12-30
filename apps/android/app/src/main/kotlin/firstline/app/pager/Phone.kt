package firstline.app.pager

import kotlinx.coroutines.flow.Flow

/** What the app needs from the phone it runs on. The tests have one that writes down what happens. */
interface Phone {
    /** The app's version. */
    val version: String

    /** Puts a notice on the screen, in place of the one with the same tag. */
    fun show(notice: Notice)
    fun remove(tag: String)

    /** The tags of what's on the screen. */
    fun showing(): Set<String>

    /** Whether people see what's shown, and whether that's so for this category. */
    fun canShow(loud: Boolean): Boolean

    /** Asks the system to let the app work on a page for a few minutes, also in deep sleep and when it was stopped. */
    fun work(page: Int)

    /** Wakes the app at that time, or not at all. */
    fun wakeAt(time: Long?)

    /** Has the servers looked after at that time, or some minutes later. */
    fun lookAfterServersAt(time: Long?)

    /** Emits when the sound of another app's notification has ended ours. The system only plays one at a time. */
    val soundCut: Flow<Unit>

    /** Emits when the phone gets a network again. */
    val networkBack: Flow<Unit>

    /** Asks for a push address. False when nothing on this phone could bring messages. */
    fun register(instance: String, pushKey: String): Boolean

    /** Gives a push address back. */
    fun unregister(instance: String)
}
