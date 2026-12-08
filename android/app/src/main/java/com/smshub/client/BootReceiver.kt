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
        if (cfg.receiveEnabled && OfflineQueueDb.getInstance(appCtx).count() > 0) {
            LogStore.append(appCtx, "系统启动检测到待补推短信，调度补推任务 ($action)")
            SmsFlushJobService.schedule(appCtx)
        }
    }
}
