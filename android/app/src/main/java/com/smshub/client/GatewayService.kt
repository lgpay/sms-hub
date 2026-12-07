package com.smshub.client

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.content.pm.ServiceInfo
import android.net.ConnectivityManager
import android.net.Network
import android.os.BatteryManager
import android.os.Build
import android.os.Handler
import android.os.IBinder
import android.os.Looper
import androidx.core.app.NotificationCompat
import androidx.core.content.ContextCompat
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener
import org.json.JSONObject
import java.util.UUID
import java.util.concurrent.CopyOnWriteArraySet
import java.util.concurrent.Executors
import java.util.concurrent.ScheduledFuture
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicLong

data class GatewaySnapshot(
    val running: Boolean,
    val connected: Boolean,
    val stateText: String,
    val pendingCount: Int,
    val sims: List<SimSlotInfo>,
)

class GatewayService : Service() {
    private val executor = Executors.newSingleThreadScheduledExecutor()
    private val okHttp = OkHttpClient.Builder()
        .pingInterval(25, TimeUnit.SECONDS)
        .connectTimeout(15, TimeUnit.SECONDS)
        .readTimeout(0, TimeUnit.MILLISECONDS)
        .build()

    private val connGen = AtomicLong(0)
    private val sentInFlight = HashSet<String>()

    @Volatile
    private var shouldRun = false
    private var webSocket: WebSocket? = null
    private var retryAttempt = 0
    private var reconnectFuture: ScheduledFuture<*>? = null
    private var heartbeatFuture: ScheduledFuture<*>? = null
    private var networkCallback: ConnectivityManager.NetworkCallback? = null
    private var lastNetworkHandle: Long? = null

    override fun onCreate() {
        super.onCreate()
        activeInstance = this
        ensureNotificationChannel()
        registerNetworkMonitor()
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        when (intent?.action) {
            ACTION_STOP -> {
                stopGateway()
                return START_NOT_STICKY
            }
            ACTION_FLUSH -> {
                executor.execute {
                    flushQueue()
                    publishSnapshot()
                }
                return START_STICKY
            }
            ACTION_REFRESH -> {
                executor.execute {
                    webSocket?.let { sendHello(it) }
                    publishSnapshot()
                }
                return START_STICKY
            }
            else -> {
                startForegroundCompat("正在连接服务器...")
                executor.execute {
                    shouldRun = true
                    retryAttempt = 0
                    connectNow()
                }
                return START_STICKY
            }
        }
    }

    override fun onDestroy() {
        activeInstance = null
        unregisterNetworkMonitor()
        executor.execute {
            shouldRun = false
            cancelTimers()
            webSocket?.close(1000, "service destroyed")
            webSocket = null
            sentInFlight.clear()
            updateSnapshot(running = false, connected = false, text = "未运行")
        }
        executor.shutdown()
        super.onDestroy()
    }

    override fun onBind(intent: Intent?): IBinder? = null

    private fun stopGateway() {
        AppConfig(this).serviceEnabled = false
        executor.execute {
            shouldRun = false
            connGen.incrementAndGet()
            cancelTimers()
            webSocket?.close(1000, "stopped by user")
            webSocket = null
            sentInFlight.clear()
            LogStore.append(this, "服务已停止")
            updateSnapshot(running = false, connected = false, text = "已停止")
            mainHandler.post {
                stopForeground(STOP_FOREGROUND_REMOVE)
                stopSelf()
            }
        }
    }

