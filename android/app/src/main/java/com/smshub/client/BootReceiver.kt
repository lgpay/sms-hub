package com.smshub.client

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent

class BootReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        val action = intent.action ?: return
        if (action != Intent.ACTION_BOOT_COMPLETED && action != Intent.ACTION_MY_PACKAGE_REPLACED) {
            return
        }
        val appCtx = context.applicationContext
        val cfg = AppConfig(appCtx)
        if (cfg.remoteSendEnabled && cfg.autoStart && cfg.serverUrl.isNotBlank() && cfg.deviceToken.isNotBlank()) {
            LogStore.append(appCtx, "系统启动触发远程发短信长连接服务 ($action)")
            GatewayService.start(appCtx)
        } else if (cfg.receiveEnabled && OfflineQueueDb.getInstance(appCtx).count() > 0) {
            SmsFlushJobService.schedule(appCtx)
        }
    }
}
