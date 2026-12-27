package com.tvtreborn.app

import android.content.Context
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.graphics.Canvas
import android.graphics.Color
import android.graphics.DashPathEffect
import android.graphics.ImageDecoder
import android.graphics.Matrix
import android.graphics.Paint
import android.graphics.RectF
import android.graphics.Typeface
import android.net.Uri
import android.os.Build
import android.os.SystemClock
import android.text.InputFilter
import android.text.InputType
import android.util.Log
import android.view.MotionEvent
import android.view.ScaleGestureDetector
import android.view.View
import android.view.ViewGroup
import android.widget.CheckBox
import android.widget.ImageView
import android.widget.LinearLayout
import android.widget.SeekBar
import androidx.core.widget.doAfterTextChanged
import com.csuit.shell.ApiException
import com.csuit.shell.FlowLayout
import com.csuit.shell.Look
import com.csuit.shell.PageHost
import com.csuit.shell.Pick
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import org.json.JSONObject
import java.io.File
import java.io.IOException
import java.nio.ByteBuffer
import kotlin.math.abs
import kotlin.math.max
import kotlin.math.min
import kotlin.math.roundToInt

private const val TAG = "TvtEditor"
private const val WIDTH = 1280
private const val MAX_SIDE = 1920
private const val MAX_IN = 2048
private const val STEPS = 80
private val MARKED = Color.parseColor("#5b8def")
private const val THIRD = 1f / 3

/** The frames of each layout: x, y, width and height as parts of the picture. */
internal val LAYOUTS: Map<String, List<FloatArray>> = linkedMapOf(
    "single" to listOf(floatArrayOf(0f, 0f, 1f, 1f)),
    "h2" to listOf(floatArrayOf(0f, 0f, .5f, 1f), floatArrayOf(.5f, 0f, .5f, 1f)),
    "v2" to listOf(floatArrayOf(0f, 0f, 1f, .5f), floatArrayOf(0f, .5f, 1f, .5f)),
    "bigRight" to listOf(floatArrayOf(0f, 0f, .6f, 1f), floatArrayOf(.6f, 0f, .4f, .5f), floatArrayOf(.6f, .5f, .4f, .5f)),
    "bigBottom" to listOf(floatArrayOf(0f, 0f, 1f, .6f), floatArrayOf(0f, .6f, .5f, .4f), floatArrayOf(.5f, .6f, .5f, .4f)),
    "grid4" to listOf(floatArrayOf(0f, 0f, .5f, .5f), floatArrayOf(.5f, 0f, .5f, .5f), floatArrayOf(0f, .5f, .5f, .5f), floatArrayOf(.5f, .5f, .5f, .5f)),
    "h3" to listOf(floatArrayOf(0f, 0f, THIRD, 1f), floatArrayOf(THIRD, 0f, THIRD, 1f), floatArrayOf(2 * THIRD, 0f, THIRD, 1f)),
    "v3" to listOf(floatArrayOf(0f, 0f, 1f, THIRD), floatArrayOf(0f, THIRD, 1f, THIRD), floatArrayOf(0f, 2 * THIRD, 1f, THIRD)),
)

private val SHAPES = linkedMapOf("auto" to 0f, "16:9" to 16f / 9, "4:3" to 4f / 3, "1:1" to 1f, "4:5" to 4f / 5, "9:16" to 9f / 16)

internal data class Cell(val pic: Bitmap? = null, var zoom: Float = 1f, var ox: Float = 0f, var oy: Float = 0f)

internal data class Words(var text: String, var x: Float, var y: Float, var size: Float = .09f, var color: Int = Color.WHITE, var outline: Boolean = true, var upper: Boolean = true) {
    /** Where the words were last drawn. */
    val at = RectF()
}

/** The picture being made: photos in frames with words over them. */
internal class Scene {
    var layout = "single"
    var shape = "auto"
    var gap = 0f
    var bg = Color.BLACK
    var cells = mutableListOf(Cell())
    var texts = mutableListOf<Words>()
    var onText = false
    var index = 0