    private fun connectNow() {
        if (!shouldRun) return

        val cfg = AppConfig(this)
        val wsUrl = SmsParser.buildWsUrl(cfg.serverUrl)
        val token = cfg.deviceToken.trim()
        if (wsUrl == null || token.isEmpty()) {
            updateSnapshot(running = true, connected = false, text = "请先填写服务器地址与 Device Token")
            LogStore.append(this, "配置不完整，暂停连接")
            return
        }

        reconnectFuture?.cancel(false)
        reconnectFuture = null
        heartbeatFuture?.cancel(false)
        heartbeatFuture = null
        webSocket?.cancel()
        webSocket = null
        sentInFlight.clear()

        val myGen = connGen.incrementAndGet()
        updateSnapshot(running = true, connected = false, text = "正在连接...")
        LogStore.append(this, "正在连接 $wsUrl")

        val req = Request.Builder()
            .url(wsUrl)
            .header("Authorization", "Bearer $token")
            .build()

        webSocket = okHttp.newWebSocket(req, object : WebSocketListener() {
            override fun onOpen(ws: WebSocket, response: Response) {
                executor.execute {
                    if (myGen != connGen.get() || !shouldRun) {
                        ws.close(1000, "stale")
                        return@execute
                    }
                    retryAttempt = 0
                    sentInFlight.clear()
                    LogStore.append(this@GatewayService, "WebSocket 已连接")
                    updateSnapshot(running = true, connected = true, text = "已连接")
                    sendHello(ws)
                    startHeartbeat(myGen)
                    flushQueue()
                }
            }

            override fun onMessage(ws: WebSocket, text: String) {
                executor.execute {
                    if (myGen != connGen.get()) return@execute
                    handleServerMessage(ws, text)
                }
            }

            override fun onClosing(ws: WebSocket, code: Int, reason: String) {
                ws.close(code, reason)
            }

            override fun onClosed(ws: WebSocket, code: Int, reason: String) {
                executor.execute {
                    if (myGen != connGen.get()) return@execute
                    onDisconnected("连接关闭 ($code${if (reason.isNotBlank()) ": $reason" else ""})")
                }
            }

            override fun onFailure(ws: WebSocket, t: Throwable, response: Response?) {
                executor.execute {
                    if (myGen != connGen.get()) return@execute
                    val codeHint = response?.code?.let { "HTTP $it " } ?: ""
                    onDisconnected("连接异常: $codeHint${t.message ?: t.javaClass.simpleName}")
                }
            }
        })
    }

    private fun onDisconnected(reason: String) {
        webSocket = null
        heartbeatFuture?.cancel(false)
        heartbeatFuture = null
        sentInFlight.clear()
        LogStore.append(this, reason)

        if (!shouldRun) {
            updateSnapshot(running = false, connected = false, text = "已停止")
            return
        }

        val delayMs = SmsParser.computeReconnectDelayMs(retryAttempt++)
        updateSnapshot(running = true, connected = false, text = "已断开，${delayMs / 1000}s 后重连")
        reconnectFuture?.cancel(false)
        reconnectFuture = executor.schedule({ connectNow() }, delayMs, TimeUnit.MILLISECONDS)
    }

    private fun startHeartbeat(gen: Long) {
        heartbeatFuture?.cancel(false)
        heartbeatFuture = executor.scheduleAtFixedRate({
            if (gen != connGen.get() || !shouldRun) return@scheduleAtFixedRate
            val ws = webSocket ?: return@scheduleAtFixedRate
            val (level, charging) = readBattery()
            val sims = SimHelper.getActiveSims(this)
            val payload = JSONObject().apply {
                put("battery_level", level)
                put("is_charging", charging)
                put("sims", SimHelper.toJsonArray(sims))
            }
            sendEnvelope(ws, "heartbeat", UUID.randomUUID().toString(), payload)
            publishSnapshot()
        }, 60, 60, TimeUnit.SECONDS)
    }

    private fun sendHello(ws: WebSocket) {
        val (level, charging) = readBattery()
        val sims = SimHelper.getActiveSims(this)
        val payload = JSONObject().apply {
            put("model", "${Build.MANUFACTURER} ${Build.MODEL}".trim())
            put("android_version", Build.VERSION.RELEASE)
            put("app_version", getAppVersionName())
            put("battery_level", level)
            put("is_charging", charging)
            put("sims", SimHelper.toJsonArray(sims))
        }
        sendEnvelope(ws, "hello", UUID.randomUUID().toString(), payload)
    }

