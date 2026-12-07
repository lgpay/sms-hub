package com.smshub.client

import android.app.Activity
import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.os.Build
import android.os.Handler
import android.os.Looper
import android.telephony.SmsManager
import android.telephony.SubscriptionManager
import androidx.core.content.ContextCompat
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicInteger
import java.util.concurrent.atomic.AtomicReference

object SmsSender {
    private val mainHandler = Handler(Looper.getMainLooper())

    fun sendSms(
        context: Context,
        taskId: String,
        slot: Int,
        to: String,
        text: String,
        onResult: (ok: Boolean, error: String) -> Unit,
    ) {
        val appCtx = context.applicationContext
        val subId = SimHelper.resolveSubIdForSlot(appCtx, slot)
        val smsManager = getSmsManager(appCtx, subId)
        val parts = smsManager.divideMessage(text)
        if (parts.isNullOrEmpty()) {
            onResult(false, "empty message parts")
            return
        }

        val action = "com.smshub.client.SMS_SENT.$taskId"
        val finished = AtomicBoolean(false)
        val remaining = AtomicInteger(parts.size)
        val firstError = AtomicReference("")
        lateinit var timeoutRunnable: Runnable

        val receiver = object : BroadcastReceiver() {
            override fun onReceive(ctx: Context?, intent: Intent?) {
                if (resultCode != Activity.RESULT_OK) {
                    firstError.compareAndSet("", describeSmsError(resultCode))
                }
                if (remaining.decrementAndGet() <= 0) {
                    finish()
                }
            }

            fun finish() {
                if (!finished.compareAndSet(false, true)) return
                mainHandler.removeCallbacks(timeoutRunnable)
                try {
                    appCtx.unregisterReceiver(this)
                } catch (_: Exception) {
                }
                val err = firstError.get()
                if (err.isEmpty()) {
                    onResult(true, "")
                } else {
                    onResult(false, err)
                }
            }
        }

        timeoutRunnable = Runnable {
            if (finished.compareAndSet(false, true)) {
                try {
                    appCtx.unregisterReceiver(receiver)
                } catch (_: Exception) {
                }
                onResult(false, "send callback timeout")
            }
        }

        ContextCompat.registerReceiver(
            appCtx,
            receiver,
            IntentFilter(action),
            ContextCompat.RECEIVER_NOT_EXPORTED
        )
        mainHandler.postDelayed(timeoutRunnable, 30_000L)

        val sentIntents = ArrayList<PendingIntent>(parts.size)
        val baseReq = taskId.hashCode() * 31
        for (i in 0 until parts.size) {
            val intent = Intent(action).apply {
                setPackage(appCtx.packageName)
                putExtra("part", i)
            }
            val pi = PendingIntent.getBroadcast(
                appCtx,
                baseReq + i,
                intent,
                PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE
            )
            sentIntents.add(pi)
        }

        try {
            if (parts.size == 1) {
                smsManager.sendTextMessage(to, null, parts[0], sentIntents[0], null)
            } else {
                smsManager.sendMultipartTextMessage(to, null, parts, sentIntents, null)
            }
        } catch (e: SecurityException) {
            mainHandler.removeCallbacks(timeoutRunnable)
            if (finished.compareAndSet(false, true)) {
                try {
                    appCtx.unregisterReceiver(receiver)
                } catch (_: Exception) {
                }
                onResult(false, "missing SEND_SMS permission: ${e.message}")
            }
        } catch (e: Exception) {
            mainHandler.removeCallbacks(timeoutRunnable)
            if (finished.compareAndSet(false, true)) {
                try {
                    appCtx.unregisterReceiver(receiver)
                } catch (_: Exception) {
                }
                onResult(false, e.message ?: "sendTextMessage failed")
            }
        }
    }

    private fun getSmsManager(context: Context, subId: Int): SmsManager {
        return if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
            val base = context.getSystemService(SmsManager::class.java)
            if (subId != SubscriptionManager.INVALID_SUBSCRIPTION_ID) {
                base.createForSubscriptionId(subId)
            } else {
                base
            }
        } else {
            @Suppress("DEPRECATION")
            if (subId != SubscriptionManager.INVALID_SUBSCRIPTION_ID) {
                SmsManager.getSmsManagerForSubscriptionId(subId)
            } else {
                SmsManager.getDefault()
            }
        }
    }

    private fun describeSmsError(code: Int): String = when (code) {
        SmsManager.RESULT_ERROR_GENERIC_FAILURE -> "GENERIC_FAILURE"
        SmsManager.RESULT_ERROR_RADIO_OFF -> "RADIO_OFF"
        SmsManager.RESULT_ERROR_NULL_PDU -> "NULL_PDU"
        SmsManager.RESULT_ERROR_NO_SERVICE -> "NO_SERVICE"
        SmsManager.RESULT_ERROR_LIMIT_EXCEEDED -> "LIMIT_EXCEEDED"
        SmsManager.RESULT_ERROR_FDN_CHECK_FAILURE -> "FDN_CHECK_FAILURE"
        else -> "ERROR_CODE_$code"
    }
}
