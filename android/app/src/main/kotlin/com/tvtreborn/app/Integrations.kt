package com.tvtreborn.app

import android.icu.util.TimeZone
import android.os.SystemClock
import android.util.Log
import android.view.View
import com.csuit.shell.ApiException
import com.csuit.shell.ApiUnreachable
import com.csuit.shell.NetflixHistory
import com.csuit.shell.PageHost
import com.csuit.shell.PhoneException
import com.csuit.shell.PrimeVideoHistory
import com.csuit.shell.PushRegistration
import com.csuit.shell.ScrobbleQueue
import com.csuit.shell.SeenEpisode
import com.csuit.shell.StreamHistory
import com.csuit.shell.Surface
import com.csuit.shell.WebAccount
import com.csuit.shell.YouTubeSession
import com.csuit.shell.objects
import com.csuit.shell.strings
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import org.json.JSONArray
import org.json.JSONObject
import java.time.Instant

private const val TAG = "TvtSync"
private const val EVERY_MS = 5 * 60 * 1000L
private const val API = "/api/account/integrations"
// Reading a history opens the service's whole site, so that happens less often.
private const val STREAMS_EVERY_MS = 60 * 60 * 1000L
// The older history shares the server's limit of writes a minute with what the person does.
private const val PACE_MS = 1000L
private const val PAUSE_MS = 60_000L
private val reading = mutableSetOf<String>()
private var last = -EVERY_MS
private var lastStreams = -STREAMS_EVERY_MS

private val accounts: Map<String, WebAccount> = listOf(YouTubeSession, NetflixHistory, PrimeVideoHistory).associateBy { it.key }

/** What the phone itself found out about what was watched, sent to the person's account. */
internal object Sync {
    suspend fun youTube(host: PageHost) {
        val ids = YouTubeSession.fresh(host.activity)
        if (ids.isEmpty()) return
        val said = host.client.json("POST", "$API/youtube/sync", JSONObject().put("video_ids", JSONArray(ids)))
        val handled = said.optJSONArray("handled") ?: JSONArray()
        YouTubeSession.markSent(host.activity, List(handled.length()) { handled.optString(it) })
    }

    /** Hands the finished episodes to the queue of the detected ones, which sends them. */
    private suspend fun stream(host: PageHost, account: StreamHistory) = account.fresh(host.activity) { seen ->
        for (e in seen.asReversed()) ScrobbleQueue.add(host.activity, event(account, e))
        scrobbles(host)
    }

    private fun event(account: StreamHistory, e: SeenEpisode): JSONObject = JSONObject()
        .put("id", "${account.key}:${e.id}")
        .put("service", account.service)
        .put("title", e.show)
        .put("subtitle", "S${e.season}:E${e.episode}")
        .put("watched_at", Instant.ofEpochMilli(e.at).toString())

    /**
     * Sends what a history has from before the account was connected. That can be years, so it
     * runs behind the pages, slowly, and goes on another time when the app is closed.
     */
    fun older(host: PageHost, account: StreamHistory) {
        if (!account.hasOlder(host.activity) || !reading.add(account.key)) return
        host.scope.launch {
            try {
                quietly("older ${account.key}") {
                    account.older(host.activity) { seen ->
                        for (e in seen) {
                            slowly { host.client.json("POST", "$API/scrobble", event(account, e)) }
                            delay(PACE_MS)
                        }
                    }
                }
            } finally {
                reading.remove(account.key)
            }
        }
    }

    /** Waits when the server has had enough for the moment, instead of giving up. */
    private suspend fun slowly(send: suspend () -> Unit) {
        repeat(3) {
            try {
                return send()
            } catch (e: ApiException) {
                if (e.status != 429) throw e
                Log.w(TAG, "the server asks for a pause", e)
                delay(PAUSE_MS)
            }
        }
        send()
    }

    suspend fun account(host: PageHost, account: WebAccount) {
        if (account is StreamHistory) {
            stream(host, account)
            older(host, account)
        } else {
            youTube(host)
        }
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
        val streams = at - lastStreams >= STREAMS_EVERY_MS
        if (streams) lastStreams = at
        host.scope.launch {
            for (a in accounts.values) {
                if (a.connected(host.activity) && (streams || a !is StreamHistory)) quietly(a.key) { account(host, a) }
            }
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

/** What the app does with the phone: notifications, watch histories and the players it listens to. */
internal fun integrationsView(scope: Surface.PartScope, n: JSONObject): View {
    val look = scope.look
    val host = scope.host
    val labels = n.strings("labels")
    fun text(key: String) = labels["int_$key"].orEmpty()
    val states = mutableListOf<() -> Unit>()

    fun run(kind: String) = host.work {
        val account = accounts[kind.substringBefore('-')]
        try {
            when (if (account == null) kind else kind.substringAfter('-')) {
                "push" -> {
                    PushRegistration.now(host, "/api/account/push")
                    host.notice("success", text("push_done"))
                }
                "connect" -> if (account!!.signIn(host.activity)) {
                    states.forEach { it() }
                    Sync.account(host, account)
                    host.notice("success", text(if (account is StreamHistory && account.hasOlder(host.activity)) "older" else "synced"))
                }
                "sync" -> {
                    Sync.account(host, account!!)
                    host.notice("success", text(if (account is StreamHistory && account.hasOlder(host.activity)) "older" else "synced"))
                }
                "off" -> account!!.signOut(host.activity)
                "scrobble-access" -> ScrobbleQueue.openAccess(host.activity)
                "scrobble-sync" -> {
                    Sync.scrobbles(host)
                    host.notice("success", text("scrobble_done"))
                }
                else -> Log.e(TAG, "no function for the button '$kind'")
            }
        } catch (e: PhoneException) {
            Log.e(TAG, "$kind did not work code=${e.code}", e)
            host.notice("error", text(when (e.code) {
                "no_distributor" -> "no_distributor"
                "not_signed_in" -> "signed_out"
                else -> "failed"
            }))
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
                val account = accounts[state]
                val on = account?.connected(host.activity) ?: ScrobbleQueue.allowed(host.activity)
                shown.text = text(if (account != null) (if (on) "connected" else "not_connected") else if (on) "access_on" else "access_off")
                shown.setTextColor(if (on) look.good else look.muted)
            }
            words.addView(shown)
        }
        look.stack(col, words)
        r.optJSONArray("buttons").objects().forEachIndexed { i, b ->
            val does = b.optString("do")
            val button = look.button(b.optString("label"), "", if (does.endsWith("-off")) "bad" else if (i == 0) "" else "soft") { run(does) }
            accounts[does.substringBefore('-')]?.let { a ->
                states.add { button.visibility = if (a.connected(host.activity) == does.endsWith("-connect")) View.GONE else View.VISIBLE }
            }
            look.stack(col, button)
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