    private fun handleServerMessage(ws: WebSocket, raw: String) {
        val env = try {
            JSONObject(raw)
        } catch (_: Exception) {
            return
        }
        val type = env.optString("type")
        val id = env.optString("id")
        val payload = env.optJSONObject("payload") ?: JSONObject()

        when (type) {
            "ack" -> {
                if (id.isNotEmpty()) {
                    sentInFlight.remove(id)
                    if (OfflineQueueDb.getInstance(this).removeById(id)) {
                        publishSnapshot()
                    }
                    flushQueue()
                }
            }

            "send_sms" -> {
                val taskId = payload.optString("task_id", id)
                val slot = payload.optInt("slot", 1)
                val to = payload.optString("to")
                val text = payload.optString("text")
                if (taskId.isEmpty() || to.isEmpty() || text.isEmpty()) {
                    return
                }
                LogStore.append(this, "下发发信任务 -> $to (SIM$slot)")
                SmsSender.sendSms(this, taskId, slot, to, text) { ok, err ->
                    executor.execute {
                        val activeWs = webSocket
                        val resPayload = JSONObject().apply {
                            put("task_id", taskId)
                            put("status", if (ok) "sent" else "failed")
                            put("error", err)
                            put("sent_at", System.currentTimeMillis())
                        }
                        if (activeWs != null) {
                            sendEnvelope(activeWs, "send_sms_result", UUID.randomUUID().toString(), resPayload)
                        }
                        LogStore.append(
                            this,
                            if (ok) "短信发送成功 -> $to (SIM$slot)" else "短信发送失败 -> $to: $err"
                        )
                    }
                }
            }

            "sync_sms" -> {
                val limit = payload.optInt("limit", 100)
                val box = payload.optString("box", "all")
                LogStore.append(this, "执行历史短信同步 (limit=$limit, box=$box)")
                val items = SmsSyncHelper.readHistory(this, limit, box)
                val resPayload = JSONObject().apply {
                    put("sync_id", id)
                    put("messages", items)
                }
                sendEnvelope(ws, "sync_sms_result", UUID.randomUUID().toString(), resPayload)
                LogStore.append(this, "已上报历史短信 ${items.length()} 条")
            }
        }
    }

    private fun flushQueue() {
        val ws = webSocket ?: return
        val pending = OfflineQueueDb.getInstance(this).peekBatch(20)
        for (item in pending) {
            if (sentInFlight.contains(item.msgId)) continue
            if (ws.send(item.envelopeJson)) {
                sentInFlight.add(item.msgId)
            } else {
                break
            }
        }
    }

    private fun sendEnvelope(ws: WebSocket, type: String, id: String, payload: JSONObject): Boolean {
        val env = JSONObject().apply {
            put("type", type)
            put("id", id)
            put("ts", System.currentTimeMillis())
            put("payload", payload)
        }
        return ws.send(env.toString())
    }

    private fun registerNetworkMonitor() {
        val cm = getSystemService(ConnectivityManager::class.java) ?: return
        val cb = object : ConnectivityManager.NetworkCallback() {
            override fun onAvailable(network: Network) {
                executor.execute {
                    if (!shouldRun) return@execute
                    val handle = network.networkHandle
                    val changed = lastNetworkHandle != null && lastNetworkHandle != handle
                    lastNetworkHandle = handle
                    if (changed || webSocket == null) {
                        LogStore.append(this@GatewayService, "网络切换/恢复，立即触发重连")
                        retryAttempt = 0
                        connectNow()
                    }
                }
            }

            override fun onLost(network: Network) {
                executor.execute {
                    if (lastNetworkHandle == network.networkHandle) {
                        lastNetworkHandle = null
                        LogStore.append(this@GatewayService, "当前默认网络已断开")
                    }
                }
            }
        }
        networkCallback = cb
        try {
            cm.registerDefaultNetworkCallback(cb)
        } catch (e: Exception) {
            LogStore.append(this, "注册网络监听失败: ${e.message}")
        }
    }

    private fun unregisterNetworkMonitor() {
        val cm = getSystemService(ConnectivityManager::class.java) ?: return
        networkCallback?.let {
            try {
                cm.unregisterNetworkCallback(it)
            } catch (_: Exception) {
            }
        }
        networkCallback = null
    }

    private fun cancelTimers() {
        reconnectFuture?.cancel(false)
        reconnectFuture = null
        heartbeatFuture?.cancel(false)
        heartbeatFuture = null
    }

    private fun readBattery(): Pair<Int, Boolean> {
        val batteryIntent = registerReceiver(null, IntentFilter(Intent.ACTION_BATTERY_CHANGED))
        val level = batteryIntent?.getIntExtra(BatteryManager.EXTRA_LEVEL, -1) ?: -1
        val scale = batteryIntent?.getIntExtra(BatteryManager.EXTRA_SCALE, 100) ?: 100
        val pct = if (level >= 0 && scale > 0) (level * 100) / scale else -1
        val status = batteryIntent?.getIntExtra(BatteryManager.EXTRA_STATUS, -1) ?: -1
        val charging = status == BatteryManager.BATTERY_STATUS_CHARGING ||
            status == BatteryManager.BATTERY_STATUS_FULL
        return pct to charging
    }

    private fun getAppVersionName(): String {
        return try {
            packageManager.getPackageInfo(packageName, 0).versionName ?: "0.1.0"
        } catch (_: Exception) {
            "0.1.0"
        }
    }

