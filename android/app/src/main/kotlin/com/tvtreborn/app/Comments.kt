package com.tvtreborn.app

import android.text.InputFilter
import android.text.InputType
import android.util.Log
import android.view.Gravity
import android.view.View
import android.view.ViewGroup
import android.widget.CheckBox
import android.widget.EditText
import android.widget.ImageView
import android.widget.LinearLayout
import com.csuit.shell.ApiException
import com.csuit.shell.ApiUnreachable
import com.csuit.shell.FlowLayout
import com.csuit.shell.PageClient
import com.csuit.shell.Surface
import com.csuit.shell.When
import com.csuit.shell.objects
import com.csuit.shell.strings
import org.json.JSONObject

/** The discussion below an episode, a season, a show or a profile. */
internal class CommentsView(private val scope: Surface.PartScope, n: JSONObject) {
    private val look = scope.look
    private val host = scope.host
    private val labels = n.strings("labels")
    private val data = n.data()
    private val kind = data.optString("kind")
    private val target = data.optString("target")
    private val base = "/api/$kind/$target/comments"
    private val logged = data.optBoolean("logged")
    private val verified = data.optBoolean("verified")
    private val admin = data.optBoolean("admin")
    private val write = data.optBoolean("write")
    private val longest = n.optInt("maxlen")
    private val title = look.label(n.optString("label"), 20f, look.text, true)
    private val name = n.optString("label")
    private val list = look.column()
    private val more = look.button(text("more"), "", "soft") { load(true) }
    private val revealed = mutableSetOf<Long>()
    private var seen = false
    private var next = 0
    private var oldest = ""

    val view: LinearLayout = look.column()

    init {
        view.addView(title)
        if (write) {
            val body = field("", n.optString("ph"))
            val spoiler = box(text("spoiler_box"), false)
            val pic = PicturePicker(host, labels, if (kind == "episode") target else "")
            look.stack(view, body, pic.view, spoiler, look.button(text("post")) {
                send(body, JSONObject().put("spoiler", spoiler.isChecked), pic) { spoiler.isChecked = false }
            })
        } else if (text("note").isNotEmpty()) {
            look.stack(view, look.label(text("note"), 15f, look.muted))
        } else if (text("login").isNotEmpty()) {
            look.stack(view, look.button(text("login"), "", "soft") { host.go("/login") })
        }
        more.visibility = View.GONE
        look.stack(view, list, more)
        if (kind == "profile" && !write) view.visibility = View.GONE
        load(false)
    }

    private fun text(key: String) = labels[key].orEmpty()

    private fun field(value: String, hint: String): EditText = look.entry(value, hint).apply {
        inputType = InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_FLAG_MULTI_LINE or InputType.TYPE_TEXT_FLAG_CAP_SENTENCES
        minLines = 2
        gravity = Gravity.TOP
        if (longest > 0) filters = arrayOf(InputFilter.LengthFilter(longest))
    }

    private fun box(label: String, on: Boolean) = CheckBox(look.context).apply {
        text = label
        isChecked = on
        setTextColor(look.text)
        buttonTintList = android.content.res.ColorStateList.valueOf(look.primary)
    }

    private fun send(body: EditText, extra: JSONObject, pic: PicturePicker, sent: () -> Unit) {
        val words = body.text.toString()
        if (words.isBlank() && pic.name.isEmpty()) {
            body.requestFocus()
            return
        }
        host.work {
            host.client.json("POST", base, extra.put("body", words).put("image", pic.name))
            body.setText("")
            pic.reset()
            sent()
            load(false)
        }
    }

