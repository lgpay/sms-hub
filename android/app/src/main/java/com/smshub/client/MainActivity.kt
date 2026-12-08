package com.smshub.client

import android.Manifest
import android.content.pm.PackageManager
import android.os.Build
import android.os.Bundle
import android.widget.Button
import android.widget.EditText
import android.widget.TextView
import android.widget.Toast
import androidx.activity.result.contract.ActivityResultContracts
import androidx.appcompat.app.AppCompatActivity
import androidx.appcompat.widget.SwitchCompat
import androidx.core.content.ContextCompat
import java.util.concurrent.Executors

class MainActivity : AppCompatActivity() {
    private lateinit var config: AppConfig
    private val ioExecutor = Executors.newSingleThreadExecutor()

    private lateinit var tvConnectionStatus: TextView
    private lateinit var tvSimInfo: TextView
    private lateinit var tvQueueCount: TextView
    private lateinit var btnGrantPermissions: Button
    private lateinit var etServerUrl: EditText
    private lateinit var etDeviceToken: EditText
    private lateinit var switchReceiveEnabled: SwitchCompat
    private lateinit var btnSaveAndTest: Button
    private lateinit var btnSyncHistory: Button
    private lateinit var switchRemoteSend: SwitchCompat
    private lateinit var btnClearLogs: Button
    private lateinit var tvLogs: TextView

    private var suppressRemoteSwitchListener = false

    private val permissionLauncher = registerForActivityResult(
        ActivityResultContracts.RequestMultiplePermissions()
    ) {
        GatewayService.refreshDeviceInfo(this)
        refreshAllUi()
    }

    private val statusListener: (GatewaySnapshot) -> Unit = { snap ->
        renderSnapshot(snap)
    }

    private val logListener: () -> Unit = {
        renderLogs()
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContentView(R.layout.activity_main)

        config = AppConfig(this)

        tvConnectionStatus = findViewById(R.id.tvConnectionStatus)
        tvSimInfo = findViewById(R.id.tvSimInfo)
        tvQueueCount = findViewById(R.id.tvQueueCount)
        btnGrantPermissions = findViewById(R.id.btnGrantPermissions)
        etServerUrl = findViewById(R.id.etServerUrl)
        etDeviceToken = findViewById(R.id.etDeviceToken)
        switchReceiveEnabled = findViewById(R.id.switchReceiveEnabled)
        btnSaveAndTest = findViewById(R.id.btnSaveAndTest)
        btnSyncHistory = findViewById(R.id.btnSyncHistory)
        switchRemoteSend = findViewById(R.id.switchRemoteSend)
        btnClearLogs = findViewById(R.id.btnClearLogs)
        tvLogs = findViewById(R.id.tvLogs)

        etServerUrl.setText(config.serverUrl)
        etDeviceToken.setText(config.deviceToken)
        switchReceiveEnabled.isChecked = config.receiveEnabled
        suppressRemoteSwitchListener = true
        switchRemoteSend.isChecked = config.remoteSendEnabled || GatewayService.latestSnapshot.running
        suppressRemoteSwitchListener = false

        switchReceiveEnabled.setOnCheckedChangeListener { _, isChecked ->
            config.receiveEnabled = isChecked
            LogStore.append(this, if (isChecked) "已开启短信自动接收推送" else "已暂停短信接收推送")
            refreshAllUi()
        }

        btnGrantPermissions.setOnClickListener {
            requestMissingPermissions(corePermissions())
        }

        btnSaveAndTest.setOnClickListener {
            if (!saveUrlAndToken()) return@setOnClickListener
            if (missingPermissions(corePermissions()).isNotEmpty()) {
                requestMissingPermissions(corePermissions())
            }
            btnSaveAndTest.isEnabled = false
            btnSaveAndTest.text = "正在测试连接..."
            ioExecutor.execute {
                val (ok, msg) = HttpPusher.ping(this)
                if (ok) {
                    HttpPusher.flushOfflineQueue(this)
                }
                runOnUiThread {
                    btnSaveAndTest.isEnabled = true
                    btnSaveAndTest.text = "保存配置并测试连接"
                    Toast.makeText(this, msg, Toast.LENGTH_SHORT).show()
                    refreshAllUi()
                }
            }
        }

        btnSyncHistory.setOnClickListener {
            if (!saveUrlAndToken()) return@setOnClickListener
            if (missingPermissions(corePermissions()).isNotEmpty()) {
                requestMissingPermissions(corePermissions())
                return@setOnClickListener
            }
            btnSyncHistory.isEnabled = false
            btnSyncHistory.text = "同步中..."
            ioExecutor.execute {
                val (_, msg) = HttpPusher.syncHistory(this, 50)
                runOnUiThread {
                    btnSyncHistory.isEnabled = true
                    btnSyncHistory.text = "手动同步最近 50 条短信"
                    Toast.makeText(this, msg, Toast.LENGTH_SHORT).show()
                    refreshAllUi()
                }
            }
        }

        switchRemoteSend.setOnCheckedChangeListener { _, isChecked ->
            if (suppressRemoteSwitchListener) return@setOnCheckedChangeListener
            if (isChecked) {
                if (!saveUrlAndToken()) {
                    suppressRemoteSwitchListener = true
                    switchRemoteSend.isChecked = false
                    suppressRemoteSwitchListener = false
                    return@setOnCheckedChangeListener
                }
                config.remoteSendEnabled = true
                config.autoStart = true
                val need = remoteSendPermissions()
                if (missingPermissions(need).isNotEmpty()) {
                    requestMissingPermissions(need)
                }
                GatewayService.start(this)
            } else {
                config.remoteSendEnabled = false
                config.autoStart = false
                GatewayService.stop(this)
            }
            refreshAllUi()
        }

        btnClearLogs.setOnClickListener {
            LogStore.clear(this)
        }
    }

