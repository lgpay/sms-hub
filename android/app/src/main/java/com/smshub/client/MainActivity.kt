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

class MainActivity : AppCompatActivity() {
    private lateinit var config: AppConfig

    private lateinit var tvConnectionStatus: TextView
    private lateinit var tvSimInfo: TextView
    private lateinit var tvQueueCount: TextView
    private lateinit var btnGrantPermissions: Button
    private lateinit var etServerUrl: EditText
    private lateinit var etDeviceToken: EditText
    private lateinit var switchAutoStart: SwitchCompat
    private lateinit var btnToggleService: Button
    private lateinit var btnClearLogs: Button
    private lateinit var tvLogs: TextView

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
        switchAutoStart = findViewById(R.id.switchAutoStart)
        btnToggleService = findViewById(R.id.btnToggleService)
        btnClearLogs = findViewById(R.id.btnClearLogs)
        tvLogs = findViewById(R.id.tvLogs)

        etServerUrl.setText(config.serverUrl)
        etDeviceToken.setText(config.deviceToken)
        switchAutoStart.isChecked = config.autoStart

        switchAutoStart.setOnCheckedChangeListener { _, isChecked ->
            config.autoStart = isChecked
        }

        btnGrantPermissions.setOnClickListener {
            requestMissingPermissions()
        }

        btnToggleService.setOnClickListener {
            val running = GatewayService.latestSnapshot.running
            if (running) {
                GatewayService.stop(this)
            } else {
                val url = etServerUrl.text.toString().trim()
                val token = etDeviceToken.text.toString().trim()
                if (SmsParser.buildWsUrl(url) == null || token.isEmpty()) {
                    Toast.makeText(this, "请填写有效的服务器地址和 Device Token", Toast.LENGTH_SHORT).show()
                    return@setOnClickListener
                }
                config.serverUrl = url
                config.deviceToken = token
                config.autoStart = switchAutoStart.isChecked
                if (missingPermissions().isNotEmpty()) {
                    requestMissingPermissions()
                }
                GatewayService.start(this)
            }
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

    private fun refreshAllUi() {
        val snap = GatewayService.latestSnapshot
        val queueCount = OfflineQueueDb.getInstance(this).count()
        val sims = if (snap.sims.isNotEmpty()) snap.sims else SimHelper.getActiveSims(this)
        renderSnapshot(snap.copy(pendingCount = queueCount, sims = sims))
        renderLogs()

        val missing = missingPermissions()
        if (missing.isEmpty()) {
            btnGrantPermissions.text = "✓ 所有必要权限已授予"
            btnGrantPermissions.isEnabled = false
        } else {
            btnGrantPermissions.text = "一键授予所需权限 (缺少 ${missing.size} 项)"
            btnGrantPermissions.isEnabled = true
        }
    }

    private fun renderSnapshot(snap: GatewaySnapshot) {
        tvConnectionStatus.text = "连接状态：${snap.stateText}"
        val simText = if (snap.sims.isEmpty()) {
            "无（请确认已授予电话状态权限并插入 SIM 卡）"
        } else {
            snap.sims.joinToString(" | ") { s ->
                val name = s.carrier.ifBlank { "未知运营商" }
                "SIM${s.slot}: $name (subId=${s.subId})"
            }
        }
        tvSimInfo.text = "双卡识别：$simText"
        tvQueueCount.text = "离线待补推队列：${snap.pendingCount} 条"
        btnToggleService.text = if (snap.running) "停止服务" else "保存并启动服务"
    }

    private fun renderLogs() {
        val lines = LogStore.list(this)
        tvLogs.text = if (lines.isEmpty()) "暂无日志" else lines.joinToString("\n")
    }

    private fun requiredPermissions(): List<String> {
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

    private fun missingPermissions(): List<String> {
        return requiredPermissions().filter {
            ContextCompat.checkSelfPermission(this, it) != PackageManager.PERMISSION_GRANTED
        }
    }

    private fun requestMissingPermissions() {
        val missing = missingPermissions()
        if (missing.isNotEmpty()) {
            permissionLauncher.launch(missing.toTypedArray())
        } else {
            refreshAllUi()
        }
    }
}
