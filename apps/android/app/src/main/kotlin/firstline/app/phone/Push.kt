package firstline.app.phone

import android.content.Context
import android.content.Intent
import firstline.app.app
import firstline.app.contract.unseal
import firstline.app.keep.Store
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import org.unifiedpush.android.connector.FailedReason
import org.unifiedpush.android.connector.MessagingReceiver
import org.unifiedpush.android.connector.data.PublicKeySet
import org.unifiedpush.android.connector.data.PushEndpoint
import org.unifiedpush.android.connector.data.PushMessage
import org.unifiedpush.android.connector.keys.KeyManager

/**
 * What the UnifiedPush library brings.
 *
 * The library would rather have a service. With one, Android counts the message as dealt with before the
 * service has seen it, and can put the app to sleep in between. A receiver keeps the phone awake until the
 * page is on the screen, and it can have [PushKeys].
 */
class Push : MessagingReceiver() {
    override fun getKeyManager(context: Context): KeyManager = context.app.pushKeys

    override fun onReceive(context: Context, intent: Intent) {
        val pending = goAsync()
        context.app.scope.launch(Dispatchers.IO) {
            try {
                super.onReceive(context, intent)
            } finally {
                pending.finish()
            }
        }
    }

    override fun onMessage(context: Context, message: PushMessage, instance: String) = runBlocking {
        context.app.pages.arrived(instance, if (message.decrypted) message.content.decodeToString() else null)
    }

    override fun onNewEndpoint(context: Context, endpoint: PushEndpoint, instance: String) = context.app.servers.gotAddress(instance, endpoint.url)

    override fun onRegistrationFailed(context: Context, reason: FailedReason, instance: String) =
        context.app.servers.gotNoAddress(instance, reason.name)

    override fun onUnregistered(context: Context, instance: String) = context.app.servers.lostAddress(instance)

    override fun onTempUnavailable(context: Context, instance: String) = context.app.servers.offline(instance)
}

/** Keeps the keys with everything else that the app remembers, and opens messages with them. */
class PushKeys(private val store: Store) : KeyManager {
    /** Null when it can't be opened, whatever the reason. That's still a page, and it's shown. */
    override fun decrypt(instance: String, sealed: ByteArray): ByteArray? =
        try {
            store.now.registration(instance)?.let { unseal(sealed, it.keys) }
        } catch (_: Exception) {
            null
        }

    // Every registration has its keys before the library hears of it.
    override fun generate(instance: String) = Unit

    override fun exists(instance: String) = store.now.registration(instance) != null

    override fun getPublicKeySet(instance: String) = store.now.registration(instance)?.keys?.let { PublicKeySet(it.public, it.auth) }

    // The library only deletes keys when an address is given back or lost, and both have the store changed anyway.
    override fun delete(instance: String) = Unit
}