    override fun onStart() {
        super.onStart()
        GatewayService.addStatusListener(statusListener)
        LogStore.addListener(logListener)
        refreshAllUi()
    }

    override fun onStop() {
        GatewayService.removeStatusListener(statusListener)
        LogStore.removeListener(logListener)
        super.onStop()
    }

    override fun onDestroy() {
        ioExecutor.shutdown()
        super.onDestroy()
    }

    private fun saveUrlAndToken(): Boolean {
        val url = etServerUrl.text.toString().trim()
        val token = etDeviceToken.text.toString().trim()
        if (SmsParser.buildHttpApiUrl(url, "/api/device/ping") == null || token.isEmpty()) {
            Toast.makeText(this, "请填写有效的服务器地址和 Device Token", Toast.LENGTH_SHORT).show()
            return false
        }
        config.serverUrl = url
        config.deviceToken = token
        config.receiveEnabled = switchReceiveEnabled.isChecked
        return true
    }

    private fun refreshAllUi() {
        val snap = GatewayService.latestSnapshot
        val queueCount = OfflineQueueDb.getInstance(this).count()
        val sims = if (snap.sims.isNotEmpty()) snap.sims else SimHelper.getActiveSims(this)
        renderSnapshot(snap.copy(pendingCount = queueCount, sims = sims))
        renderLogs()

        val missing = missingPermissions(corePermissions())
        if (missing.isEmpty()) {
            btnGrantPermissions.text = "✓ 收信与双卡权限已授予"
            btnGrantPermissions.isEnabled = false
        } else {
            btnGrantPermissions.text = "一键授予短信与双卡权限 (缺少 ${missing.size} 项)"
            btnGrantPermissions.isEnabled = true
        }
    }

    private fun renderSnapshot(snap: GatewaySnapshot) {
        tvConnectionStatus.text = when {
            snap.running -> "运行模式：常驻长连接（${snap.stateText}）"
            config.receiveEnabled -> "运行模式：纯收信极省电模式（无常驻后台）"
            else -> "运行模式：已暂停接收"
        }
        val simText = if (snap.sims.isEmpty()) {
            "无（请确认已授予电话状态权限并插入 SIM 卡）"
        } else {
            snap.sims.joinToString(" | ") { s ->
                val name = s.carrier.ifBlank { "未知运营商" }
                "SIM${s.slot}: $name (subId=${s.subId})"
            }
        }
        tvSimInfo.text = "双卡识别：$simText"
        tvQueueCount.text = "待补推短信队列：${snap.pendingCount} 条"
    }

    private fun renderLogs() {
        val lines = LogStore.list(this)
        tvLogs.text = if (lines.isEmpty()) "暂无日志" else lines.joinToString("\n")
    }

    private fun corePermissions(): List<String> = listOf(
        Manifest.permission.RECEIVE_SMS,
        Manifest.permission.READ_SMS,
        Manifest.permission.READ_PHONE_STATE,
    )

    private fun remoteSendPermissions(): List<String> {
        val perms = mutableListOf(
            Manifest.permission.RECEIVE_SMS,
            Manifest.permission.READ_SMS,
            Manifest.permission.SEND_SMS,
            Manifest.permission.READ_PHONE_STATE,
        )
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            perms.add(Manifest.permission.POST_NOTIFICATIONS)
        }
        return perms
    }

    private fun missingPermissions(perms: List<String>): List<String> {
        return perms.filter {
            ContextCompat.checkSelfPermission(this, it) != PackageManager.PERMISSION_GRANTED
        }
    }

    private fun requestMissingPermissions(perms: List<String>) {
        val missing = missingPermissions(perms)
        if (missing.isNotEmpty()) {
            permissionLauncher.launch(missing.toTypedArray())
        } else {
            refreshAllUi()
        }
    }
}
