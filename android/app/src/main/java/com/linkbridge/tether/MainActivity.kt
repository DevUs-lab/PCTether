package com.linkbridge.tether

import android.Manifest
import android.content.BroadcastReceiver
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.content.ServiceConnection
import android.content.pm.PackageManager
import android.content.res.ColorStateList
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.IBinder
import android.os.Looper
import android.provider.Settings
import android.text.method.LinkMovementMethod
import android.view.View
import android.widget.Button
import android.widget.TextView
import android.widget.Toast
import androidx.appcompat.app.AppCompatActivity
import androidx.appcompat.widget.SwitchCompat
import androidx.core.app.ActivityCompat
import androidx.core.content.ContextCompat

class MainActivity : AppCompatActivity() {

    private var service: Socks5Service? = null
    private var bound = false
    private var updatingWifiSwitch = false

    private lateinit var btnToggle: Button
    private lateinit var tvStatus: TextView
    private lateinit var tvPcStatus: TextView
    private lateinit var tvStats: TextView
    private lateinit var tvVersion: TextView
    private lateinit var tvLinks: TextView
    private lateinit var switchWifi: SwitchCompat
    private lateinit var tvWifiWarning: TextView
    private lateinit var tvWifiDetails: TextView
    private lateinit var wifiTokenPanel: View
    private lateinit var tvWifiToken: TextView
    private lateinit var btnRegenerateToken: Button
    private lateinit var btnBattery: Button

    private val uiHandler = Handler(Looper.getMainLooper())
    private val statsTicker = object : Runnable {
        override fun run() {
            updateStats()
            uiHandler.postDelayed(this, 1000)
        }
    }

    private val conn = object : ServiceConnection {
        override fun onServiceConnected(name: ComponentName?, binder: IBinder?) {
            service = (binder as Socks5Service.LocalBinder).getService()
            bound = true
            updateUI()
        }
        override fun onServiceDisconnected(name: ComponentName?) {
            service = null
            bound = false
        }
    }

    private val statusReceiver = object : BroadcastReceiver() {
        override fun onReceive(context: Context?, intent: Intent?) {
            intent ?: return
            val status   = intent.getStringExtra("status") ?: return
            val sent     = intent.getLongExtra("sent", 0)
            val received = intent.getLongExtra("received", 0)
            val conns    = intent.getLongExtra("connections", 0)
            val pcLinked = intent.getBooleanExtra("pc_connected", false)
            val pcWifi   = intent.getBooleanExtra("pc_wifi", false)
            val wifiOn   = intent.getBooleanExtra("wifi_mode", false)

            runOnUiThread {
                applyServiceStatus(status)
                updateStatsText(sent, received, conns)
                setWifiSwitchSilently(wifiOn)
                updatePcStatus(pcLinked, pcWifi)
                updateWifiUI()
            }
        }
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContentView(R.layout.activity_main)

        btnToggle = findViewById(R.id.btnToggle)
        tvStatus  = findViewById(R.id.tvStatus)
        tvPcStatus = findViewById(R.id.tvPcStatus)
        tvStats   = findViewById(R.id.tvStats)
        tvVersion = findViewById(R.id.tvVersion)
        tvLinks   = findViewById(R.id.tvLinks)
        switchWifi = findViewById(R.id.switchWifi)
        tvWifiWarning = findViewById(R.id.tvWifiWarning)
        tvWifiDetails = findViewById(R.id.tvWifiDetails)
        wifiTokenPanel = findViewById(R.id.wifiTokenPanel)
        tvWifiToken = findViewById(R.id.tvWifiToken)
        btnRegenerateToken = findViewById(R.id.btnRegenerateToken)
        btnBattery = findViewById(R.id.btnBattery)
        tvVersion.text = "Version ${appVersion()}"
        tvLinks.movementMethod = LinkMovementMethod.getInstance()

        btnToggle.setOnClickListener {
            val svc = service
            if (svc != null && svc.isRunning) {
                svc.stopProxy()
            } else {
                requestNotificationPermission()
                startForegroundSvc()
            }
        }

        switchWifi.setOnCheckedChangeListener { _, isChecked ->
            if (updatingWifiSwitch) return@setOnCheckedChangeListener
            val svc = service
            if (svc == null || !svc.isRunning) {
                setWifiSwitchSilently(false)
                Toast.makeText(this, "Start PCTether first, then turn on Wi-Fi mode", Toast.LENGTH_SHORT).show()
                updateWifiUI()
                return@setOnCheckedChangeListener
            }
            if (svc.wifiMode != isChecked) {
                svc.setWifiMode(isChecked)
                updateWifiUI()
            }
        }

        btnRegenerateToken.setOnClickListener {
            val svc = service ?: return@setOnClickListener
            svc.regenerateWifiToken()
            updateWifiUI()
        }

        btnBattery.setOnClickListener {
            try {
                startActivity(Intent(Settings.ACTION_IGNORE_BATTERY_OPTIMIZATION_SETTINGS))
            } catch (e: Exception) {
                try {
                    startActivity(Intent(Settings.ACTION_SETTINGS))
                } catch (_: Exception) {
                }
            }
        }

        requestNotificationPermission()
    }

