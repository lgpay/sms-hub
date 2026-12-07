package com.smshub.client

import android.content.Context
import android.os.Handler
import android.os.Looper
import org.json.JSONArray
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale
import java.util.concurrent.CopyOnWriteArraySet

object LogStore {
    private const val PREFS_NAME = "sms_hub_logs"
    private const val KEY_LOGS = "logs_json"
    private const val MAX_LOGS = 30

    private val lock = Any()
    private val entries = ArrayDeque<String>()
    private val listeners = CopyOnWriteArraySet<() -> Unit>()
    private val mainHandler = Handler(Looper.getMainLooper())
    @Volatile
    private var loaded = false

    fun addListener(listener: () -> Unit) {
        listeners.add(listener)
    }

    fun removeListener(listener: () -> Unit) {
        listeners.remove(listener)
    }

    fun append(context: Context, message: String) {
        val ts = SimpleDateFormat("HH:mm:ss", Locale.getDefault()).format(Date())
        val line = "[$ts] $message"
        val appCtx = context.applicationContext
        synchronized(lock) {
            ensureLoaded(appCtx)
            entries.addFirst(line)
            while (entries.size > MAX_LOGS) {
                entries.removeLast()
            }
            persist(appCtx)
        }
        notifyListeners()
    }

    fun list(context: Context): List<String> {
        val appCtx = context.applicationContext
        synchronized(lock) {
            ensureLoaded(appCtx)
            return entries.toList()
        }
    }

    fun clear(context: Context) {
        val appCtx = context.applicationContext
        synchronized(lock) {
            entries.clear()
            loaded = true
            persist(appCtx)
        }
        notifyListeners()
    }

    private fun ensureLoaded(context: Context) {
        if (loaded) return
        loaded = true
        val raw = context.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
            .getString(KEY_LOGS, null) ?: return
        try {
            val arr = JSONArray(raw)
            for (i in 0 until arr.length().coerceAtMost(MAX_LOGS)) {
                entries.addLast(arr.getString(i))
            }
        } catch (_: Exception) {
        }
    }

    private fun persist(context: Context) {
        val arr = JSONArray()
        for (item in entries) {
            arr.put(item)
        }
        context.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
            .edit()
            .putString(KEY_LOGS, arr.toString())
            .apply()
    }

    private fun notifyListeners() {
        mainHandler.post {
            for (l in listeners) {
                l()
            }
        }
    }
}
