package com.smshub.client

import android.Manifest
import android.content.pm.PackageManager
import android.graphics.Color
import android.os.Bundle
import android.view.View
import android.widget.Button
import android.widget.EditText
import android.widget.LinearLayout
import android.widget.TextView
import android.widget.Toast
import androidx.activity.result.contract.ActivityResultContracts
import androidx.appcompat.app.AppCompatActivity
import androidx.appcompat.widget.SwitchCompat
import androidx.core.content.ContextCompat
import com.journeyapps.barcodescanner.ScanContract
import com.journeyapps.barcodescanner.ScanOptions
import java.util.concurrent.Executors

class MainActivity : AppCompatActivity() {
    private lateinit var config: AppConfig
    private val ioExecutor = Executors.newSingleThreadExecutor()

    private lateinit var tvStatusBadge: TextView
    private lateinit var cardPermissions: LinearLayout
    private lateinit var tvPermissionDesc: TextView
    private lateinit var btnGrantPermissions: Button

    private lateinit var switchReceiveEnabled: SwitchCompat
    private lateinit var tvServerSummary: TextView
    private lateinit var tvSimInfo: TextView
    private lateinit var tvQueueCount: TextView

    private lateinit var btnScanQr: Button
    private lateinit var btnToggleManual: Button
    private lateinit var layoutManualConfig: LinearLayout
    private lateinit var etServerUrl: EditText
    private lateinit var etDeviceToken: EditText
    private lateinit var btnSaveAndTest: Button

    private lateinit var btnSyncHistory: Button
    private lateinit var btnToggleLogs: Button
    private lateinit var btnClearLogs: Button
    private lateinit var tvLogs: TextView

    private var manualExpanded = false
    private var logsExpanded = false

    private val permissionLauncher = registerForActivityResult(
        ActivityResultContracts.RequestMultiplePermissions()
    ) {
        refreshAllUi()
    }

    private val cameraPermissionLauncher = registerForActivityResult(
        ActivityResultContracts.RequestPermission()
    ) { granted ->
        if (granted) {
            launchQrScanner()
        } else {
            Toast.makeText(this, "需要相机权限以扫描配对二维码", Toast.LENGTH_SHORT).show()
        }
    }

    private val qrScanLauncher = registerForActivityResult(ScanContract()) { result ->
        val raw = result.contents ?: return@registerForActivityResult
        val parsed = SmsParser.parsePairingQr(raw)
        if (parsed == null) {
            Toast.makeText(this, "未能识别有效的配对二维码", Toast.LENGTH_SHORT).show()
            LogStore.append(this, "扫码失败：无效的设备配对二维码")
            return@registerForActivityResult
        }
        val (serverUrl, token) = parsed
        etServerUrl.setText(serverUrl)
        etDeviceToken.setText(token)
        config.serverUrl = serverUrl
        config.deviceToken = token
        config.receiveEnabled = true
        switchReceiveEnabled.isChecked = true
        setManualExpanded(false)
        LogStore.append(this, "已通过扫码完成服务器配对：$serverUrl")

        if (missingPermissions(corePermissions()).isNotEmpty()) {
            requestMissingPermissions(corePermissions())
        }
        testConnectionAndFlush()
    }