    override fun onStart() {
        super.onStart()
        val filter = IntentFilter("com.linkbridge.tether.STATUS")
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            registerReceiver(statusReceiver, filter, RECEIVER_NOT_EXPORTED)
        } else {
            @Suppress("UnspecifiedRegisterReceiverFlag")
            registerReceiver(statusReceiver, filter)
        }
        bindService(
            Intent(this, Socks5Service::class.java),
            conn, Context.BIND_AUTO_CREATE
        )
        uiHandler.post(statsTicker)
    }

    override fun onStop() {
        super.onStop()
        uiHandler.removeCallbacks(statsTicker)
        unregisterReceiver(statusReceiver)
        if (bound) {
            unbindService(conn)
            bound = false
        }
    }

    private fun startForegroundSvc() {
        val intent = Intent(this, Socks5Service::class.java)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            startForegroundService(intent)
        } else {
            startService(intent)
        }
    }

    private fun updateUI() {
        val svc = service ?: return
        applyServiceStatus(if (svc.isRunning) "running" else "stopped")
        updatePcStatus(svc.pcConnected, svc.pcWifiConnected)
        updateWifiUI()
        updateStats()
    }

    private fun setWifiSwitchSilently(checked: Boolean) {
        if (switchWifi.isChecked == checked) return
        updatingWifiSwitch = true
        switchWifi.isChecked = checked
        updatingWifiSwitch = false
    }

    private fun updateWifiUI() {
        val svc = service ?: return
        tvWifiWarning.visibility = View.VISIBLE
        tvWifiWarning.text =
            "Use only on trusted networks. A 4-digit PIN is low entropy and SOCKS5 is not encrypted."
        if (svc.wifiMode) {
            setWifiSwitchSilently(true)
            wifiTokenPanel.visibility = View.VISIBLE
            tvWifiToken.text = svc.wifiToken
            btnRegenerateToken.visibility = View.VISIBLE
            val addresses = svc.wifiAddresses()
            val addrText = if (addresses.isEmpty()) {
                "No Wi-Fi/hotspot IPv4 address found"
            } else {
                addresses.joinToString("\n")
            }
            tvWifiDetails.visibility = View.VISIBLE
            tvWifiDetails.text =
                "Wi-Fi mode is ON\nPort: ${Socks5Service.PORT}\nPhone IPv4:\n$addrText\n\n" +
                "PC command:\npctether up --wifi <phone-ip>:${Socks5Service.PORT} --token <token>"
        } else {
            setWifiSwitchSilently(false)
            wifiTokenPanel.visibility = View.GONE
            btnRegenerateToken.visibility = View.GONE
            tvWifiDetails.visibility = View.VISIBLE
            tvWifiDetails.text =
                "Wi-Fi mode is OFF\nTurn on Wi-Fi mode to show the phone's IPv4 address and 4-digit token."
        }
    }

    private fun updatePcStatus(connected: Boolean, wifi: Boolean) {
        when {
            connected && wifi -> {
                tvPcStatus.text = "Phone is connected with PC via Wi-Fi"
                tvPcStatus.setBackgroundResource(R.drawable.bg_badge_wifi)
                tvPcStatus.setTextColor(ContextCompat.getColor(this, R.color.badge_wifi_text))
            }
            connected -> {
                tvPcStatus.text = "Phone is connected with PC"
                tvPcStatus.setBackgroundResource(R.drawable.bg_badge_usb)
                tvPcStatus.setTextColor(ContextCompat.getColor(this, R.color.badge_usb_text))
            }
            else -> {
                tvPcStatus.text = "Not connected to PC"
                tvPcStatus.setBackgroundResource(R.drawable.bg_badge_off)
                tvPcStatus.setTextColor(ContextCompat.getColor(this, R.color.badge_off_text))
            }
        }
    }

    private fun applyServiceStatus(status: String) {
        val running = status == "running"
        tvStatus.text = status.replaceFirstChar { it.uppercase() }
        tvStatus.setTextColor(
            ContextCompat.getColor(this, if (running) R.color.status_running else R.color.text_muted)
        )
        btnToggle.text = if (running) "Stop" else "Start"
        btnToggle.backgroundTintList = ColorStateList.valueOf(
            ContextCompat.getColor(this, if (running) R.color.button_stop else R.color.button_start)
        )
    }

    private fun updateStatsText(sent: Long, received: Long, connections: Long) {
        tvStats.text =
            "Sent ${formatBytes(sent)}   Received ${formatBytes(received)}\nConnections: $connections"
    }

    private fun updateStats() {
        val svc = service ?: return
        updateStatsText(svc.bytesSent.get(), svc.bytesReceived.get(), svc.activeConnections.get())
        if (svc.wifiMode) updateWifiUI()
    }

    private fun requestNotificationPermission() {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            if (ContextCompat.checkSelfPermission(this, Manifest.permission.POST_NOTIFICATIONS)
                != PackageManager.PERMISSION_GRANTED) {
                ActivityCompat.requestPermissions(
                    this,
                    arrayOf(Manifest.permission.POST_NOTIFICATIONS),
                    1001
                )
            }
        }
    }

    private fun appVersion(): String {
        return try {
            packageManager.getPackageInfo(packageName, 0).versionName ?: "unknown"
        } catch (e: Exception) {
            "unknown"
        }
    }

    private fun formatBytes(bytes: Long): String {
        return when {
            bytes >= 1_000_000_000 -> "%.1f GB".format(bytes / 1_000_000_000.0)
            bytes >= 1_000_000     -> "%.1f MB".format(bytes / 1_000_000.0)
            bytes >= 1_000         -> "%.1f KB".format(bytes / 1_000.0)
            else                   -> "$bytes B"
        }
    }
}
