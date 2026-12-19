package com.linkbridge.tether

import android.Manifest
import android.content.BroadcastReceiver
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.content.ServiceConnection
import android.content.pm.PackageManager
import android.graphics.Color
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.IBinder
import android.os.Looper
import android.text.method.LinkMovementMethod
import android.widget.Button
import android.widget.TextView
import androidx.appcompat.app.AppCompatActivity
import androidx.core.app.ActivityCompat
import androidx.core.content.ContextCompat

class MainActivity : AppCompatActivity() {

    private var service: Socks5Service? = null
    private var bound = false

    private lateinit var btnToggle: Button
    private lateinit var tvStatus: TextView
    private lateinit var tvPcStatus: TextView
    private lateinit var tvStats: TextView
    private lateinit var tvVersion: TextView
    private lateinit var tvLinks: TextView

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

            runOnUiThread {
                tvStatus.text = "Status: $status"
                tvStats.text  = "↑ ${formatBytes(sent)}  ↓ ${formatBytes(received)}  connections: $conns"
                btnToggle.text = if (status == "running") "Stop" else "Start"
                updatePcStatus(pcLinked)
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
        tvStatus.text  = if (svc.isRunning) "Status: running" else "Status: stopped"
        btnToggle.text = if (svc.isRunning) "Stop" else "Start"
        updatePcStatus(svc.pcConnected)
        updateStats()
    }

    private fun updatePcStatus(connected: Boolean) {
        if (connected) {
            tvPcStatus.text = "Phone is connected with PC"
            tvPcStatus.setTextColor(Color.rgb(46, 125, 50))
        } else {
            tvPcStatus.text = "Not connected to PC"
            tvPcStatus.setTextColor(Color.rgb(136, 136, 136))
        }
    }

    private fun updateStats() {
        val svc = service ?: return
        tvStats.text = "↑ ${formatBytes(svc.bytesSent.get())}  ↓ ${formatBytes(svc.bytesReceived.get())}  connections: ${svc.activeConnections.get()}"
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
