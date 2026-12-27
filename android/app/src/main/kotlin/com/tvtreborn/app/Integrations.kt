package com.tvtreborn.app

import android.icu.util.TimeZone
import android.os.SystemClock
import android.util.Log
import android.view.View
import com.csuit.shell.ApiException
import com.csuit.shell.ApiUnreachable
import com.csuit.shell.PageHost
import com.csuit.shell.PhoneException
import com.csuit.shell.PushRegistration
import com.csuit.shell.ScrobbleQueue
import com.csuit.shell.Surface
import com.csuit.shell.YouTubeSession
import com.csuit.shell.objects
import com.csuit.shell.strings
import kotlinx.coroutines.launch
import org.json.JSONArray
import org.json.JSONObject

private const val TAG = "TvtSync"
private const val EVERY_MS = 5 * 60 * 1000L
private const val API = "/api/account/integrations"
private var last = -EVERY_MS

/** What the phone itself found out about what was watched, sent to the person's account. */
internal object Sync {
    suspend fun youTube(host: PageHost) {
        val ids = YouTubeSession.fresh(host.activity)
        if (ids.isEmpty()) return
        val said = host.client.json("POST", "$API/youtube/sync", JSONObject().put("video_ids", JSONArray(ids)))
        val handled = said.optJSONArray("handled") ?: JSONArray()
        YouTubeSession.markSent(host.activity, List(handled.length()) { handled.optString(it) })
    }

    suspend fun scrobbles(host: PageHost) {
        val done = mutableSetOf<String>()
        try {
            for (e in ScrobbleQueue.all(host.activity)) {
                host.client.json("POST", "$API/scrobble", e)
                done.add(e.optString("id"))
            }
        } finally {
            if (done.isNotEmpty()) ScrobbleQueue.remove(host.activity, done)
        }
    }

    /** Runs in the background after a page, at most every five minutes. */
    fun now(host: PageHost) {
        val at = SystemClock.elapsedRealtime()
        if (at - last < EVERY_MS) return
        last = at
        host.scope.launch {
            if (YouTubeSession.connected(host.activity)) quietly("YouTube") { youTube(host) }
            quietly("detected episodes") { scrobbles(host) }
        }
    }

    private suspend fun quietly(what: String, task: suspend () -> Unit) {
        try {
            task()
        } catch (e: ApiException) {
            Log.w(TAG, "$what were refused status=${e.status} code=${e.code}", e)
        } catch (e: ApiUnreachable) {
            Log.w(TAG, "$what could not be sent now", e)
        } catch (e: PhoneException) {
            Log.w(TAG, "$what could not be read code=${e.code}", e)
        }
    }
}

/** What the app does with the phone: notifications, YouTube and the players it listens to. */
internal fun integrationsView(scope: Surface.PartScope, n: JSONObject): View {
    val look = scope.look
    val host = scope.host
    val labels = n.strings("labels")
    fun text(key: String) = labels["int_$key"].orEmpty()
    val states = mutableListOf<() -> Unit>()

    fun run(kind: String) = host.work {
        try {
            when (kind) {
                "push" -> {
                    PushRegistration.now(host, "/api/account/push")
                    host.notice("success", text("push_done"))
                }
                "yt-connect" -> if (YouTubeSession.signIn(host.activity)) host.notice("success", text("yt_signed_in"))
                "yt-sync" -> {
                    if (YouTubeSession.connected(host.activity) || YouTubeSession.signIn(host.activity)) {
                        Sync.youTube(host)
                        host.notice("success", text("yt_synced"))
                    }
                }
                "scrobble-access" -> ScrobbleQueue.openAccess(host.activity)
                "scrobble-sync" -> {
                    Sync.scrobbles(host)
                    host.notice("success", text("scrobble_done"))
                }
                else -> Log.e(TAG, "no function for the button '$kind'")
            }
        } catch (e: PhoneException) {
            Log.e(TAG, "$kind did not work code=${e.code}", e)
            host.notice("error", text(if (e.code == "no_distributor") "no_distributor" else "failed"))
        } catch (e: java.io.IOException) {
            Log.e(TAG, "$kind could not reach its service", e)
            host.notice("error", text("failed"))
        }
        states.forEach { it() }
    }

    val col = look.column()
    for (r in n.data().optJSONArray("rows").objects()) {
        val words = look.column()
        words.addView(look.label(r.optString("title"), 16f, look.text, true))
        words.addView(look.label(r.optString("text"), 14f, look.muted))
        val state = r.optString("status")
        if (state.isNotEmpty()) {
            val shown = look.label("", 14f, look.muted, true)
            states.add {
                val on = if (state == "youtube") YouTubeSession.connected(host.activity) else ScrobbleQueue.allowed(host.activity)
                shown.text = text(if (state == "youtube") (if (on) "connected" else "not_connected") else if (on) "access_on" else "access_off")
                shown.setTextColor(if (on) look.good else look.muted)
            }
            words.addView(shown)
        }
        look.stack(col, words)
        r.optJSONArray("buttons").objects().forEachIndexed { i, b ->
            look.stack(col, look.button(b.optString("label"), "", if (i == 0) "" else "soft") { run(b.optString("do")) })
        }
    }
    // The access is given in the phone's settings, so it is looked up again on return.
    col.viewTreeObserver.addOnWindowFocusChangeListener { has -> if (has) states.forEach { it() } }
    states.forEach { it() }
    return col
}

/** Takes over the phone's time zone. */
internal fun timeZone(host: PageHost, @Suppress("UNUSED_PARAMETER") fill: Map<String, String>) = host.work {
    host.client.json("POST", "/api/account/timezone", JSONObject().put("timezone", TimeZone.getCanonicalID(java.util.TimeZone.getDefault().id) ?: java.util.TimeZone.getDefault().id))
    host.reload()
}
