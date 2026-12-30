package firstline.app.phone

import android.app.Activity
import android.content.ActivityNotFoundException
import android.content.Context
import android.content.Intent
import android.os.Bundle
import android.widget.Toast
import androidx.core.net.toUri
import firstline.app.app

/** Opens a page in the browser, which has the session and the passkeys, and ends its sound. It's never seen itself. */
class OpenActivity : Activity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        val number = intent.getIntExtra(PAGE, 0)
        val page = app.store.now.page(number)
        app.pages.opened(number)
        (page?.message?.url ?: page?.server?.let(app.store.now::server)?.address)?.let { browse(it) }
        finish()
    }

    companion object {
        const val PAGE = "page"
    }
}

fun Context.browse(url: String) {
    try {
        startActivity(Intent(Intent.ACTION_VIEW, url.toUri()).addCategory(Intent.CATEGORY_BROWSABLE).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
    } catch (_: ActivityNotFoundException) {
        Toast.makeText(this, "This phone has no browser to open it with.", Toast.LENGTH_LONG).show()
    }
}
