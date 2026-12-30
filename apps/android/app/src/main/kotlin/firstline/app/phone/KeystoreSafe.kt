package firstline.app.phone

import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import firstline.app.keep.Safe
import java.security.KeyStore
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

/** Seals with a key that stays in the phone's key store. It works on a locked phone, because pages come at night. */
class KeystoreSafe : Safe {
    override fun seal(open: ByteArray): ByteArray = Cipher.getInstance(CIPHER).run {
        init(Cipher.ENCRYPT_MODE, key() ?: makeKey())
        iv + doFinal(open)
    }

    override fun open(sealed: ByteArray): ByteArray = Cipher.getInstance(CIPHER).run {
        init(Cipher.DECRYPT_MODE, checkNotNull(key()) { "The key is gone." }, GCMParameterSpec(128, sealed, 0, IV))
        doFinal(sealed, IV, sealed.size - IV)
    }

    private fun key() = KeyStore.getInstance(STORE).run {
        load(null)
        getKey(NAME, null) as SecretKey?
    }

    private fun makeKey(): SecretKey = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, STORE).run {
        init(
            KeyGenParameterSpec.Builder(NAME, KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT)
                .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
                .setKeySize(256)
                .build(),
        )
        generateKey()
    }

    private companion object {
        const val STORE = "AndroidKeyStore"
        const val NAME = "state"
        const val CIPHER = "AES/GCM/NoPadding"
        const val IV = 12
    }
}