    val cell: Cell? get() = if (onText) null else cells.getOrNull(index)
    val words: Words? get() = if (onText) texts.getOrNull(index) else null

    fun copy() = Scene().also { s ->
        s.layout = layout
        s.shape = shape
        s.gap = gap
        s.bg = bg
        s.cells = cells.map { it.copy() }.toMutableList()
        s.texts = texts.map { it.copy() }.toMutableList()
        s.onText = onText
        s.index = index
    }

    /** The size of the finished picture. */
    fun size(): Pair<Int, Int> {
        val first = cells.firstOrNull()?.pic
        var ratio = SHAPES[shape] ?: 0f
        if (ratio == 0f) ratio = if (layout == "single" && first != null) first.width.toFloat() / first.height else 16f / 9
        var w = WIDTH
        var h = (w / ratio).roundToInt()
        if (h > MAX_SIDE) {
            h = MAX_SIDE
            w = (h * ratio).roundToInt()
        }
        return max(1, w) to max(1, h)
    }

    fun frames(w: Int, h: Int): List<RectF> = LAYOUTS.getValue(layout).map { (x, y, cw, ch) ->
        val left = (x * w + gap / 2).roundToInt().toFloat()
        val top = (y * h + gap / 2).roundToInt().toFloat()
        RectF(left, top, left + max(1, (cw * w - gap).roundToInt()), top + max(1, (ch * h - gap).roundToInt()))
    }

    /** Where a photo goes that fills [frame], and how far it can be moved to either side. */
    fun place(c: Cell, frame: RectF): Pair<RectF, Pair<Float, Float>> {
        val pic = c.pic ?: return frame to (0f to 0f)
        val scale = max(frame.width() / pic.width, frame.height() / pic.height) * c.zoom
        val w = pic.width * scale
        val h = pic.height * scale
        val sx = max(0f, (w - frame.width()) / 2)
        val sy = max(0f, (h - frame.height()) / 2)
        val x = frame.left + (frame.width() - w) / 2 + c.ox.coerceIn(-1f, 1f) * sx
        val y = frame.top + (frame.height() - h) / 2 + c.oy.coerceIn(-1f, 1f) * sy
        return RectF(x, y, x + w, y + h) to (sx to sy)
    }

    /** Draws the picture; [marks] adds what only the editor shows. */
    fun draw(canvas: Canvas, w: Int, h: Int, marks: Boolean) {
        val paint = Paint(Paint.ANTI_ALIAS_FLAG or Paint.FILTER_BITMAP_FLAG)
        canvas.drawColor(bg)
        val all = frames(w, h)
        all.forEachIndexed { i, f ->
            val c = cells.getOrNull(i)
            canvas.save()
            canvas.clipRect(f)
            val pic = c?.pic
            if (pic != null) {
                canvas.drawBitmap(pic, null, place(c, f).first, paint)
            } else if (marks) {
                paint.style = Paint.Style.FILL
                paint.color = Color.parseColor("#2b2b2b")
                canvas.drawRect(f, paint)
                paint.color = Color.parseColor("#8a8a8a")
                paint.textSize = min(f.width(), f.height()) / 4
                paint.textAlign = Paint.Align.CENTER
                canvas.drawText("+", f.centerX(), f.centerY() + paint.textSize / 3, paint)
            }
            canvas.restore()
            if (marks && !onText && index == i && all.size > 1) {
                paint.style = Paint.Style.STROKE
                paint.color = MARKED
                paint.strokeWidth = 6f
                canvas.drawRect(f.left + 3, f.top + 3, f.right - 3, f.bottom - 3, paint)
            }
        }
        texts.forEach { write(canvas, it, w, h) }
        val on = words
        if (marks && on != null) {
            paint.style = Paint.Style.STROKE
            paint.color = MARKED
            paint.strokeWidth = 3f
            paint.pathEffect = DashPathEffect(floatArrayOf(12f, 8f), 0f)
            canvas.drawRect(on.at.left - 8, on.at.top - 8, on.at.right + 8, on.at.bottom + 8, paint)
        }
    }

