package com.smshub.client

import android.Manifest
import android.content.pm.PackageManager
import android.os.Bundle
import android.widget.Button
import android.widget.EditText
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

    private lateinit var tvConnectionStatus: TextView
    private lateinit var tvSimInfo: TextView
    private lateinit var tvQueueCount: TextView
    private lateinit var btnGrantPermissions: Button
    private lateinit var btnScanQr: Button
    private lateinit var etServerUrl: EditText
    private lateinit var etDeviceToken: EditText
    private lateinit var switchReceiveEnabled: SwitchCompat
    private lateinit var btnSaveAndTest: Button
    private lateinit var btnSyncHistory: Button
    private lateinit var btnClearLogs: Button
    private lateinit var tvLogs: TextView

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
            Toast.makeText(this, "需要相机权限才能扫描配对二维码", Toast.LENGTH_SHORT).show()
        }
    }

    private val qrScanLauncher = registerForActivityResult(ScanContract()) { result ->
        val raw = result.contents ?: return@registerForActivityResult
        val parsed = SmsParser.parsePairingQr(raw)
        if (parsed == null) {
            Toast.makeText(this, "二维码格式无效，请扫描 Web 端设备配对二维码", Toast.LENGTH_SHORT).show()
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
        LogStore.append(this, "扫码配置成功：$serverUrl")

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

        tvConnectionStatus = findViewById(R.id.tvConnectionStatus)
        tvSimInfo = findViewById(R.id.tvSimInfo)
        tvQueueCount = findViewById(R.id.tvQueueCount)
        btnGrantPermissions = findViewById(R.id.btnGrantPermissions)
        btnScanQr = findViewById(R.id.btnScanQr)
        etServerUrl = findViewById(R.id.etServerUrl)
        etDeviceToken = findViewById(R.id.etDeviceToken)
        switchReceiveEnabled = findViewById(R.id.switchReceiveEnabled)
        btnSaveAndTest = findViewById(R.id.btnSaveAndTest)
        btnSyncHistory = findViewById(R.id.btnSyncHistory)
        btnClearLogs = findViewById(R.id.btnClearLogs)
        tvLogs = findViewById(R.id.tvLogs)

        etServerUrl.setText(config.serverUrl)
        etDeviceToken.setText(config.deviceToken)
        switchReceiveEnabled.isChecked = config.receiveEnabled

        switchReceiveEnabled.setOnCheckedChangeListener { _, isChecked ->
            config.receiveEnabled = isChecked
            LogStore.append(this, if (isChecked) "已开启短信主动推送" else "已暂停短信主动推送")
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

    private fun launchQrScanner() {
        val options = ScanOptions().apply {
            setDesiredBarcodeFormats(ScanOptions.QR_CODE)
            setPrompt("请对准 Web 控制台设备配对二维码")
            setBeepEnabled(false)
            setOrientationLocked(false)
        }
        qrScanLauncher.launch(options)
    }

    private fun testConnectionAndFlush() {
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
        renderStatus()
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

    private fun renderStatus() {
        tvConnectionStatus.text = if (config.receiveEnabled) {
            "工作模式：收到短信即主动推送（无心跳 / 无常驻后台）"
        } else {
            "工作模式：已暂停接收"
        }
        val sims = SimHelper.getActiveSims(this)
        val queueCount = OfflineQueueDb.getInstance(this).count()
        val simText = if (sims.isEmpty()) {
            "无（请确认已授予电话状态权限并插入 SIM 卡）"
        } else {
            sims.joinToString(" | ") { s ->
                val name = s.carrier.ifBlank { "未知运营商" }
                "SIM${s.slot}: $name (subId=${s.subId})"
            }
        }
        tvSimInfo.text = "双卡识别：$simText"
        tvQueueCount.text = "待补推短信队列：$queueCount 条"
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
