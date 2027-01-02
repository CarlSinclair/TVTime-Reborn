package com.tvtreborn.app

import android.app.Application
import com.csuit.shell.Shell
import com.csuit.shell.ShellConfig

class TvtApplication : Application() {
    override fun onCreate() {
        super.onCreate()
        Shell.install(
            this,
            ShellConfig(
                appName = getString(R.string.app_name),
                hostPrefix = "https://",
                hostSuffix = "",
                fullDomain = true,
                pushChannelName = getString(R.string.push_channel),
                bottomNavPaths = listOf("/", "/shows", "/calendar"),
                mediaScrobble = true,
                nodes = mapOf(
                    "posters" to ::postersView,
                    "stars" to ::starsView,
                    "bars" to ::barsView,
                    "chart" to ::chartView,
                    "comments" to { scope, n -> CommentsView(scope, n).view },
                    "integrations" to ::integrationsView,
                ),
                natives = mapOf("timezone" to ::timeZone),
                onSignedIn = { Sync.now(it) },
            ),
        )
    }
}