    private fun load(append: Boolean) {
        scope.run {
            val j = try {
                host.client.get(base, mapOf("offset" to if (append) "$next" else "0", "before" to if (append) oldest else ""))
            } catch (e: ApiException) {
                Log.e(TAG, "the comments of $kind $target were refused status=${e.status} code=${e.code}", e)
                host.notice("error", e.message.orEmpty())
                return@run
            } catch (e: ApiUnreachable) {
                Log.w(TAG, "the comments of $kind $target could not be loaded", e)
                host.notice("error", look.context.getString(com.csuit.shell.R.string.shell_action_unknown))
                return@run
            }
            seen = j.optBoolean("viewer_watched")
            val total = j.optInt("total")
            title.text = "$name ($total)"
            val all = j.optJSONArray("comments").objects()
            if (!append) list.removeAllViews()
            if (kind == "profile" && !write) view.visibility = if (total == 0) View.GONE else View.VISIBLE
            if (all.isEmpty() && !append && kind != "profile") list.addView(look.label(text("comments_empty"), 15f, look.muted))
            for (c in all) {
                look.stack(list, comment(c))
                if (c.isNull("parent_id") || c.optLong("parent_id") == 0L) oldest = c.optString("created_at")
            }
            next = j.optInt("next_offset")
            more.visibility = if (j.optBoolean("more")) View.VISIBLE else View.GONE
        }
    }

    private fun comment(c: JSONObject): View {
        val id = c.optLong("id")
        val gone = c.optBoolean("deleted") || c.optBoolean("hidden")
        val card = look.column(12)
        card.background = look.box(look.card, look.border)
        val head = FlowLayout(look.context, look.dp(8))
        val user = c.optString("user")
        if (gone || user == "deleted") {
            head.addView(look.label(text(if (c.optBoolean("hidden")) "hidden_comment" else if (gone) "deleted_comment" else "anonymous"), 15f, look.muted, true))
        } else {
            head.addView(look.label(c.optString("name"), 15f, look.primary, true).apply { setOnClickListener { host.go("/u/" + PageClient.enc(user)) } })
        }
        When.show(look.context, c.optString("created_at").replace(' ', 'T') + "Z", "datetime", host.zone)?.let { head.addView(look.label(it, 13f, look.muted)) }
        if (c.optBoolean("edited") && !gone) head.addView(look.label(text("edited"), 13f, look.muted))
        card.addView(head)
        val out = LinearLayout(look.context)
        out.addView(card, LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT).apply {
            if (!c.isNull("parent_id") && c.optLong("parent_id") != 0L) marginStart = look.dp(24)
        })
        if (gone) return out

        val body = look.column()
        val picture = if (c.isNull("image")) "" else c.optString("image")
        fun uncover() {
            body.removeAllViews()
            if (c.optString("body").isNotEmpty()) body.addView(look.label(c.optString("body"), 16f).apply { setTextIsSelectable(true) })
            if (picture.isNotEmpty()) {
                val v = ImageView(look.context).apply {
                    adjustViewBounds = true
                    maxHeight = look.dp(360)
                    scaleType = ImageView.ScaleType.FIT_START
                    setOnClickListener { enlarge(picture) }
                }
                look.stack(body, v)
                host.images.into(v, picture, look.dp(360))
            }
        }
        val foreign = c.optString("host").isNotEmpty() && !c.isNull("host")
        val mine = c.optBoolean("mine")
        val spoiler = c.optBoolean("spoiler")
        if (spoiler && !seen && !mine && id !in revealed) {
            body.addView(look.label(text("spoiler_label"), 15f, look.muted))
            val row = FlowLayout(look.context, look.dp(8))
            row.addView(look.button(text("show"), "eye", "soft") {
                revealed.add(id)
                uncover()
            })
            if (logged && !foreign) row.addView(look.button(text("report_not_spoiler"), "", "soft") { report(id, "not_spoiler") { revealed.add(id) } })
            look.stack(body, row)
        } else {
            uncover()
            if (spoiler) head.addView(look.label(text("spoiler_tag"), 13f, look.warn))
        }
        look.stack(card, body)

