package com.linkbridge.tether

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Intent
import android.os.Binder
import android.os.IBinder
import android.util.Log
import androidx.lifecycle.LifecycleService
import androidx.lifecycle.lifecycleScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import java.io.InputStream
import java.io.OutputStream
import java.net.InetAddress
import java.net.InetSocketAddress
import java.net.ServerSocket
import java.net.Socket
import java.util.concurrent.atomic.AtomicLong

class Socks5Service : LifecycleService() {

    companion object {
        private const val TAG = "Socks5Service"
        const val PORT = 1080
        private const val CHANNEL_ID = "socks5_channel"
        private const val NOTIF_ID = 1
        private const val IDLE_TIMEOUT_MS = 5 * 60 * 1000L   // 5 minutes

        const val ACTION_GET_STATS = "com.linkbridge.tether.GET_STATS"
    }

    inner class LocalBinder : Binder() {
        fun getService(): Socks5Service = this@Socks5Service
    }

    private val binder = LocalBinder()

    @Volatile var isRunning = false
        private set

    val bytesSent     = AtomicLong(0)
    val bytesReceived = AtomicLong(0)
    val activeConnections = AtomicLong(0)

    private var serverSocket: ServerSocket? = null
    private var acceptJob: Job? = null

    // ── Lifecycle ──────────────────────────────────────────────────────────

    override fun onCreate() {
        super.onCreate()
        createNotificationChannel()
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        super.onStartCommand(intent, flags, startId)
        if (!isRunning) startProxy()
        return START_STICKY
    }

    override fun onBind(intent: Intent): IBinder {
        super.onBind(intent)
        return binder
    }

    override fun onDestroy() {
        stopProxy()
        super.onDestroy()
    }

    // ── Public API ─────────────────────────────────────────────────────────

    fun startProxy() {
        if (isRunning) return
        isRunning = true
        bytesSent.set(0)
        bytesReceived.set(0)
        activeConnections.set(0)

        startForeground(NOTIF_ID, buildNotification("SOCKS5 running on 127.0.0.1:$PORT"))

        acceptJob = lifecycleScope.launch(Dispatchers.IO) {
            try {
                val ss = ServerSocket()
                ss.reuseAddress = true
                // Bind explicitly to IPv4 127.0.0.1. InetAddress.getLoopbackAddress()
                // can resolve to IPv6 ::1 on Android, which adb forward tcp:1080
                // (IPv4 loopback) cannot reach.
                ss.bind(InetSocketAddress(InetAddress.getByName("127.0.0.1"), PORT))
                serverSocket = ss
                Log.i(TAG, "Listening on 127.0.0.1:$PORT")
                broadcastStatus("running")

                while (isActive) {
                    val client = ss.accept()
                    launch { handleClient(client) }
                }
            } catch (e: Exception) {
                if (isRunning) {
                    Log.e(TAG, "Accept loop error: ${e.message}")
                    stopForeground(STOP_FOREGROUND_REMOVE)
                    stopSelf()
                }
            } finally {
                isRunning = false
                broadcastStatus("stopped")
            }
        }
    }

    fun stopProxy() {
        isRunning = false
        try { serverSocket?.close() } catch (_: Exception) {}
        acceptJob?.cancel()
        stopForeground(STOP_FOREGROUND_REMOVE)
        stopSelf()
        broadcastStatus("stopped")
    }

    // ── SOCKS5 handler ─────────────────────────────────────────────────────