    private fun write(canvas: Canvas, t: Words, w: Int, h: Int) {
        val p = Paint(Paint.ANTI_ALIAS_FLAG)
        p.typeface = Typeface.create("sans-serif-condensed", Typeface.BOLD)
        p.textSize = max(12f, t.size * w)
        p.textAlign = Paint.Align.CENTER
        p.strokeJoin = Paint.Join.ROUND
        val lines = wrap(if (t.upper) t.text.uppercase() else t.text, w * .94f) { p.measureText(it) }
        val step = p.textSize * 1.12f
        val total = step * lines.size
        var widest = 0f
        lines.forEachIndexed { i, line ->
            val y = t.y * h - total / 2 + step * (i + .5f) - (p.ascent() + p.descent()) / 2
            if (t.outline) {
                p.style = Paint.Style.STROKE
                p.strokeWidth = max(2f, p.textSize / 7)
                p.color = if (t.color == Color.BLACK) Color.WHITE else Color.BLACK
                canvas.drawText(line, t.x * w, y, p)
            }
            p.style = Paint.Style.FILL
            p.color = t.color
            canvas.drawText(line, t.x * w, y, p)
            widest = max(widest, p.measureText(line))
        }
        t.at.set(t.x * w - widest / 2, t.y * h - total / 2, t.x * w + widest / 2, t.y * h + total / 2)
    }
}

/** Breaks [text] into lines no wider than [room], in the middle of a word only if the word alone is wider. */
internal fun wrap(text: String, room: Float, measure: (String) -> Float): List<String> {
    val lines = mutableListOf<String>()
    for (paragraph in text.split('\n')) {
        val words = paragraph.split(Regex("\\s+")).filter { it.isNotEmpty() }
        if (words.isEmpty()) {
            lines.add("")
            continue
        }
        var line = ""
        for (word in words) {
            var rest = word
            while (rest.length > 1 && measure(rest) > room) {
                var cut = rest.length - 1
                while (cut > 1 && measure(rest.take(cut)) > room) cut--
                if (line.isNotEmpty()) lines.add(line)
                line = ""
                lines.add(rest.take(cut))
                rest = rest.drop(cut)
            }
            val longer = if (line.isEmpty()) rest else "$line $rest"
            if (line.isNotEmpty() && measure(longer) > room) {
                lines.add(line)
                line = rest
            } else {
                line = longer
            }
        }
        if (line.isNotEmpty()) lines.add(line)
    }
    return lines
}

