package com.tvtreborn.app

import android.content.Context
import android.graphics.Canvas
import android.graphics.Color
import android.graphics.DashPathEffect
import android.graphics.Paint
import android.graphics.Path
import android.util.Log
import android.view.View
import android.view.ViewGroup
import android.widget.ImageView
import android.widget.LinearLayout
import android.widget.ProgressBar
import com.csuit.shell.FlowLayout
import com.csuit.shell.Look
import com.csuit.shell.Surface
import com.csuit.shell.objects
import com.csuit.shell.strings
import org.json.JSONObject

private const val TAG = "TvtShows"
private const val POSTER_DP = 116
private val YELLOW = Color.parseColor("#f5c518")

internal fun JSONObject.data(): JSONObject = optJSONObject("data") ?: JSONObject()

/** A picture that keeps [tall] times its width. */
private class Framed(context: Context, private val tall: Float) : ImageView(context) {
    override fun onMeasure(widthSpec: Int, heightSpec: Int) {
        val w = MeasureSpec.getSize(widthSpec)
        setMeasuredDimension(w, (w * tall).toInt())
    }
}

private fun Look.bar(value: Double, max: Double, full: Boolean): ProgressBar = ProgressBar(context, null, android.R.attr.progressBarStyleHorizontal).apply {
    this.max = 1000
    progress = if (max > 0) (value / max * 1000).toInt().coerceIn(0, 1000) else 0
    progressTintList = android.content.res.ColorStateList.valueOf(if (full) good else primary)
}

/** Shows, seasons or episodes as pictures, as many beside each other as fit. */
internal fun postersView(scope: Surface.PartScope, n: JSONObject): View {
    val look = scope.look
    val host = scope.host
    val items = n.data().optJSONArray("items").objects()
    val col = look.column()
    if (n.optString("kind") == "list") {
        for (it in items) {
            val row = look.row()
            row.setPadding(look.dp(8), look.dp(8), look.dp(8), look.dp(8))
            look.touch(row, look.box(look.card, look.border))
            val pic = ImageView(look.context).apply { scaleType = ImageView.ScaleType.CENTER_CROP }
            row.addView(pic, LinearLayout.LayoutParams(look.dp(46), look.dp(69)))
            host.images.into(pic, it.optString("src"), look.dp(69))
            val words = look.column()
            words.setPadding(look.dp(12), 0, 0, 0)
            words.addView(look.label(it.optString("title"), 16f, look.text, true))
            words.addView(look.label(it.optString("sub"), 14f, look.muted))
            row.addView(words, look.wide())
            row.setOnClickListener { _ -> host.go(it.optString("href")) }
            look.stack(col, row)
        }
        return col
    }
    val room = look.context.resources.displayMetrics.widthPixels - look.dp(32)
    val across = maxOf(2, room / look.dp(POSTER_DP))
    for (some in items.chunked(across)) {
        val row = look.row()
        row.gravity = android.view.Gravity.TOP
        for (i in 0 until across) {
            val at = LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f).apply { if (i > 0) marginStart = look.dp(10) }
            val it = some.getOrNull(i)
            if (it == null) {
                row.addView(View(look.context), at)
                continue
            }
            val card = look.column()
            look.touch(card, look.box(look.card, look.border))
            card.clipToOutline = true
            val pic = Framed(look.context, 1.5f).apply {
                scaleType = ImageView.ScaleType.CENTER_CROP
                setBackgroundColor(look.border)
            }
            card.addView(pic, LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT))
            host.images.into(pic, it.optString("src"), look.dp(POSTER_DP))
            if (it.has("max")) card.addView(look.bar(it.optDouble("value"), it.optDouble("max"), it.optBoolean("done")), LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, look.dp(6)))
            card.addView(look.label(it.optString("title"), 14f, look.text, true).apply {
                maxLines = 2
                setPadding(look.dp(8), look.dp(6), look.dp(8), if (it.optString("sub").isEmpty()) look.dp(8) else 0)
            })
            if (it.optString("sub").isNotEmpty()) card.addView(look.label(it.optString("sub"), 12f, look.muted).apply { setPadding(look.dp(8), look.dp(2), look.dp(8), look.dp(8)) })
            card.setOnClickListener { _ -> host.go(it.optString("href")) }
            row.addView(card, at)
        }
        look.stack(col, row)
    }
    return col
}

/** Five stars; the one that is already the rating takes it away. */
internal fun starsView(scope: Surface.PartScope, n: JSONObject): View {
    val look = scope.look
    val host = scope.host
    val labels = n.strings("labels")
    var now = n.optString("value").toIntOrNull() ?: 0
    val row = LinearLayout(look.context)
    val stars = List(5) { look.icon("star", look.border, 40) }
    fun paint() = stars.forEachIndexed { i, s -> s.setColorFilter(if (i < now) YELLOW else look.faint(look.muted, 110)) }
    stars.forEachIndexed { i, s ->
        s.setPadding(look.dp(6), look.dp(6), look.dp(6), look.dp(6))
        s.contentDescription = "${n.optString("label")} ${i + 1}/5"
        s.setOnClickListener {
            val old = now
            now = if (old == i + 1) 0 else i + 1
            paint()
            host.work {
                var kept = false
                try {
                    val said = host.client.json("POST", n.optString("url"), JSONObject().put("rating", now * 2))
                    kept = true
                    host.reload()
                    host.notice("success", labels[if (said.optBoolean("watched") && now > 0) "rated" else "saved"].orEmpty())
                } finally {
                    if (!kept) {
                        now = old
                        paint()
                    }
                }
            }
        }
        row.addView(s)
    }
    paint()
    return row
}