    private suspend fun handleClient(client: Socket) = withContext(Dispatchers.IO) {
        activeConnections.incrementAndGet()
        try {
            client.soTimeout = IDLE_TIMEOUT_MS.toInt()
            client.tcpNoDelay = true
            val inp = client.getInputStream()
            val out = client.getOutputStream()

            // --- Greeting ---
            // +----+----------+----------+
            // | 5  | NMETHODS | METHODS  |
            val ver = inp.read()
            if (ver != 5) { Log.w(TAG, "Not SOCKS5 (ver=$ver)"); return@withContext }

            val nMethods = inp.read()
            val methods = ByteArray(nMethods)
            inp.readFully(methods)

            // We only support NO AUTH (0x00)
            if (0.toByte() !in methods) {
                out.write(byteArrayOf(5, 0xFF.toByte()))   // no acceptable method
                return@withContext
            }
            out.write(byteArrayOf(5, 0))   // chosen: NO AUTH

            // --- Request ---
            // +----+-----+-------+------+----------+----------+
            // | 5  |  CMD| 0x00  | ATYP | DST.ADDR | DST.PORT |
            val reqVer   = inp.read()
            val cmd      = inp.read()
            val rsv      = inp.read()   // must be 0x00
            val atyp     = inp.read()

            if (reqVer != 5 || cmd != 1) {   // only CONNECT supported
                sendReply(out, 7)             // Command not supported
                return@withContext
            }

            val destHost: String
            val destPort: Int

            when (atyp) {
                1 -> {   // IPv4
                    val addr = ByteArray(4)
                    inp.readFully(addr)
                    destHost = InetAddress.getByAddress(addr).hostAddress!!
                }
                3 -> {   // Domain name
                    val len = inp.read()
                    val domainBytes = ByteArray(len)
                    inp.readFully(domainBytes)
                    destHost = String(domainBytes, Charsets.US_ASCII)
                }
                4 -> {   // IPv6
                    val addr = ByteArray(16)
                    inp.readFully(addr)
                    destHost = InetAddress.getByAddress(addr).hostAddress!!
                }
                else -> {
                    sendReply(out, 8)   // Address type not supported
                    return@withContext
                }
            }

            destPort = (inp.read() shl 8) or inp.read()

            // --- Connect to target ---
            Log.i(TAG, "CONNECT $destHost:$destPort")
            val target: Socket
            try {
                target = Socket()
                target.soTimeout = IDLE_TIMEOUT_MS.toInt()
                target.tcpNoDelay = true
                target.connect(InetSocketAddress(destHost, destPort), 10_000)
            } catch (e: Exception) {
                Log.w(TAG, "CONNECT fail $destHost:$destPort — ${e.message}")
                sendReply(out, 5)   // Connection refused / host unreachable
                return@withContext
            }

            sendReply(out, 0)   // Succeeded
            Log.i(TAG, "CONNECT ok $destHost:$destPort")

            // --- Relay bytes ───────────────────────────────────────────────
            val t1 = launch {
                try { relay(target.getInputStream(), out,  bytesSent) }
                catch (_: Exception) {}
                finally { silentClose(client); silentClose(target) }
            }
            val t2 = launch {
                try { relay(inp, target.getOutputStream(), bytesReceived) }
                catch (_: Exception) {}
                finally { silentClose(client); silentClose(target) }
            }
            t1.join()
            t2.join()
            Log.i(TAG, "CLOSED $destHost:$destPort")
        } catch (e: Exception) {
            Log.w(TAG, "Client error: ${e.message}")
        } finally {
            silentClose(client)
            activeConnections.decrementAndGet()
        }
    }

    private fun relay(src: InputStream, dst: OutputStream, counter: AtomicLong) {
        val buf = ByteArray(64 * 1024)
        var n: Int
        while (src.read(buf).also { n = it } != -1) {
            dst.write(buf, 0, n)
            dst.flush()
            counter.addAndGet(n.toLong())
        }
    }

    private fun sendReply(out: OutputStream, rep: Int) {
        // Minimal reply: VER REP RSV ATYP BND.ADDR(4 bytes) BND.PORT(2 bytes)
        out.write(byteArrayOf(5, rep.toByte(), 0, 1, 0, 0, 0, 0, 0, 0))
        out.flush()
    }

    private fun silentClose(c: AutoCloseable?) {
        try { c?.close() } catch (_: Exception) {}
    }

    // ── Notification helpers ───────────────────────────────────────────────

    private fun createNotificationChannel() {
        val ch = NotificationChannel(
            CHANNEL_ID,
            "SOCKS5 Proxy Service",
            NotificationManager.IMPORTANCE_LOW
        ).apply { description = "USB tether proxy running" }
        getSystemService(NotificationManager::class.java).createNotificationChannel(ch)
    }

    private fun buildNotification(text: String): Notification {
        val pi = PendingIntent.getActivity(
            this, 0,
            Intent(this, MainActivity::class.java),
            PendingIntent.FLAG_IMMUTABLE
        )
        return Notification.Builder(this, CHANNEL_ID)
            .setContentTitle("LinkBridge")
            .setContentText(text)
            .setSmallIcon(android.R.drawable.ic_menu_share)
            .setContentIntent(pi)
            .setOngoing(true)
            .build()
    }

    private fun broadcastStatus(status: String) {
        sendBroadcast(Intent("com.linkbridge.tether.STATUS").apply {
            putExtra("status", status)
            putExtra("sent", bytesSent.get())
            putExtra("received", bytesReceived.get())
            putExtra("connections", activeConnections.get())
        })
    }

    // ── readFully helper (InputStream extension) ───────────────────────────
    private fun InputStream.readFully(buf: ByteArray) {
        var offset = 0
        while (offset < buf.size) {
            val n = read(buf, offset, buf.size - offset)
            if (n == -1) throw java.io.EOFException()
            offset += n
        }
    }
}
