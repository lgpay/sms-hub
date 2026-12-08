package com.smshub.client

import android.content.Context

class AppConfig(context: Context) {
    private val prefs = context.getSharedPreferences("sms_hub_config", Context.MODE_PRIVATE)

    var serverUrl: String
        get() = prefs.getString(KEY_SERVER_URL, "") ?: ""
        set(value) = prefs.edit().putString(KEY_SERVER_URL, value.trim()).apply()

    var deviceToken: String
        get() = prefs.getString(KEY_DEVICE_TOKEN, "") ?: ""
        set(value) = prefs.edit().putString(KEY_DEVICE_TOKEN, value.trim()).apply()

    var receiveEnabled: Boolean
        get() = prefs.getBoolean(KEY_RECEIVE_ENABLED, true)
        set(value) = prefs.edit().putBoolean(KEY_RECEIVE_ENABLED, value).apply()

    var remoteSendEnabled: Boolean
        get() = prefs.getBoolean(KEY_REMOTE_SEND_ENABLED, false)
        set(value) = prefs.edit().putBoolean(KEY_REMOTE_SEND_ENABLED, value).apply()

    var autoStart: Boolean
        get() = prefs.getBoolean(KEY_AUTO_START, false)
        set(value) = prefs.edit().putBoolean(KEY_AUTO_START, value).apply()

    var serviceEnabled: Boolean
        get() = prefs.getBoolean(KEY_SERVICE_ENABLED, false)
        set(value) = prefs.edit().putBoolean(KEY_SERVICE_ENABLED, value).apply()

    companion object {
        private const val KEY_SERVER_URL = "server_url"
        private const val KEY_DEVICE_TOKEN = "device_token"
        private const val KEY_RECEIVE_ENABLED = "receive_enabled"
        private const val KEY_REMOTE_SEND_ENABLED = "remote_send_enabled"
        private const val KEY_AUTO_START = "auto_start"
        private const val KEY_SERVICE_ENABLED = "service_enabled"
    }
}
