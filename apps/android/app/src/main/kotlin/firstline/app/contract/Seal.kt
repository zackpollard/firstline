package firstline.app.contract

import java.math.BigInteger
import java.nio.ByteBuffer
import java.security.AlgorithmParameters
import java.security.GeneralSecurityException
import java.security.KeyFactory
import java.security.KeyPairGenerator
import java.security.SecureRandom
import java.security.interfaces.ECPrivateKey
import java.security.interfaces.ECPublicKey
import java.security.spec.ECFieldFp
import java.security.spec.ECGenParameterSpec
import java.security.spec.ECParameterSpec
import java.security.spec.ECPoint
import java.security.spec.ECPrivateKeySpec
import java.security.spec.ECPublicKeySpec
import java.util.Base64
import javax.crypto.Cipher
import javax.crypto.KeyAgreement
import javax.crypto.Mac
import javax.crypto.spec.GCMParameterSpec
import javax.crypto.spec.SecretKeySpec
import kotlinx.serialization.Serializable

/** What messages for this phone are sealed with. All three are base64url without padding, as in docs/apps.md. */
@Serializable
data class Keys(val private: String, val public: String, val auth: String) {
    /** The keys are never part of a log or an error by accident. */
    override fun toString() = "Keys"

    companion object {
        fun new(): Keys {
            val pair = KeyPairGenerator.getInstance("EC").run {
                initialize(ECGenParameterSpec("secp256r1"))
                generateKeyPair()
            }
            val auth = ByteArray(16).also(SecureRandom()::nextBytes)
            return Keys(fixed((pair.private as ECPrivateKey).s).base64(), bytes((pair.public as ECPublicKey).w).base64(), auth.base64())
        }
    }
}

fun ByteArray.base64(): String = Base64.getUrlEncoder().withoutPadding().encodeToString(this)

fun String.unbase64(): ByteArray = Base64.getUrlDecoder().decode(this)

private const val SALT = 16
private const val POINT = 65
private const val HEADER = SALT + 4 + 1

/**
 * Opens a message: one record of RFC 8188, sealed for this phone by RFC 8291. It does this itself because
 * the UnifiedPush library drops a message without a word when the phone's key store fails in a way that it
 * didn't expect, and a page that can't be read still has to be shown.
 */
fun unseal(sealed: ByteArray, keys: Keys): ByteArray {
    if (sealed.size <= HEADER || sealed[HEADER - 1].toInt() != POINT || sealed.size < HEADER + POINT) {
        throw GeneralSecurityException("It isn't a sealed message.")
    }
    val salt = sealed.copyOf(SALT)
    val record = ByteBuffer.wrap(sealed, SALT, 4).int.toUInt()
    val theirs = sealed.copyOfRange(HEADER, HEADER + POINT)
    val rest = sealed.copyOfRange(HEADER + POINT, sealed.size)
    if (rest.size.toUInt() > record) throw GeneralSecurityException("It has more than one record.")

    val factory = KeyFactory.getInstance("EC")
    val shared = KeyAgreement.getInstance("ECDH").run {
        init(factory.generatePrivate(ECPrivateKeySpec(BigInteger(1, keys.private.unbase64()), curve)))
        doPhase(factory.generatePublic(ECPublicKeySpec(point(theirs), curve)), true)
        generateSecret()
    }
    val secret = expand(hmac(keys.auth.unbase64(), shared), "WebPush: info\u0000".toByteArray() + keys.public.unbase64() + theirs, 32)
    val mixed = hmac(salt, secret)
    val open = Cipher.getInstance("AES/GCM/NoPadding").run {
        val key = expand(mixed, "Content-Encoding: aes128gcm\u0000".toByteArray(), 16)
        init(Cipher.DECRYPT_MODE, SecretKeySpec(key, "AES"), GCMParameterSpec(128, expand(mixed, "Content-Encoding: nonce\u0000".toByteArray(), 12)))
        doFinal(rest)
    }
    // Behind the text there's a 2, and then as many zeros as it takes to hide its length.
    val end = open.indexOfLast { it.toInt() != 0 }
    if (end < 0 || open[end].toInt() != 2) throw GeneralSecurityException("Its padding is wrong.")
    return open.copyOf(end)
}

private fun hmac(key: ByteArray, data: ByteArray) = Mac.getInstance("HmacSHA256").run {
    init(SecretKeySpec(key, "HmacSHA256"))
    doFinal(data)
}

private fun expand(key: ByteArray, info: ByteArray, size: Int) = hmac(key, info + 1).copyOf(size)

private val curve: ECParameterSpec by lazy {
    AlgorithmParameters.getInstance("EC").run {
        init(ECGenParameterSpec("secp256r1"))
        getParameterSpec(ECParameterSpec::class.java)
    }
}

/** Reads a point and checks that it's on the curve. One that isn't could be used to learn the private key. */
private fun point(bytes: ByteArray): ECPoint {
    val (x, y) = listOf(1..32, 33..64).map { BigInteger(1, bytes.sliceArray(it)) }
    val p = (curve.curve.field as ECFieldFp).p
    val right = (x.pow(3) + curve.curve.a * x + curve.curve.b).mod(p)
    if (bytes[0].toInt() != 4 || x >= p || y >= p || y.pow(2).mod(p) != right) throw GeneralSecurityException("The sender's key isn't one.")
    return ECPoint(x, y)
}

private fun bytes(point: ECPoint) = byteArrayOf(4) + fixed(point.affineX) + fixed(point.affineY)

/** 32 bytes, whatever the number needs. */
private fun fixed(number: BigInteger): ByteArray = number.toByteArray().let { bytes ->
    if (bytes.size > 32) bytes.copyOfRange(bytes.size - 32, bytes.size) else ByteArray(32 - bytes.size) + bytes
}
