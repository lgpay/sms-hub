package com.smshub.client

import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.os.BatteryManager
import android.os.Build
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import org.json.JSONObject
import java.util.concurrent.TimeUnit

object HttpPusher {
    private val JSON_MEDIA = "application/json; charset=utf-8".toMediaType()
    private val flushLock = Any()

    private val client: OkHttpClient = OkHttpClient.Builder()
        .connectTimeout(15, TimeUnit.SECONDS)
        .readTimeout(15, TimeUnit.SECONDS)
        .writeTimeout(15, TimeUnit.SECONDS)
        .build()

    fun ping(context: Context): Pair<Boolean, String> {
        val appCtx = context.applicationContext
        val cfg = AppConfig(appCtx)
        val url = SmsParser.buildHttpApiUrl(cfg.serverUrl, "/api/device/ping")
            ?: return false to "服务器地址无效"
        val token = cfg.deviceToken.trim()
        if (token.isEmpty()) return false to "请填写 Device Token"

        val bodyJson = buildMetadataJson(appCtx).toString()
        val req = Request.Builder()
            .url(url)
            .header("Authorization", "Bearer $token")
            .post(bodyJson.toRequestBody(JSON_MEDIA))
            .build()

        return try {
            client.newCall(req).execute().use { resp ->
                val raw = resp.body?.string().orEmpty()
                if (resp.isSuccessful) {
                    val obj = runCatching { JSONObject(raw) }.getOrNull()
                    val name = obj?.optString("device_name").orEmpty()
                    val msg = if (name.isNotBlank()) "连接成功（设备：$name）" else "连接成功"
                    LogStore.append(appCtx, "HTTP 测试连接成功 -> $name")
                    true to msg
                } else {
                    val err = parseError(raw, resp.code)
                    LogStore.append(appCtx, "HTTP 测试连接失败: $err")
                    false to err
                }
            }
        } catch (e: Exception) {
            val msg = e.message ?: e.javaClass.simpleName
            LogStore.append(appCtx, "HTTP 测试连接异常: $msg")
            false to msg
        }
    }

    fun flushOfflineQueue(context: Context): Boolean {
        val appCtx = context.applicationContext
        synchronized(flushLock) {
            val cfg = AppConfig(appCtx)
            val url = SmsParser.buildHttpApiUrl(cfg.serverUrl, "/api/device/sms") ?: return false
            val token = cfg.deviceToken.trim()
            if (token.isEmpty()) return false

            val queue = OfflineQueueDb.getInstance(appCtx)
            while (true) {
                val batch = queue.peekBatch(50)
                if (batch.isEmpty()) {
                    return true
                }
                for (item in batch) {
                    val payloadJson = extractSmsPayload(item.envelopeJson)
                    val req = Request.Builder()
                        .url(url)
                        .header("Authorization", "Bearer $token")
                        .post(payloadJson.toRequestBody(JSON_MEDIA))
                        .build()
                    val ok = try {
                        client.newCall(req).execute().use { resp ->
                            if (resp.isSuccessful) {
                                queue.removeById(item.msgId)
                                true
                            } else {
                                val raw = resp.body?.string().orEmpty()
                                LogStore.append(appCtx, "推送短信失败: ${parseError(raw, resp.code)}")
                                false
                            }
                        }
                    } catch (e: Exception) {
                        LogStore.append(appCtx, "推送短信网络异常: ${e.message ?: e.javaClass.simpleName}")
                        false
                    }
                    if (!ok) {
                        return false
                    }
                }
                LogStore.append(appCtx, "已推送 ${batch.size} 条短信到服务器")
            }
        }
    }

    fun syncHistory(context: Context, limit: Int = 50): Pair<Boolean, String> {
        val appCtx = context.applicationContext
        val cfg = AppConfig(appCtx)
        val url = SmsParser.buildHttpApiUrl(cfg.serverUrl, "/api/device/sync")
            ?: return false to "服务器地址无效"
        val token = cfg.deviceToken.trim()
        if (token.isEmpty()) return false to "请填写 Device Token"

        val items = SmsSyncHelper.readHistory(appCtx, limit, "all")
        val payload = JSONObject().apply {
            put("sync_id", "manual_${System.currentTimeMillis()}")
            put("messages", items)
        }
        val req = Request.Builder()
            .url(url)
            .header("Authorization", "Bearer $token")
            .post(payload.toString().toRequestBody(JSON_MEDIA))
            .build()

        return try {
            client.newCall(req).execute().use { resp ->
                val raw = resp.body?.string().orEmpty()
                if (resp.isSuccessful) {
                    val inserted = runCatching { JSONObject(raw).optInt("inserted", 0) }.getOrDefault(0)
                    val msg = "读取 ${items.length()} 条历史短信，新增入库 $inserted 条"
                    LogStore.append(appCtx, msg)
                    true to msg
                } else {
                    val err = parseError(raw, resp.code)
                    LogStore.append(appCtx, "历史短信同步失败: $err")
                    false to err
                }
            }
        } catch (e: Exception) {
            val msg = e.message ?: e.javaClass.simpleName
            LogStore.append(appCtx, "历史短信同步异常: $msg")
            false to msg
        }
    }

    private fun extractSmsPayload(envelopeJson: String): String {
        return try {
            val env = JSONObject(envelopeJson)
            env.optJSONObject("payload")?.toString() ?: envelopeJson
        } catch (_: Exception) {
            envelopeJson
        }
    }

    private fun buildMetadataJson(context: Context): JSONObject {
        val batteryIntent = context.registerReceiver(null, IntentFilter(Intent.ACTION_BATTERY_CHANGED))
        val level = batteryIntent?.getIntExtra(BatteryManager.EXTRA_LEVEL, -1) ?: -1
        val scale = batteryIntent?.getIntExtra(BatteryManager.EXTRA_SCALE, 100) ?: 100
        val pct = if (level >= 0 && scale > 0) (level * 100) / scale else -1
        val status = batteryIntent?.getIntExtra(BatteryManager.EXTRA_STATUS, -1) ?: -1
        val charging = status == BatteryManager.BATTERY_STATUS_CHARGING ||
            status == BatteryManager.BATTERY_STATUS_FULL
        val appVer = runCatching {
            context.packageManager.getPackageInfo(context.packageName, 0).versionName ?: "0.2.0"
        }.getOrDefault("0.2.0")

        return JSONObject().apply {
            put("model", "${Build.MANUFACTURER} ${Build.MODEL}".trim())
            put("android_version", Build.VERSION.RELEASE)
            put("app_version", appVer)
            put("battery_level", pct)
            put("is_charging", charging)
            put("sims", SimHelper.toJsonArray(SimHelper.getActiveSims(context)))
        }
    }

    private fun parseError(raw: String, code: Int): String {
        val apiErr = runCatching { JSONObject(raw).optString("error") }.getOrDefault("")
        return if (apiErr.isNotBlank()) "HTTP $code: $apiErr" else "HTTP $code"
    }
}
