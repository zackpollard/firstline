package firstline.app.ui

import androidx.camera.compose.CameraXViewfinder
import androidx.camera.core.CameraSelector
import androidx.camera.core.CameraUnavailableException
import androidx.camera.core.ImageAnalysis
import androidx.camera.core.ImageProxy
import androidx.camera.core.InitializationException
import androidx.camera.core.Preview
import androidx.camera.core.SurfaceRequest
import androidx.camera.lifecycle.ProcessCameraProvider
import androidx.camera.lifecycle.awaitInstance
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.lifecycle.compose.LocalLifecycleOwner
import com.google.zxing.BarcodeFormat
import com.google.zxing.BinaryBitmap
import com.google.zxing.DecodeHintType
import com.google.zxing.LuminanceSource
import com.google.zxing.PlanarYUVLuminanceSource
import com.google.zxing.ReaderException
import com.google.zxing.common.HybridBinarizer
import com.google.zxing.qrcode.QRCodeReader
import java.util.concurrent.Executors
import kotlinx.coroutines.awaitCancellation

/** The picture of the camera. Everything it reads goes to [onCode], and [onNoCamera] is for a phone that has none. */
@Composable
fun Scanner(modifier: Modifier, onCode: (String) -> Unit, onNoCamera: () -> Unit) {
    val context = LocalContext.current
    val owner = LocalLifecycleOwner.current
    val read by rememberUpdatedState(onCode)
    val none by rememberUpdatedState(onNoCamera)
    var picture by remember { mutableStateOf<SurfaceRequest?>(null) }
    LaunchedEffect(owner) {
        val worker = Executors.newSingleThreadExecutor()
        var cameras: ProcessCameraProvider? = null
        try {
            cameras = ProcessCameraProvider.awaitInstance(context)
            val side = listOf(CameraSelector.DEFAULT_BACK_CAMERA, CameraSelector.DEFAULT_FRONT_CAMERA).firstOrNull(cameras::hasCamera)
                ?: return@LaunchedEffect none()
            val preview = Preview.Builder().build().apply { setSurfaceProvider { picture = it } }
            val analysis = ImageAnalysis.Builder().build().apply {
                setAnalyzer(worker) { image -> image.use { it.code() }?.let { code -> context.mainExecutor.execute { read(code) } } }
            }
            cameras.bindToLifecycle(owner, side, preview, analysis)
            awaitCancellation()
        } catch (_: InitializationException) {
            none()
        } catch (_: CameraUnavailableException) {
            none()
        } catch (_: IllegalArgumentException) {
            none() // the camera can't do what's asked of it
        } finally {
            cameras?.unbindAll()
            worker.shutdown()
        }
    }
    picture?.let { CameraXViewfinder(it, modifier) }
}

private fun ImageProxy.code(): String? {
    // The first plane is how bright each point is, which is all that a QR code needs.
    val plane = planes[0]
    val bytes = ByteArray(plane.buffer.remaining()).also(plane.buffer::get)
    return if (bytes.size < plane.rowStride * (height - 1) + width) null else readCode(bytes, plane.rowStride, width, height)
}

/** The text of a QR code in a picture, dark on light or light on dark. */
fun readCode(bright: ByteArray, rowStride: Int, width: Int, height: Int): String? {
    // The last row can end early.
    val whole = if (bright.size < rowStride * height) bright.copyOf(rowStride * height) else bright
    val picture = PlanarYUVLuminanceSource(whole, rowStride, height, 0, 0, width, height, false)
    return find(picture) ?: find(picture.invert())
}

private fun find(picture: LuminanceSource): String? =
    try {
        QRCodeReader().decode(BinaryBitmap(HybridBinarizer(picture)), mapOf(DecodeHintType.TRY_HARDER to true, DecodeHintType.POSSIBLE_FORMATS to listOf(BarcodeFormat.QR_CODE))).text
    } catch (_: ReaderException) {
        null
    }
