package com.smshub.client

import java.net.URI
import java.security.MessageDigest

object SmsParser {
    private val RECONNECT_DELAYS_MS = longArrayOf(2_000L, 5_000L, 10_000L, 30_000L)

    fun buildWsUrl(rawInput: String): String? {
        val trimmed = rawInput.trim()
        if (trimmed.isEmpty()) return null

        val withScheme = when {
            trimmed.startsWith("https://", ignoreCase = true) -> "wss://" + trimmed.substring(8)
            trimmed.startsWith("http://", ignoreCase = true) -> "ws://" + trimmed.substring(7)
            trimmed.startsWith("wss://", ignoreCase = true) || trimmed.startsWith("ws://", ignoreCase = true) -> trimmed
            else -> "wss://$trimmed"
        }

        val cleaned = withScheme.trimEnd('/')
        val finalStr = if (cleaned.endsWith("/ws/device", ignoreCase = true)) {
            cleaned
        } else {
            "$cleaned/ws/device"
        }

        return try {
            val uri = URI(finalStr)
            if (uri.host.isNullOrBlank()) null else uri.toString()
        } catch (_: Exception) {
            null
        }
    }

    fun buildHttpApiUrl(rawInput: String, apiPath: String): String? {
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
        val path = if (apiPath.startsWith("/")) apiPath else "/$apiPath"
        return try {
            val uri = URI("$base$path")
            if (uri.host.isNullOrBlank()) null else uri.toString()
        } catch (_: Exception) {
            null
        }
    }

    fun computeReconnectDelayMs(attempt: Int): Long {
        val idx = attempt.coerceIn(0, RECONNECT_DELAYS_MS.lastIndex)
        return RECONNECT_DELAYS_MS[idx]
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