/** Makes a picture for a comment: crop, collage and words. */
internal class PictureEditor(
    private val host: PageHost,
    private val labels: Map<String, String>,
    private val moments: (((Source) -> Unit) -> Unit)?,
    private val load: suspend (Source) -> ByteArray?,
    private val first: Source,
    private val upload: suspend (Uri) -> JSONObject,
    private val done: (JSONObject) -> Unit,
) {
    private val look: Look = host.look
    private val context: Context = look.context
    private var scene = Scene()
    private val past = ArrayDeque<Scene>()
    private var lastKey = ""
    private var lastAt = 0L
    private var filling = false
    private val tray = mutableListOf<Bitmap>()

    private val stage = Stage()
    private val undo = look.button("", "undo", "soft") { undo() }.apply { contentDescription = text("ed_undo") }
    private val trayRow = FlowLayout(context, look.dp(8))
    private val layouts = FlowLayout(context, look.dp(8))
    private val zoom = slider(1f, 6f, "zoom") { v -> scene.cell?.zoom = v }
    private val gap = slider(0f, 48f, "gap") { v -> scene.gap = v }
    private val size = slider(.03f, .2f, "size") { v -> scene.words?.size = v }
    private val bg = swatch({ scene.bg }) { scene.bg = it }
    private val ink = swatch({ scene.words?.color ?: Color.WHITE }) { scene.words?.color = it }
    private val outline = box("ed_outline") { on -> scene.words?.outline = on }
    private val upper = box("ed_upper") { on -> scene.words?.upper = on }
    private val shape = look.column()
    private val content = look.entry("").apply {
        inputType = InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_FLAG_MULTI_LINE
        filters = arrayOf(InputFilter.LengthFilter(200))
        doAfterTextChanged { t ->
            val w = scene.words
            if (!filling && w != null && w.text != t.toString()) {
                keep("text")
                w.text = t.toString()
                stage.invalidate()
            }
        }
    }
    private val wordsPanel = look.column()
    private val panels: Map<String, LinearLayout>
    private val tools = mutableMapOf<String, View>()
    private val toolRow = look.row()

    private fun text(key: String) = labels[key].orEmpty()

    init {
        val crop = look.column()
        val turns = FlowLayout(context, look.dp(8))
        turns.addView(look.button(text("ed_rotate_left"), "rotate-left", "soft") { turn { it.postRotate(-90f) } })
        turns.addView(look.button(text("ed_rotate_right"), "rotate-right", "soft") { turn { it.postRotate(90f) } })
        turns.addView(look.button(text("ed_flip"), "flip", "soft") { turn { it.postScale(-1f, 1f) } })
        look.stack(crop, look.named(text("ed_aspect"), shape), look.named(text("ed_zoom"), zoom), turns, look.button(text("ed_reset"), "", "soft") {
            scene.cell?.let {
                keep()
                it.zoom = 1f
                it.ox = 0f
                it.oy = 0f
                show()
            }
        })

        val collage = look.column()
        for (key in LAYOUTS.keys) {
            layouts.addView(ImageView(context).apply {
                tag = key
                contentDescription = text("ed_l_$key")
                setImageBitmap(small(key))
                setPadding(look.dp(6), look.dp(6), look.dp(6), look.dp(6))
                setOnClickListener { layout(key) }
            }, ViewGroup.LayoutParams(look.dp(66), look.dp(48)))
        }
        val add = FlowLayout(context, look.dp(8))
        add.addView(look.button(text("ed_add_device"), "upload", "soft") { host.activity.pickFiles("image/jpeg,image/png,image/webp", true) { got -> bring(got.map { Source.Phone(it) }) } })
        moments?.let { ask -> add.addView(look.button(text("ed_add_moment"), "film", "soft") { ask { bring(listOf(it)) } }) }
        look.stack(collage, look.named(text("ed_layout"), layouts), add, trayRow, look.named(text("ed_background"), bg), look.named(text("ed_gap"), gap), look.button(text("ed_clear"), "", "soft") {
            if (scene.cell != null) {
                keep()
                scene.cells[scene.index] = Cell()
                show()
            }
        })

        val writing = look.column()
        val places = FlowLayout(context, look.dp(8))
        places.addView(look.button(text("ed_top"), "", "soft") { words("ed_top_default", .12f) })
        places.addView(look.button(text("ed_bottom"), "", "soft") { words("ed_bottom_default", .88f) })
        places.addView(look.button(text("ed_add_text"), "", "soft") { words("ed_text_default", .5f) })
        look.stack(wordsPanel, look.named(text("ed_text_content"), content), look.named(text("ed_size"), size), look.named(text("ed_color"), ink), outline, upper, look.button(text("ed_delete_text"), "trash", "bad") {
            if (scene.words != null) {
                keep()
                scene.texts.removeAt(scene.index)
                select(false, 0)
            }
        })
        look.stack(writing, places, wordsPanel)
        panels = linkedMapOf("crop" to crop, "collage" to collage, "text" to writing)
        for ((key, _) in panels) {
            val b = look.icon(key, look.text, 48).apply {
                setPadding(look.dp(12), look.dp(12), look.dp(12), look.dp(12))
                contentDescription = text("ed_tool_$key")
                setOnClickListener { tool(key) }
            }
            tools[key] = b
            toolRow.addView(b)
        }
        toolRow.addView(View(context), LinearLayout.LayoutParams(0, 1, 1f))
        toolRow.addView(undo, ViewGroup.LayoutParams.WRAP_CONTENT, ViewGroup.LayoutParams.WRAP_CONTENT)
    }

    fun open() {
        val all = look.column(12)
        val end = look.row()
        val window = host.window(text("ed_title"), all, whole = true)
        end.addView(look.button(text("ed_cancel"), "", "soft") { window.dismiss() }, look.wide())
        end.addView(look.button(text("ed_use")) { finish { window.dismiss() } }, look.wide().apply { marginStart = look.dp(10) })
        look.stack(all, toolRow, stage, *panels.values.toTypedArray(), look.label(text("ed_drag_hint"), 13f, look.muted), end)
        tool("crop")
        show()
        window.show()
        bring(listOf(first))
    }

    // Changing the picture.

    /** Remembers the picture as it is; changes of one kind right after each other are one step. */
    private fun keep(key: String = "") {
        val now = SystemClock.elapsedRealtime()
        val same = key.isNotEmpty() && key == lastKey && now - lastAt < 800
        lastKey = key
        lastAt = now
        if (same) return
        past.addLast(scene.copy())
        if (past.size > STEPS) past.removeFirst()
        undo.isEnabled = true
        undo.alpha = 1f
    }

    private fun undo() {
        scene = past.removeLastOrNull() ?: return
        lastKey = ""
        show()
    }

    private fun select(text: Boolean, index: Int) {
        scene.onText = text
        scene.index = index
        show()
    }

    private fun words(key: String, y: Float) {
        keep()
        scene.texts.add(Words(text(key), .5f, y))
        select(true, scene.texts.size - 1)
    }

    private fun layout(key: String) {
        keep()
        val many = LAYOUTS.getValue(key).size
        scene.layout = key
        while (scene.cells.size < many) scene.cells.add(Cell())
        while (scene.cells.size > many) scene.cells.removeAt(scene.cells.size - 1)
        if (!scene.onText && scene.index >= many) scene.index = 0
        show()
    }

    private fun put(pic: Bitmap, chosen: Boolean) {
        keep()
        val free = scene.cells.indexOfFirst { it.pic == null }
        val here = if (scene.onText) -1 else scene.index
        val at = if (chosen) (if (here >= 0) here else max(free, 0)) else if (free >= 0) free else max(here, 0)
        scene.cells[at] = Cell(pic)
        select(false, at)
    }

    private fun turn(how: (Matrix) -> Unit) {
        val pic = scene.cell?.pic ?: return
        keep()
        scene.cells[scene.index] = Cell(Bitmap.createBitmap(pic, 0, 0, pic.width, pic.height, Matrix().also(how), true))
        show()
    }

    private fun bring(from: List<Source>) = host.work {
        for (s in from) {
            val pic = try {
                load(s)?.let { withContext(Dispatchers.Default) { decode(it) } }
            } catch (e: IOException) {
                Log.e(TAG, "a picture could not be read", e)
                null
            } catch (e: SecurityException) {
                Log.e(TAG, "a picture may not be read", e)
                null
            }
            if (pic == null) {
                host.notice("error", text("ed_failed"))
                continue
            }
            tray.add(pic)
            trayRow.addView(ImageView(context).apply {
                scaleType = ImageView.ScaleType.CENTER_CROP
                setImageBitmap(pic)
                setOnClickListener { put(pic, true) }
            }, ViewGroup.LayoutParams(look.dp(72), look.dp(48)))
            put(pic, false)
        }
    }

    private fun decode(raw: ByteArray): Bitmap? {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
            return ImageDecoder.decodeBitmap(ImageDecoder.createSource(ByteBuffer.wrap(raw))) { d, info, _ ->
                d.allocator = ImageDecoder.ALLOCATOR_SOFTWARE
                val most = max(info.size.width, info.size.height)
                if (most > MAX_IN) d.setTargetSize(max(1, info.size.width * MAX_IN / most), max(1, info.size.height * MAX_IN / most))
            }
        }
        val o = BitmapFactory.Options().apply { inJustDecodeBounds = true }
        BitmapFactory.decodeByteArray(raw, 0, raw.size, o)
        var step = 1
        while (max(o.outWidth, o.outHeight) / step > MAX_IN) step *= 2
        return BitmapFactory.decodeByteArray(raw, 0, raw.size, BitmapFactory.Options().apply { inSampleSize = step })
    }

    private fun finish(close: () -> Unit) {
        if (scene.cells.all { it.pic == null } && scene.texts.isEmpty()) {
            host.notice("error", text("ed_empty"))
            return
        }
        host.work {
            val ready = scene.copy()
            val file = File(context.cacheDir, "picture.jpg")
            try {
                withContext(Dispatchers.Default) {
                    val (w, h) = ready.size()
                    val out = Bitmap.createBitmap(w, h, Bitmap.Config.ARGB_8888)
                    ready.draw(Canvas(out), w, h, false)
                    file.outputStream().use { if (!out.compress(Bitmap.CompressFormat.JPEG, 92, it)) throw IOException("the picture was not written") }
                }
                done(upload(Uri.fromFile(file)))
                close()
            } catch (e: IOException) {
                Log.e(TAG, "the picture could not be saved", e)
                host.notice("error", text("ed_failed"))
            } catch (e: ApiException) {
                Log.e(TAG, "the picture was refused code=${e.code}", e)
                host.notice("error", e.message.orEmpty().ifEmpty { text("ed_failed") })
            } finally {
                if (file.exists() && !file.delete()) Log.w(TAG, "the picture stays in the cache")
            }
        }
    }

    // What the controls show.

    private fun tool(key: String) {
        for ((k, p) in panels) {
            p.visibility = if (k == key) View.VISIBLE else View.GONE
            tools[k]?.background = look.box(if (k == key) look.faint(look.primary, 70) else Color.TRANSPARENT)
        }
    }

    private fun show() {
        filling = true
        set(zoom, 1f, 6f, scene.cell?.zoom ?: 1f)
        set(gap, 0f, 48f, scene.gap)
        bg.background = look.box(scene.bg, look.border)
        shape.removeAllViews()
        shape.addView(look.choice(text("ed_aspect"), SHAPES.keys.map { it to if (it == "auto") text("ed_a_auto") else it }, scene.shape) {
            keep()
            scene.shape = it
            show()
        })
        for (i in 0 until layouts.childCount) layouts.getChildAt(i).let { it.background = look.box(if (it.tag == scene.layout) look.faint(look.primary, 70) else Color.TRANSPARENT, look.border) }
        val w = scene.words
        wordsPanel.visibility = if (w == null) View.GONE else View.VISIBLE
        if (w != null) {
            if (content.text.toString() != w.text) content.setText(w.text)
            set(size, .03f, .2f, w.size)
            ink.background = look.box(w.color, look.border)
            outline.isChecked = w.outline
            upper.isChecked = w.upper
        }
        undo.isEnabled = past.isNotEmpty()
        undo.alpha = if (past.isEmpty()) .4f else 1f
        filling = false
        stage.requestLayout()
        stage.invalidate()
    }

    private fun set(bar: SeekBar, from: Float, to: Float, value: Float) {
        bar.progress = ((value - from) / (to - from) * bar.max).roundToInt()
    }

    private fun slider(from: Float, to: Float, key: String, change: (Float) -> Unit) = SeekBar(context).apply {
        max = 300
        setOnSeekBarChangeListener(object : SeekBar.OnSeekBarChangeListener {
            override fun onProgressChanged(bar: SeekBar, value: Int, byPerson: Boolean) {
                if (!byPerson) return
                keep(key)
                change(from + (to - from) * value / bar.max)
                stage.invalidate()
            }

            override fun onStartTrackingTouch(bar: SeekBar) {
                bar.parent?.requestDisallowInterceptTouchEvent(true)
            }

            override fun onStopTrackingTouch(bar: SeekBar) {}
        })
    }

    private fun swatch(now: () -> Int, change: (Int) -> Unit) = View(context).apply {
        minimumHeight = look.dp(44)
        setOnClickListener {
            Pick.ask(context, "color", "#%06x".format(java.util.Locale.ROOT, now() and 0xffffff), false) { v ->
                val c = Pick.color(v) ?: return@ask
                keep()
                change(c)
                show()
            }
        }
    }

    private fun box(label: String, change: (Boolean) -> Unit) = CheckBox(context).apply {
        text = labels[label].orEmpty()
        setTextColor(look.text)
        setOnCheckedChangeListener { _, on ->
            if (filling) return@setOnCheckedChangeListener
            keep()
            change(on)
            stage.invalidate()
        }
    }

    private fun small(key: String): Bitmap {
        val out = Bitmap.createBitmap(108, 72, Bitmap.Config.ARGB_8888)
        val p = Paint().apply { color = look.muted }
        val canvas = Canvas(out)
        Scene().also {
            it.layout = key
            it.gap = 8f
        }.frames(out.width, out.height).forEach { canvas.drawRect(it, p) }
        return out
    }

    /** The picture itself, moved with one finger and made larger with two. */
    private inner class Stage : View(context) {
        private var dx = 0f
        private var dy = 0f
        private var held = false
        private val pinch = ScaleGestureDetector(context, object : ScaleGestureDetector.SimpleOnScaleGestureListener() {
            override fun onScale(d: ScaleGestureDetector): Boolean {
                if (abs(d.scaleFactor - 1) < .001f) return false
                keep("pinch")
                scene.words?.let { it.size = (it.size * d.scaleFactor).coerceIn(.03f, .2f) }
                scene.cell?.let { it.zoom = (it.zoom * d.scaleFactor).coerceIn(1f, 6f) }
                show()
                return true
            }
        })

        override fun onMeasure(widthSpec: Int, heightSpec: Int) {
            val (w, h) = scene.size()
            val room = MeasureSpec.getSize(widthSpec)
            val most = resources.displayMetrics.heightPixels * 55 / 100
            val tall = min(most, room * h / w)
            setMeasuredDimension(room, max(1, tall))
        }

        private fun scale(): Float = scene.size().let { (w, h) -> min(width.toFloat() / w, height.toFloat() / h) }

        override fun onDraw(canvas: Canvas) {
            val (w, h) = scene.size()
            val s = scale()
            canvas.translate((width - w * s) / 2, 0f)
            canvas.scale(s, s)
            canvas.clipRect(0, 0, w, h)
            scene.draw(canvas, w, h, true)
        }

        override fun performClick(): Boolean {
            super.performClick()
            return true
        }

        override fun onTouchEvent(e: MotionEvent): Boolean {
            pinch.onTouchEvent(e)
            val (w, h) = scene.size()
            val s = scale()
            val x = (e.x - (width - w * s) / 2) / s
            val y = e.y / s
            when (e.actionMasked) {
                MotionEvent.ACTION_DOWN -> {
                    parent?.requestDisallowInterceptTouchEvent(true)
                    keep()
                    val word = scene.texts.indexOfLast { x in it.at.left - 12..it.at.right + 12 && y in it.at.top - 12..it.at.bottom + 12 }
                    val frame = scene.frames(w, h).indexOfFirst { it.contains(x, y) }
                    held = word >= 0 || frame >= 0
                    if (word >= 0) {
                        tool("text")
                        select(true, word)
                        dx = x - scene.texts[word].x * w
                        dy = y - scene.texts[word].y * h
                    } else if (frame >= 0) {
                        select(false, frame)
                        dx = x
                        dy = y
                    }
                }
                MotionEvent.ACTION_POINTER_DOWN, MotionEvent.ACTION_POINTER_UP -> held = false
                MotionEvent.ACTION_MOVE -> if (held && e.pointerCount == 1) {
                    val t = scene.words
                    val c = scene.cell
                    if (t != null) {
                        t.x = ((x - dx) / w).coerceIn(0f, 1f)
                        t.y = ((y - dy) / h).coerceIn(0f, 1f)
                    } else if (c?.pic != null) {
                        val (sx, sy) = scene.place(c, scene.frames(w, h)[scene.index]).second
                        if (sx > 0) c.ox = (c.ox + (x - dx) / sx).coerceIn(-1f, 1f)
                        if (sy > 0) c.oy = (c.oy + (y - dy) / sy).coerceIn(-1f, 1f)
                        dx = x
                        dy = y
                    }
                    invalidate()
                }
                MotionEvent.ACTION_UP -> {
                    held = false
                    performClick()
                }
                MotionEvent.ACTION_CANCEL -> held = false
            }
            return true
        }
    }
}
