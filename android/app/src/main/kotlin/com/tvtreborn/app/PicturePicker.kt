package com.tvtreborn.app

import android.net.Uri
import android.util.Log
import android.view.View
import android.view.ViewGroup
import android.widget.ImageView
import android.widget.LinearLayout
import androidx.appcompat.app.AppCompatDialog
import com.csuit.shell.ApiException
import com.csuit.shell.ApiUnreachable
import com.csuit.shell.FlowLayout
import com.csuit.shell.PageClient
import com.csuit.shell.PageHost
import com.csuit.shell.Part
import kotlinx.coroutines.launch
import org.json.JSONObject

/** Where a comment gets its picture: from the phone, or a moment of the episode, and changed in the editor. */
internal class PicturePicker(private val host: PageHost, private val labels: Map<String, String>, private val episode: String) {
    private val look = host.look
    private val preview = ImageView(look.context).apply {
        adjustViewBounds = true
        maxHeight = look.dp(200)
        scaleType = ImageView.ScaleType.FIT_START
    }
    private val row = FlowLayout(look.context, look.dp(8))
    private var stills: List<String> = emptyList()

    /** The picture as the server knows it, or "". */
    var name = ""
        private set

    val view: LinearLayout = look.column()

    init {
        view.addView(preview)
        look.stack(view, row)
        draw("")
        if (episode.isNotEmpty()) host.scope.launch {
            try {
                stills = host.client.get("/api/episode/$episode/stills").texts("stills")
                if (name.isEmpty()) draw("")
            } catch (e: ApiException) {
                Log.e(TAG, "the stills of episode $episode were refused status=${e.status}", e)
            } catch (e: ApiUnreachable) {
                Log.w(TAG, "the stills of episode $episode could not be loaded", e)
            }
        }
    }

    private fun text(key: String) = labels[key].orEmpty()

    fun reset() {
        name = ""
        draw("")
    }

    private fun draw(src: String) {
        row.removeAllViews()
        preview.visibility = if (src.isEmpty()) View.GONE else View.VISIBLE
        if (src.isEmpty()) {
            preview.setImageDrawable(null)
            row.addView(look.button(text("pic_upload"), "photo", "soft") { fromPhone() })
            if (stills.isNotEmpty()) row.addView(look.button(text("pic_moments"), "film", "soft") { moments { edit(it) } })
            return
        }
        host.images.into(preview, src, look.dp(200))
        if (!name.endsWith(".gif")) row.addView(look.button(text("ed_edit"), "pen", "soft") { edit(Source.Own(name)) })
        row.addView(look.button(text("pic_remove"), "trash", "soft") {
            val old = name
            reset()
            host.scope.launch {
                try {
                    host.client.json("POST", "/api/pics/discard", JSONObject().put("name", old))
                } catch (e: ApiException) {
                    Log.e(TAG, "the picture $old was not discarded status=${e.status}", e)
                } catch (e: ApiUnreachable) {
                    Log.w(TAG, "the picture $old was not discarded", e)
                }
            }
        })
    }

    private fun fromPhone() = host.activity.pickFiles("image/jpeg,image/png,image/gif,image/webp", false) { got ->
        val uri = got.firstOrNull() ?: return@pickFiles
        // Drawing on a moving picture would stop it.
        if (host.activity.contentResolver.getType(uri) == "image/gif") host.work { take(upload(uri)) } else edit(Source.Phone(uri))
    }

    private suspend fun upload(uri: Uri): JSONObject {
        val said = host.client.upload("/api/pics", listOf(Part.File("file", uri)))
        if (!said.optBoolean("ok")) throw ApiException(400, said.optString("key"), said.optString("error"))
        return said
    }

    private fun take(said: JSONObject) {
        name = said.optString("name")
        draw(said.optString("url"))
    }

    private fun edit(from: Source) = PictureEditor(host, labels, if (stills.isEmpty()) null else ::moments, { load(it) }, from, ::upload, ::take).open()

    /** What the editor shows, read from the phone or the server. */
    private suspend fun load(from: Source): ByteArray? = when (from) {
        is Source.Phone -> kotlinx.coroutines.withContext(kotlinx.coroutines.Dispatchers.IO) { host.activity.contentResolver.openInputStream(from.uri)?.use { it.readBytes() } }
        is Source.Still -> bytes("/api/episode/$episode/still?file=" + PageClient.enc(from.file))
        is Source.Own -> bytes("/api/pics/source/" + PageClient.enc(from.name))
    }

    private suspend fun bytes(path: String): ByteArray? {
        val r = host.client.file(path)
        if (r.ok) return r.body
        Log.e(TAG, "the picture ${path.substringBefore('?')} was refused status=${r.status}")
        return null
    }

    private fun moments(pick: (Source) -> Unit) {
        val all = look.column(12)
        var window: AppCompatDialog? = null
        for (pair in stills.chunked(2)) {
            val line = look.row()
            pair.forEachIndexed { i, file ->
                val v = ImageView(look.context).apply {
                    adjustViewBounds = true
                    contentDescription = text("pic_stills_title")
                    setOnClickListener {
                        window?.dismiss()
                        pick(Source.Still(file))
                    }
                }
                line.addView(v, LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f).apply { if (i > 0) marginStart = look.dp(8) })
                host.images.into(v, "/img/w300$file", 300)
            }
            if (pair.size == 1) line.addView(View(look.context), LinearLayout.LayoutParams(0, 1, 1f).apply { marginStart = look.dp(8) })
            look.stack(all, line)
        }
        window = host.window(text("pic_stills_title"), all, whole = true).also { it.show() }
    }

    private companion object {
        const val TAG = "TvtPictures"
    }
}

/** Where a picture comes from. */
internal sealed class Source {
    class Phone(val uri: Uri) : Source()
    class Still(val file: String) : Source()
    class Own(val name: String) : Source()
}

private fun JSONObject.texts(key: String): List<String> = optJSONArray(key)?.let { a -> List(a.length()) { a.optString(it) } }.orEmpty().filter { it.isNotEmpty() }