    private fun ensureNotificationChannel() {
        val nm = getSystemService(NotificationManager::class.java) ?: return
        val channel = NotificationChannel(
            NOTIF_CHANNEL_ID,
            getString(R.string.notification_channel_name),
            NotificationManager.IMPORTANCE_LOW
        ).apply {
            setShowBadge(false)
        }
        nm.createNotificationChannel(channel)
    }

    private fun buildNotification(statusText: String): Notification {
        val launchIntent = Intent(this, MainActivity::class.java)
        val pi = PendingIntent.getActivity(
            this,
            0,
            launchIntent,
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE
        )
        return NotificationCompat.Builder(this, NOTIF_CHANNEL_ID)
            .setSmallIcon(android.R.drawable.stat_notify_chat)
            .setContentTitle("sms-hub 长连接运行中")
            .setContentText(statusText)
            .setContentIntent(pi)
            .setOngoing(true)
            .build()
    }

    private fun startForegroundCompat(statusText: String) {
        val notif = buildNotification(statusText)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
            startForeground(NOTIF_ID, notif, ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE)
        } else {
            startForeground(NOTIF_ID, notif)
        }
    }

    private fun updateSnapshot(running: Boolean, connected: Boolean, text: String) {
        val pending = OfflineQueueDb.getInstance(this).count()
        val sims = SimHelper.getActiveSims(this)
        val snap = GatewaySnapshot(
            running = running,
            connected = connected,
            stateText = text,
            pendingCount = pending,
            sims = sims,
        )
        latestSnapshot = snap
        if (running) {
            val nm = getSystemService(NotificationManager::class.java)
            nm?.notify(NOTIF_ID, buildNotification("$text · 待补推 $pending 条"))
        }
        mainHandler.post {
            for (l in statusListeners) {
                l(snap)
            }
        }
    }

    private fun publishSnapshot() {
        val cur = latestSnapshot
        updateSnapshot(cur.running, cur.connected, cur.stateText)
    }

    companion object {
        private const val NOTIF_CHANNEL_ID = "sms_hub_gateway"
        private const val NOTIF_ID = 1001
        private const val ACTION_START = "com.smshub.client.action.START"
        private const val ACTION_STOP = "com.smshub.client.action.STOP"
        private const val ACTION_FLUSH = "com.smshub.client.action.FLUSH"
        private const val ACTION_REFRESH = "com.smshub.client.action.REFRESH"

        private val mainHandler = Handler(Looper.getMainLooper())
        private val statusListeners = CopyOnWriteArraySet<(GatewaySnapshot) -> Unit>()

        @Volatile
        private var activeInstance: GatewayService? = null

        @Volatile
        var latestSnapshot: GatewaySnapshot = GatewaySnapshot(
            running = false,
            connected = false,
            stateText = "未启动",
            pendingCount = 0,
            sims = emptyList(),
        )
            private set

        fun addStatusListener(listener: (GatewaySnapshot) -> Unit) {
            statusListeners.add(listener)
        }

        fun removeStatusListener(listener: (GatewaySnapshot) -> Unit) {
            statusListeners.remove(listener)
        }

        fun start(context: Context) {
            val appCtx = context.applicationContext
            AppConfig(appCtx).serviceEnabled = true
            val intent = Intent(appCtx, GatewayService::class.java).setAction(ACTION_START)
            ContextCompat.startForegroundService(appCtx, intent)
        }

        fun stop(context: Context) {
            val appCtx = context.applicationContext
            AppConfig(appCtx).serviceEnabled = false
            if (activeInstance != null) {
                appCtx.startService(Intent(appCtx, GatewayService::class.java).setAction(ACTION_STOP))
            }
        }

        fun notifyNewSms(context: Context) {
            val appCtx = context.applicationContext
            val inst = activeInstance
            if (inst != null) {
                appCtx.startService(Intent(appCtx, GatewayService::class.java).setAction(ACTION_FLUSH))
            } else {
                val cfg = AppConfig(appCtx)
                if (cfg.serviceEnabled && cfg.serverUrl.isNotBlank() && cfg.deviceToken.isNotBlank()) {
                    start(appCtx)
                }
            }
        }

        fun refreshDeviceInfo(context: Context) {
            val appCtx = context.applicationContext
            if (activeInstance != null) {
                appCtx.startService(Intent(appCtx, GatewayService::class.java).setAction(ACTION_REFRESH))
            }
        }
    }
}