    private val logListener: () -> Unit = {
        renderLogs()
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContentView(R.layout.activity_main)

        config = AppConfig(this)

        tvStatusBadge = findViewById(R.id.tvStatusBadge)
        cardPermissions = findViewById(R.id.cardPermissions)
        tvPermissionDesc = findViewById(R.id.tvPermissionDesc)
        btnGrantPermissions = findViewById(R.id.btnGrantPermissions)

        switchReceiveEnabled = findViewById(R.id.switchReceiveEnabled)
        tvServerSummary = findViewById(R.id.tvServerSummary)
        tvSimInfo = findViewById(R.id.tvSimInfo)
        tvQueueCount = findViewById(R.id.tvQueueCount)

        btnScanQr = findViewById(R.id.btnScanQr)
        btnToggleManual = findViewById(R.id.btnToggleManual)
        layoutManualConfig = findViewById(R.id.layoutManualConfig)
        etServerUrl = findViewById(R.id.etServerUrl)
        etDeviceToken = findViewById(R.id.etDeviceToken)
        btnSaveAndTest = findViewById(R.id.btnSaveAndTest)

        btnSyncHistory = findViewById(R.id.btnSyncHistory)
        btnToggleLogs = findViewById(R.id.btnToggleLogs)
        btnClearLogs = findViewById(R.id.btnClearLogs)
        tvLogs = findViewById(R.id.tvLogs)

        etServerUrl.setText(config.serverUrl)
        etDeviceToken.setText(config.deviceToken)
        switchReceiveEnabled.isChecked = config.receiveEnabled

        // Expand manual fields automatically only when not paired yet.
        setManualExpanded(config.serverUrl.isBlank() || config.deviceToken.isBlank())
        setLogsExpanded(false)

        switchReceiveEnabled.setOnCheckedChangeListener { _, isChecked ->
            config.receiveEnabled = isChecked
            LogStore.append(this, if (isChecked) "已开启短信自动接收与推送" else "已暂停短信接收与推送")
            refreshAllUi()
        }

        btnGrantPermissions.setOnClickListener {
            requestMissingPermissions(corePermissions())
        }

        btnScanQr.setOnClickListener {
            if (ContextCompat.checkSelfPermission(this, Manifest.permission.CAMERA) ==
                PackageManager.PERMISSION_GRANTED
            ) {
                launchQrScanner()
            } else {
                cameraPermissionLauncher.launch(Manifest.permission.CAMERA)
            }
        }

        btnToggleManual.setOnClickListener {
            setManualExpanded(!manualExpanded)
        }

        btnSaveAndTest.setOnClickListener {
            if (!saveUrlAndToken()) return@setOnClickListener
            if (missingPermissions(corePermissions()).isNotEmpty()) {
                requestMissingPermissions(corePermissions())
            }
            testConnectionAndFlush()
        }

        btnSyncHistory.setOnClickListener {
            if (!saveUrlAndToken()) return@setOnClickListener
            if (missingPermissions(corePermissions()).isNotEmpty()) {
                requestMissingPermissions(corePermissions())
                return@setOnClickListener
            }
            btnSyncHistory.isEnabled = false
            btnSyncHistory.text = "正在同步本机短信..."
            ioExecutor.execute {
                val (_, msg) = HttpPusher.syncHistory(this, 50)
                runOnUiThread {
                    btnSyncHistory.isEnabled = true
                    btnSyncHistory.text = "同步最近 50 条本机短信"
                    Toast.makeText(this, msg, Toast.LENGTH_SHORT).show()
                    refreshAllUi()
                }
            }
        }

        btnToggleLogs.setOnClickListener {
            setLogsExpanded(!logsExpanded)
        }

        btnClearLogs.setOnClickListener {
            LogStore.clear(this)
        }
    }

    override fun onStart() {
        super.onStart()
        LogStore.addListener(logListener)
        refreshAllUi()
    }

    override fun onStop() {
        LogStore.removeListener(logListener)
        super.onStop()
    }

    override fun onDestroy() {
        ioExecutor.shutdown()
        super.onDestroy()
    }

    private fun setManualExpanded(expanded: Boolean) {
        manualExpanded = expanded
        layoutManualConfig.visibility = if (expanded) View.VISIBLE else View.GONE
        btnToggleManual.text = if (expanded) "收起手动配置 ▴" else "手动配置服务器地址与凭证 ▾"
    }

    private fun setLogsExpanded(expanded: Boolean) {
        logsExpanded = expanded
        tvLogs.visibility = if (expanded) View.VISIBLE else View.GONE
        btnClearLogs.visibility = if (expanded) View.VISIBLE else View.GONE
        btnToggleLogs.text = if (expanded) "运行记录 ▴" else "运行记录 ▾"
    }

