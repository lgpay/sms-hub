package com.smshub.client

import org.json.JSONObject
import java.net.URI
import java.net.URLDecoder
import java.security.MessageDigest

object SmsParser {
    fun buildServerBaseUrl(rawInput: String): String? {
        val trimmed = rawInput.trim()
        if (trimmed.isEmpty()) return null

        val withScheme = when {
            trimmed.startsWith("wss://", ignoreCase = true) -> "https://" + trimmed.substring(6)
            trimmed.startsWith("ws://", ignoreCase = true) -> "http://" + trimmed.substring(5)
            trimmed.startsWith("https://", ignoreCase = true) || trimmed.startsWith("http://", ignoreCase = true) -> trimmed
            else -> "https://$trimmed"
        }

        val cleaned = withScheme.trimEnd('/')
        val base = if (cleaned.endsWith("/ws/device", ignoreCase = true)) {
            cleaned.substring(0, cleaned.length - "/ws/device".length)
        } else {
            cleaned
        }
        return try {
            val uri = URI(base)
            if (uri.host.isNullOrBlank()) null else uri.toString().trimEnd('/')
        } catch (_: Exception) {
            null
        }
    }

    fun buildHttpApiUrl(rawInput: String, apiPath: String): String? {
        val base = buildServerBaseUrl(rawInput) ?: return null
        val path = if (apiPath.startsWith("/")) apiPath else "/$apiPath"
        return try {
            val uri = URI("$base$path")
            if (uri.host.isNullOrBlank()) null else uri.toString()
        } catch (_: Exception) {
            null
        }
    }

    /**
     * Parses Web console pairing QR content.
     * Supports JSON `{"server":"https://...","token":"dev_..."}`
     * and URI `smshub://pair?server=...&token=...`.
     */
    fun parsePairingQr(rawContent: String): Pair<String, String>? {
        val trimmed = rawContent.trim()
        if (trimmed.isEmpty()) return null

        return try {
            var rawServer = ""
            var rawToken = ""
            if (trimmed.startsWith("{")) {
                val obj = JSONObject(trimmed)
                rawServer = obj.optString("server", obj.optString("url", "")).trim()
                rawToken = obj.optString("token", obj.optString("device_token", "")).trim()
            } else if (trimmed.startsWith("smshub://", ignoreCase = true)) {
                val uri = URI(trimmed)
                val query = uri.rawQuery ?: return null
                for (part in query.split("&")) {
                    val idx = part.indexOf('=')
                    if (idx <= 0) continue
                    val key = URLDecoder.decode(part.substring(0, idx), "UTF-8").lowercase()
                    val value = URLDecoder.decode(part.substring(idx + 1), "UTF-8").trim()
                    when (key) {
                        "server", "url" -> rawServer = value
                        "token", "device_token" -> rawToken = value
                    }
                }
            } else {
                return null
            }

            val normalizedServer = buildServerBaseUrl(rawServer) ?: return null
            if (rawToken.isBlank()) return null
            normalizedServer to rawToken
        } catch (_: Exception) {
            null
        }
    }

    fun sha256Hex(input: String): String {
        val digest = MessageDigest.getInstance("SHA-256").digest(input.toByteArray(Charsets.UTF_8))
        val sb = StringBuilder(digest.size * 2)
        for (b in digest) {
            sb.append(String.format("%02x", b.toInt() and 0xff))
        }
        return sb.toString()
    }
}
