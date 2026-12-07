package com.smshub.client

import android.Manifest
import android.annotation.SuppressLint
import android.content.Context
import android.content.pm.PackageManager
import android.os.Build
import android.telephony.SmsManager
import android.telephony.SubscriptionInfo
import android.telephony.SubscriptionManager
import androidx.core.content.ContextCompat
import org.json.JSONArray
import org.json.JSONObject

data class SimSlotInfo(
    val slot: Int,
    val subId: Int,
    val carrier: String,
    val number: String,
) {
    fun toJson(): JSONObject = JSONObject().apply {
        put("slot", slot)
        put("sub_id", subId)
        put("carrier", carrier)
        put("number", number)
    }
}

object SimHelper {
    @SuppressLint("MissingPermission")
    fun getActiveSims(context: Context): List<SimSlotInfo> {
        if (ContextCompat.checkSelfPermission(context, Manifest.permission.READ_PHONE_STATE)
            != PackageManager.PERMISSION_GRANTED
        ) {
            return emptyList()
        }
        val sm = context.getSystemService(SubscriptionManager::class.java) ?: return emptyList()
        val list: List<SubscriptionInfo> = try {
            sm.activeSubscriptionInfoList ?: emptyList()
        } catch (_: SecurityException) {
            emptyList()
        }
        return list.map { info ->
            val slot = if (info.simSlotIndex >= 0) info.simSlotIndex + 1 else 0
            // Prefer displayName (e.g. "中国电信", "CMHK") because carrierName on some ROMs prefixes emergency status.
            val display = info.displayName?.toString()?.trim().orEmpty()
            val carrier = display.ifEmpty { info.carrierName?.toString()?.trim().orEmpty() }
            val number = readPhoneNumberSafe(sm, info)
            SimSlotInfo(
                slot = slot,
                subId = info.subscriptionId,
                carrier = carrier,
                number = number,
            )
        }.sortedBy { it.slot }
    }

    @SuppressLint("MissingPermission")
    private fun readPhoneNumberSafe(sm: SubscriptionManager, info: SubscriptionInfo): String {
        return try {
            if (Build.VERSION.SDK_INT >= 33) {
                sm.getPhoneNumber(info.subscriptionId).trim()
            } else {
                @Suppress("DEPRECATION")
                info.number?.trim().orEmpty()
            }
        } catch (_: SecurityException) {
            ""
        } catch (_: Throwable) {
            ""
        }
    }

    fun toJsonArray(sims: List<SimSlotInfo>): JSONArray {
        val arr = JSONArray()
        for (s in sims) {
            arr.put(s.toJson())
        }
        return arr
    }

    fun resolveSlotAndCarrier(context: Context, subId: Int, slotExtra: Int): Pair<Int, String> {
        val sims = getActiveSims(context)
        if (subId > 0) {
            sims.firstOrNull { it.subId == subId }?.let { return it.slot to it.carrier }
        }
        if (slotExtra >= 0) {
            val oneBased = slotExtra + 1
            val carrier = sims.firstOrNull { it.slot == oneBased }?.carrier.orEmpty()
            return oneBased to carrier
        }
        if (sims.size == 1) {
            return sims[0].slot to sims[0].carrier
        }
        return 0 to ""
    }

    fun resolveSubIdForSlot(context: Context, slot: Int): Int {
        val sims = getActiveSims(context)
        if (slot > 0) {
            sims.firstOrNull { it.slot == slot }?.let { return it.subId }
        }
        val defaultSub = SmsManager.getDefaultSmsSubscriptionId()
        if (defaultSub != SubscriptionManager.INVALID_SUBSCRIPTION_ID) {
            return defaultSub
        }
        return sims.firstOrNull()?.subId ?: SubscriptionManager.INVALID_SUBSCRIPTION_ID
    }
}