    private fun launchQrScanner() {
        val options = ScanOptions().apply {
            setDesiredBarcodeFormats(ScanOptions.QR_CODE)
            setPrompt("请对准「来信」控制台展示的设备配对二维码")
            setBeepEnabled(false)
            setOrientationLocked(false)
        }
        qrScanLauncher.launch(options)
    }

    private fun testConnectionAndFlush() {
        btnSaveAndTest.isEnabled = false
        btnSaveAndTest.text = "正在验证连接..."
        ioExecutor.execute {
            val (ok, msg) = HttpPusher.ping(this)
            if (ok) {
                HttpPusher.flushOfflineQueue(this)
            }
            runOnUiThread {
                btnSaveAndTest.isEnabled = true
                btnSaveAndTest.text = "保存并验证连接"
                Toast.makeText(this, msg, Toast.LENGTH_SHORT).show()
                refreshAllUi()
            }
        }
    }

    private fun saveUrlAndToken(): Boolean {
        val url = etServerUrl.text.toString().trim()
        val token = etDeviceToken.text.toString().trim()
        if (SmsParser.buildHttpApiUrl(url, "/api/device/ping") == null || token.isEmpty()) {
            Toast.makeText(this, "请填写有效的服务器地址与设备凭证", Toast.LENGTH_SHORT).show()
            return false
        }
        config.serverUrl = url
        config.deviceToken = token
        config.receiveEnabled = switchReceiveEnabled.isChecked
        return true
    }

    private fun refreshAllUi() {
        renderStatus()
        renderLogs()

        val missing = missingPermissions(corePermissions())
        if (missing.isEmpty()) {
            cardPermissions.visibility = View.GONE
        } else {
            cardPermissions.visibility = View.VISIBLE
            tvPermissionDesc.text = "尚缺 ${missing.size} 项必要权限，授权后方可在新短信到达时识别卡槽并推送。"
        }
    }

    private fun renderStatus() {
        val configured = config.serverUrl.isNotBlank() && config.deviceToken.isNotBlank()
        when {
            !configured -> {
                tvStatusBadge.text = "待配对"
                tvStatusBadge.setBackgroundResource(R.drawable.bg_pill_warn)
                tvStatusBadge.setTextColor(Color.parseColor("#B45309"))
            }
            config.receiveEnabled -> {
                tvStatusBadge.text = "运行中"
                tvStatusBadge.setBackgroundResource(R.drawable.bg_pill_ok)
                tvStatusBadge.setTextColor(Color.parseColor("#15803D"))
            }
            else -> {
                tvStatusBadge.text = "已暂停"
                tvStatusBadge.setBackgroundResource(R.drawable.bg_pill_muted)
                tvStatusBadge.setTextColor(Color.parseColor("#475569"))
            }
        }

        tvServerSummary.text = if (configured) {
            "绑定服务：${config.serverUrl}"
        } else {
            "绑定服务：尚未配对服务器"
        }

        val sims = SimHelper.getActiveSims(this)
        val queueCount = OfflineQueueDb.getInstance(this).count()
        val simText = if (sims.isEmpty()) {
            "未检测到 SIM 卡或尚未授权"
        } else {
            sims.joinToString(" | ") { s ->
                val carrier = s.carrier.ifBlank { "未知运营商" }
                "卡槽 ${s.slot} · $carrier"
            }
        }
        tvSimInfo.text = "卡槽状态：$simText"
        tvQueueCount.text = if (queueCount == 0) {
            "待补推队列：0 条"
        } else {
            "待补推队列：$queueCount 条（网络恢复后自动补推）"
        }
    }

    private fun renderLogs() {
        val lines = LogStore.list(this)
        tvLogs.text = if (lines.isEmpty()) "暂无运行记录" else lines.joinToString("\n")
    }

    private fun corePermissions(): List<String> = listOf(
        Manifest.permission.RECEIVE_SMS,
        Manifest.permission.READ_SMS,
        Manifest.permission.READ_PHONE_STATE,
    )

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