        val acts = FlowLayout(look.context, look.dp(4))
        fun act(label: String, off: Boolean = false, run: () -> Unit) = acts.addView(look.label(label, 14f, if (off) look.faint(look.muted, 110) else look.muted, true).apply {
            setPadding(look.dp(8), look.dp(10), look.dp(8), look.dp(10))
            isEnabled = !off
            isFocusable = true
            if (!off) setOnClickListener { run() }
        })
        fun mark(icon: String, tone: String, label: String, run: () -> Unit) = acts.addView(look.button("", icon, tone) { run() }.apply { contentDescription = label })
        if (verified) act(text("reply")) { reply(card, id) }
        if (foreign) {
            if (logged) {
                act(text("report_abuse")) { why { reason -> change("/api/remote-comments/${-id}/report", JSONObject().put("reason", reason), text("reported")) } }
                act(text("block")) { sure("block_confirm", "block") { change("/api/users/block", JSONObject().put("username", user)) } }
            }
        } else if (mine) {
            mark("pen", "", text("edit")) { edit(body, c) { uncover() } }
            mark("trash", "bad", text("delete")) { sure("delete_confirm", "delete") { change("/api/comments/$id/delete") } }
        } else if (logged) {
            val told = c.optJSONObject("reported") ?: JSONObject()
            val which = if (spoiler) "not_spoiler" else "spoiler"
            act(text("report_$which"), told.optBoolean(which)) { report(id, which) }
            act(text("report_abuse"), told.optBoolean("abuse")) { report(id, "abuse") }
            act(text("block")) { sure("block_confirm", "block") { change("/api/comments/$id/block") } }
        }
        if (admin && !mine && !foreign) mark("trash", "bad", text("admin_delete")) { sure("delete_confirm", "delete") { change("/api/admin/comments/$id/delete") } }
        if (acts.childCount > 0) card.addView(acts)
        return out
    }

    private fun sure(ask: String, ok: String, done: () -> Unit) = host.confirm("", text(ask), text(ok)) { done() }

    private fun why(done: (String) -> Unit) {
        val reason = JSONObject().put("t", "input").put("name", "reason").put("label", text("report_reason")).put("maxlen", 500)
        host.confirm(text("report_abuse"), "", text("confirm_ok").ifEmpty { text("report_abuse") }, listOf(reason)) { done(it["reason"].orEmpty()) }
    }

    private fun change(path: String, body: JSONObject = JSONObject(), said: String = "") = host.work {
        host.client.json("POST", path, body)
        if (said.isNotEmpty()) host.notice("success", said)
        load(false)
    }

    private fun report(id: Long, what: String, first: () -> Unit = {}) {
        fun go(reason: String) = host.work {
            host.client.json("POST", "/api/comments/$id/report", JSONObject().put("kind", what).put("reason", reason))
            first()
            host.notice("success", text("reported"))
            load(false)
        }
        if (what == "abuse") why { go(it) } else go("")
    }

    private fun reply(card: LinearLayout, id: Long) {
        card.findViewWithTag<View>(REPLY)?.let {
            card.removeView(it)
            return
        }
        val form = look.column()
        form.tag = REPLY
        val body = field("", "")
        val pic = PicturePicker(host, labels, if (kind == "episode") target else "")
        look.stack(form, body, pic.view, look.button(text("post_reply")) { send(body, JSONObject().put("parent_id", id), pic) {} })
        look.stack(card, form)
        body.requestFocus()
    }

    private fun edit(place: LinearLayout, c: JSONObject, back: () -> Unit) {
        place.removeAllViews()
        val body = field(c.optString("body"), "")
        val spoiler = box(text("mark_spoiler"), c.optBoolean("spoiler"))
        val row = FlowLayout(look.context, look.dp(8))
        row.addView(look.button(text("save")) {
            change("/api/comments/${c.optLong("id")}/edit", JSONObject().put("body", body.text.toString()).put("spoiler", spoiler.isChecked))
        })
        row.addView(look.button(text("cancel"), "", "soft") { back() })
        look.stack(place, body, spoiler, row)
        body.requestFocus()
    }

    private fun enlarge(src: String) {
        val v = ImageView(look.context).apply { adjustViewBounds = true }
        host.images.into(v, src, 1600)
        host.window("", v, whole = true).show()
    }

    private companion object {
        const val TAG = "TvtComments"
        const val REPLY = "reply"
    }
}