/** How many gave each number of stars. */
internal fun barsView(scope: Surface.PartScope, n: JSONObject): View {
    val look = scope.look
    val col = look.column()
    if (n.optString("label").isNotEmpty()) col.addView(look.label(n.optString("label"), 14f, look.muted))
    for (r in n.data().optJSONArray("rows").objects()) {
        val row = look.row()
        row.addView(look.label(r.optString("label"), 14f), LinearLayout.LayoutParams(look.dp(48), ViewGroup.LayoutParams.WRAP_CONTENT))
        row.addView(look.bar(r.optDouble("value", 0.0), r.optDouble("max", 0.0), false), LinearLayout.LayoutParams(0, look.dp(10), 1f))
        row.addView(look.label(r.optString("count"), 14f, look.muted).apply { gravity = android.view.Gravity.END }, LinearLayout.LayoutParams(look.dp(48), ViewGroup.LayoutParams.WRAP_CONTENT))
        look.stack(col, row)
    }
    return col
}

internal fun chartView(scope: Surface.PartScope, n: JSONObject): View {
    val look = scope.look
    val col = look.column()
    val data = n.data()
    col.addView(Chart(look, data), LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT))
    val legend = data.optJSONArray("legend").objects()
    if (legend.isNotEmpty()) {
        val flow = FlowLayout(look.context, look.dp(14))
        for (l in legend) {
            val item = LinearLayout(look.context).apply { gravity = android.view.Gravity.CENTER_VERTICAL }
            item.addView(View(look.context).apply { setBackgroundColor(if (l.optString("class") == "tmdb") YELLOW else look.primary) }, LinearLayout.LayoutParams(look.dp(18), look.dp(4)).apply { marginEnd = look.dp(6) })
            item.addView(look.label(l.optString("text"), 13f, look.muted))
            flow.addView(item)
        }
        look.stack(col, flow)
    }
    return col
}

/** Draws the lines, dots and texts the server laid out in a box of its own size. */
private class Chart(private val look: Look, data: JSONObject) : View(look.context) {
    private val box = data.optString("box").split(' ').mapNotNull { it.toFloatOrNull() }.takeIf { it.size == 4 && it[2] > 0 && it[3] > 0 } ?: listOf(0f, 0f, 100f, 50f)
    private val parts = data.optJSONArray("parts").objects()
    private val lines = parts.filter { it.optString("t") == "path" }.associateWith { points(it.optString("d")) }
    private val paint = Paint(Paint.ANTI_ALIAS_FLAG)

    init {
        background = look.box(look.card, look.border)
    }

    override fun onMeasure(widthSpec: Int, heightSpec: Int) {
        val w = MeasureSpec.getSize(widthSpec)
        setMeasuredDimension(w, (w * box[3] / box[2]).toInt())
    }

    override fun onDraw(canvas: Canvas) {
        canvas.scale(width / box[2], height / box[3])
        canvas.translate(-box[0], -box[1])
        for (p in parts) {
            val kind = p.optString("class").split(' ')
            val ink = if ("tmdb" in kind) YELLOW else look.primary
            paint.pathEffect = null
            paint.strokeCap = Paint.Cap.ROUND
            paint.strokeJoin = Paint.Join.ROUND
            fun f(key: String) = p.optDouble(key, 0.0).toFloat()
            when (p.optString("t")) {
                "line" -> {
                    paint.style = Paint.Style.STROKE
                    paint.color = if ("mark" in kind) look.primary else look.border
                    paint.strokeWidth = if ("mark" in kind) 2f else 1f
                    if ("mark" in kind) paint.pathEffect = DashPathEffect(floatArrayOf(4f, 3f), 0f)
                    if ("season" in kind) paint.pathEffect = DashPathEffect(floatArrayOf(3f, 3f), 0f)
                    canvas.drawLine(f("x1"), f("y1"), f("x2"), f("y2"), paint)
                }
                "text" -> {
                    paint.style = Paint.Style.FILL
                    paint.color = look.muted
                    paint.textSize = 10f
                    paint.textAlign = when (p.optString("align")) {
                        "end" -> Paint.Align.RIGHT
                        "middle" -> Paint.Align.CENTER
                        else -> Paint.Align.LEFT
                    }
                    canvas.drawText(p.optString("text"), f("x"), f("y"), paint)
                }
                "path" -> {
                    paint.style = Paint.Style.STROKE
                    paint.color = ink
                    paint.strokeWidth = 2.5f
                    lines[p]?.let { canvas.drawPath(it, paint) }
                }
                "circle" -> {
                    paint.style = Paint.Style.FILL
                    paint.color = ink
                    canvas.drawCircle(f("x"), f("y"), f("r"), paint)
                }
            }
        }
    }

    private fun points(d: String): Path {
        val path = Path()
        for (m in Regex("([ML])\\s*(-?[\\d.]+)[ ,]+(-?[\\d.]+)").findAll(d)) {
            val x = m.groupValues[2].toFloatOrNull()
            val y = m.groupValues[3].toFloatOrNull()
            if (x == null || y == null) {
                Log.w(TAG, "a point of the chart cannot be read: ${m.value}")
                continue
            }
            if (m.groupValues[1] == "M") path.moveTo(x, y) else path.lineTo(x, y)
        }
        return path
    }
}
