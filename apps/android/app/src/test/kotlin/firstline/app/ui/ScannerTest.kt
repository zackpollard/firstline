package firstline.app.ui

import com.google.zxing.BarcodeFormat
import com.google.zxing.qrcode.QRCodeWriter
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

private const val LINK = "firstline://pair?code=pair_Zm9yLXRoZS1kb2NzLW9ubHktbm90LWEtcmVhbC1vbmU&server=https%3A%2F%2Ffirstline.example.com&v=1"

class ScannerTest {
    /** A camera's picture with a code in it, a quarter turned and with rows that are longer than the picture is wide. */
    private fun picture(ink: Int, paper: Int, stride: Int = 704): ByteArray {
        val code = QRCodeWriter().encode(LINK, BarcodeFormat.QR_CODE, 300, 300)
        val bytes = ByteArray(stride * (480 - 1) + 640) { paper.toByte() }
        for (y in 0 until 300) for (x in 0 until 300) if (code[x, y]) bytes[(90 + x) * stride + 170 + (299 - y)] = ink.toByte()
        return bytes
    }

    @Test
    fun `reads a code that's dark on light and one that's light on dark`() {
        assertEquals(LINK, readCode(picture(ink = 40, paper = 210), 704, 640, 480))
        assertEquals("a console in dark colours", LINK, readCode(picture(ink = 210, paper = 40), 704, 640, 480))
    }

    @Test
    fun `sees nothing where there's no code`() = assertNull(readCode(ByteArray(704 * 480) { (it % 251).toByte() }, 704, 640, 480))
}
