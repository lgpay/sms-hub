package com.smshub.client

import android.Manifest
import android.content.Context
import android.content.pm.PackageManager
import android.provider.Telephony
import androidx.core.content.ContextCompat
import org.json.JSONArray
import org.json.JSONObject

object SmsSyncHelper {
    fun readHistory(context: Context, limit: Int, box: String): JSONArray {
        val result = JSONArray()
        if (ContextCompat.checkSelfPermission(context, Manifest.permission.READ_SMS)
            != PackageManager.PERMISSION_GRANTED
        ) {
            return result
        }

        val boundedLimit = limit.coerceIn(1, 500)
        val selection = when (box.lowercase()) {
            "inbox" -> "${Telephony.Sms.TYPE} = ${Telephony.Sms.MESSAGE_TYPE_INBOX}"
            "sent" -> "${Telephony.Sms.TYPE} = ${Telephony.Sms.MESSAGE_TYPE_SENT}"
            else -> "${Telephony.Sms.TYPE} IN (${Telephony.Sms.MESSAGE_TYPE_INBOX}, ${Telephony.Sms.MESSAGE_TYPE_SENT})"
        }

        val uri = Telephony.Sms.CONTENT_URI
        val projection = arrayOf(
            Telephony.Sms._ID,
            Telephony.Sms.ADDRESS,
            Telephony.Sms.BODY,
            Telephony.Sms.DATE,
            Telephony.Sms.TYPE,
            "sub_id",
        )

        try {
            context.contentResolver.query(
                uri,
                projection,
                selection,
                null,
                "${Telephony.Sms.DATE} DESC LIMIT $boundedLimit"
            )?.use { cursor ->
                val idxId = cursor.getColumnIndex(Telephony.Sms._ID)
                val idxAddress = cursor.getColumnIndex(Telephony.Sms.ADDRESS)
                val idxBody = cursor.getColumnIndex(Telephony.Sms.BODY)
                val idxDate = cursor.getColumnIndex(Telephony.Sms.DATE)
                val idxType = cursor.getColumnIndex(Telephony.Sms.TYPE)
                val idxSubId = cursor.getColumnIndex("sub_id")

                while (cursor.moveToNext()) {
                    val rowId = if (idxId >= 0) cursor.getLong(idxId) else 0L
                    val address = if (idxAddress >= 0) cursor.getString(idxAddress).orEmpty() else ""
                    val body = if (idxBody >= 0) cursor.getString(idxBody).orEmpty() else ""
                    val date = if (idxDate >= 0) cursor.getLong(idxDate) else System.currentTimeMillis()
                    val type = if (idxType >= 0) cursor.getInt(idxType) else Telephony.Sms.MESSAGE_TYPE_INBOX
                    val subId = if (idxSubId >= 0) cursor.getInt(idxSubId) else -1

                    val direction = if (type == Telephony.Sms.MESSAGE_TYPE_SENT) "out" else "in"
                    val (slot, carrier) = SimHelper.resolveSlotAndCarrier(context, subId, -1)
                    val clientMsgId = "sync_" + SmsParser.sha256Hex("sync|$rowId|$type|$address|$date|$body")

                    result.put(JSONObject().apply {
                        put("client_msg_id", clientMsgId)
                        put("direction", direction)
                        put("slot", slot)
                        put("sub_id", subId)
                        put("carrier", carrier)
                        put("address", address)
                        put("body", body)
                        put("received_at", date)
                    })
                }
            }
        } catch (e: Exception) {
            LogStore.append(context, "读取历史短信失败: ${e.message}")
        }
        return result
    }
}
