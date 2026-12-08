package com.smshub.client

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.provider.Telephony
import android.telephony.SubscriptionManager
import org.json.JSONObject
import java.util.UUID
import java.util.concurrent.Executors

class SmsReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        if (intent.action != Telephony.Sms.Intents.SMS_RECEIVED_ACTION) return

        val appCtx = context.applicationContext
        if (!AppConfig(appCtx).receiveEnabled) return

        val msgs = Telephony.Sms.Intents.getMessagesFromIntent(intent)
        if (msgs.isNullOrEmpty()) return

        val extras = intent.extras
        val subId = extras?.let {
            val candidates = intArrayOf(
                it.getInt(SubscriptionManager.EXTRA_SUBSCRIPTION_INDEX, -1),
                it.getInt("subscription", -1),
                it.getInt("sub_id", -1),
            )
            candidates.firstOrNull { id -> id > 0 } ?: -1
        } ?: -1

        val slotExtra = extras?.let {
            val candidates = intArrayOf(
                it.getInt("android.telephony.extra.SLOT_INDEX", -1),
                it.getInt("slot", -1),
            )
            candidates.firstOrNull { s -> s >= 0 } ?: -1
        } ?: -1

        val (slot, carrier) = SimHelper.resolveSlotAndCarrier(appCtx, subId, slotExtra)

        // Group multipart PDUs in the same broadcast by sender address while preserving order.
        val grouped = LinkedHashMap<String, Pair<StringBuilder, Long>>()
        for (sms in msgs) {
            val addr = sms.displayOriginatingAddress ?: sms.originatingAddress ?: ""
            val bodyPart = sms.displayMessageBody ?: sms.messageBody ?: ""
            val ts = sms.timestampMillis.takeIf { it > 0 } ?: System.currentTimeMillis()
            val entry = grouped[addr]
            if (entry == null) {
                grouped[addr] = StringBuilder(bodyPart) to ts
            } else {
                entry.first.append(bodyPart)
            }
        }

        val queue = OfflineQueueDb.getInstance(appCtx)
        for ((address, pair) in grouped) {
            val body = pair.first.toString()
            val receivedAt = pair.second
            val msgId = UUID.randomUUID().toString()

            val payload = JSONObject().apply {
                put("client_msg_id", msgId)
                put("slot", slot)
                put("sub_id", subId)
                put("carrier", carrier)
                put("address", address)
                put("body", body)
                put("received_at", receivedAt)
            }
            val envelope = JSONObject().apply {
                put("type", "sms_received")
                put("id", msgId)
                put("ts", System.currentTimeMillis())
                put("payload", payload)
            }
            queue.enqueue(msgId, envelope.toString(), receivedAt)
            LogStore.append(appCtx, "收到短信 [SIM$slot] $address (${body.length}字)")
        }

        if (GatewayService.latestSnapshot.running) {
            GatewayService.notifyNewSms(appCtx)
        } else {
            val pending = goAsync()
            pushExecutor.execute {
                try {
                    val ok = HttpPusher.flushOfflineQueue(appCtx)
                    if (!ok) {
                        SmsFlushJobService.schedule(appCtx)
                    }
                } finally {
                    pending.finish()
                }
            }
        }
    }

    companion object {
        private val pushExecutor = Executors.newSingleThreadExecutor()
    }
}
