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
import kotlinx.coroutines.Job
import kotlinx.coroutines.asCoroutineDispatcher
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import java.io.InputStream
import java.io.OutputStream
import java.net.DatagramPacket
import java.net.DatagramSocket
import java.net.InetAddress
import java.net.InetSocketAddress
import java.net.ServerSocket
import java.net.Socket
import java.net.SocketTimeoutException
import java.util.Collections
import java.util.concurrent.Executors
import java.util.concurrent.atomic.AtomicLong

class Socks5Service : LifecycleService() {

    companion object {
        private const val TAG = "Socks5Service"
        const val PORT = 1080
        const val UDP_RELAY_PORT = 1081
        // PC app keeps a heartbeat connection here while its tunnel is up so
        // the phone screen can show "Phone is connected with PC".
        const val PC_LINK_PORT = 1082
        // Many Android VPN apps (Xray/v2ray based) expose a local SOCKS5
        // inbound. When present, UDP is relayed through it because some VPN
        // tun2socks layers forward TCP only.
        private const val LOCAL_SOCKS_PORT = 10808
        private const val CHANNEL_ID = "socks5_channel"
        private const val NOTIF_ID = 1
        private const val IDLE_TIMEOUT_MS = 5 * 60 * 1000L   // 5 minutes
        private const val UDP_IDLE_TIMEOUT_MS = 2 * 60 * 1000
        private const val UDP_PROTOCOL_VERSION = 1

        const val ACTION_GET_STATS = "com.linkbridge.tether.GET_STATS"
    }

    inner class LocalBinder : Binder() {
        fun getService(): Socks5Service = this@Socks5Service
    }

    private val binder = LocalBinder()

    @Volatile var isRunning = false
        private set

    @Volatile var pcConnected = false
        private set

    val bytesSent     = AtomicLong(0)
    val bytesReceived = AtomicLong(0)
    val activeConnections = AtomicLong(0)

    // Blocking socket relays must not share Dispatchers.IO: its 64-thread
    // limit can be fully occupied by ~30 long-lived connections, starving
    // accept and SOCKS5 greeting handling until the PC health check times out.
    private val ioExecutor = Executors.newCachedThreadPool { r ->
        Thread(r, "pctether-io").apply { isDaemon = true }
    }
    private val ioDispatcher = ioExecutor.asCoroutineDispatcher()

    private var serverSocket: ServerSocket? = null
    private var acceptJob: Job? = null
    private var udpServerSocket: ServerSocket? = null
    private var udpAcceptJob: Job? = null
    private val activeUdpClients: MutableSet<Socket> =
        Collections.synchronizedSet(HashSet())
    private var pcLinkServerSocket: ServerSocket? = null
    private var pcLinkJob: Job? = null
    private val pcLinkClients: MutableSet<Socket> =
        Collections.synchronizedSet(HashSet())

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
        ioDispatcher.close()
        super.onDestroy()
    }

    // ── Public API ─────────────────────────────────────────────────────────

    fun startProxy() {
        if (isRunning) return
        isRunning = true
        bytesSent.set(0)
        bytesReceived.set(0)
        activeConnections.set(0)

        startForeground(NOTIF_ID, buildNotification(notificationText()))

        acceptJob = lifecycleScope.launch(ioDispatcher) {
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

        udpAcceptJob = lifecycleScope.launch(ioDispatcher) {
            try {
                val ss = ServerSocket()
                ss.reuseAddress = true
                ss.bind(InetSocketAddress(InetAddress.getByName("127.0.0.1"), UDP_RELAY_PORT))
                udpServerSocket = ss
                Log.i(TAG, "UDP relay listening on 127.0.0.1:$UDP_RELAY_PORT")
                while (isActive) {
                    val client = ss.accept()
                    activeUdpClients.add(client)
                    launch { handleUdpRelay(client) }
                }
            } catch (e: Exception) {
                if (isRunning) {
                    Log.e(TAG, "UDP relay accept error: ${e.message}")
                }
            }
        }

        pcLinkJob = lifecycleScope.launch(ioDispatcher) {
            try {
                val ss = ServerSocket()
                ss.reuseAddress = true
                ss.bind(InetSocketAddress(InetAddress.getByName("127.0.0.1"), PC_LINK_PORT))
                pcLinkServerSocket = ss
                Log.i(TAG, "PC link listening on 127.0.0.1:$PC_LINK_PORT")
                while (isActive) {
                    val client = ss.accept()
                    synchronized(pcLinkClients) { pcLinkClients.add(client) }
                    setPcConnected(true)
                    launch { handlePcLink(client) }
                }
            } catch (e: Exception) {
                if (isRunning) {
                    Log.e(TAG, "PC link accept error: ${e.message}")
                }
            }
        }
    }

    // Keeps the "connected to PC" indicator in sync with the PC heartbeat
    // connection (adb forward tcp:1082).
    private suspend fun handlePcLink(client: Socket) = withContext(ioDispatcher) {
        try {
            client.tcpNoDelay = true
            // The PC sends a heartbeat every 5 seconds. If none arrives for
            // 20 seconds the cable/PC is gone, so drop the stale link.
            client.soTimeout = 20_000
            val inp = client.getInputStream()
            val buf = ByteArray(64)
            while (isActive && isRunning) {
                try {
                    if (inp.read(buf) < 0) break
                } catch (_: SocketTimeoutException) {
                    Log.i(TAG, "PC link heartbeat timeout")
                    break
                }
            }
        } catch (e: Exception) {
            Log.i(TAG, "PC link closed: ${e.message}")
        } finally {
            val empty = synchronized(pcLinkClients) {
                pcLinkClients.remove(client)
                pcLinkClients.isEmpty()
            }
            silentClose(client)
            if (empty) setPcConnected(false)
        }
    }

    @Synchronized
    private fun setPcConnected(connected: Boolean) {
        val any = synchronized(pcLinkClients) { pcLinkClients.isNotEmpty() }
        val effective = connected && any
        if (pcConnected == effective) return
        pcConnected = effective
        Log.i(TAG, "PC link ${if (effective) "connected" else "disconnected"}")
        if (isRunning) {
            val nm = getSystemService(NotificationManager::class.java)
            nm.notify(NOTIF_ID, buildNotification(notificationText()))
            broadcastStatus("running")
        }
    }

    fun stopProxy() {
        isRunning = false
        try { serverSocket?.close() } catch (_: Exception) {}
        try { udpServerSocket?.close() } catch (_: Exception) {}
        try { pcLinkServerSocket?.close() } catch (_: Exception) {}
        val clients = synchronized(activeUdpClients) { activeUdpClients.toList() }
        for (c in clients) silentClose(c)
        activeUdpClients.clear()
        val pcClients = synchronized(pcLinkClients) { pcLinkClients.toList() }
        for (c in pcClients) silentClose(c)
        synchronized(pcLinkClients) { pcLinkClients.clear() }
        pcConnected = false
        acceptJob?.cancel()
        udpAcceptJob?.cancel()
        pcLinkJob?.cancel()
        stopForeground(STOP_FOREGROUND_REMOVE)
        stopSelf()
        broadcastStatus("stopped")
    }

    // ── SOCKS5 handler ─────────────────────────────────────────────────────

    private suspend fun handleClient(client: Socket) = withContext(ioDispatcher) {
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

    // UDP relay over the same ADB TCP forward (adb forward cannot forward UDP).
    // Protocol: 1-byte version, 1-byte ATYP (1=IPv4, 4=IPv6, 3=domain),
    // address bytes, 2-byte big-endian port; then frames of
    // 2-byte big-endian length + UDP payload in both directions.
    private suspend fun handleUdpRelay(client: Socket) = withContext(ioDispatcher) {
        activeConnections.incrementAndGet()
        var upstream: UdpUpstream? = null
        try {
            client.tcpNoDelay = true
            client.soTimeout = UDP_IDLE_TIMEOUT_MS
            val inp = client.getInputStream()
            val out = client.getOutputStream()

            val ver = inp.read()
            if (ver != UDP_PROTOCOL_VERSION) {
                Log.w(TAG, "UDP relay bad version=$ver")
                return@withContext
            }
            val atyp = inp.read()
            val host = when (atyp) {
                1 -> {
                    val b = ByteArray(4)
                    inp.readFully(b)
                    InetAddress.getByAddress(b).hostAddress!!
                }
                4 -> {
                    val b = ByteArray(16)
                    inp.readFully(b)
                    InetAddress.getByAddress(b).hostAddress!!
                }
                3 -> {
                    val len = inp.read()
                    if (len <= 0) return@withContext
                    val b = ByteArray(len)
                    inp.readFully(b)
                    String(b, Charsets.US_ASCII)
                }
                else -> {
                    Log.w(TAG, "UDP relay bad atyp=$atyp")
                    return@withContext
                }
            }
            val port = (inp.read() shl 8) or inp.read()
            if (port <= 0) return@withContext

            val target = InetSocketAddress(InetAddress.getByName(host), port)
            val up = openUdpUpstream(target)
            upstream = up
            val sock = up.socket
            Log.i(TAG, "UDP ASSOCIATE $host:$port (viaLocalSocks=${up.isSocks})")

            val sender = launch {
                try {
                    while (isActive) {
                        val len = readU16(inp)
                        if (len < 0) break
                        if (len == 0) continue
                        val payload = ByteArray(len)
                        inp.readFully(payload)
                        up.send(payload, len)
                        bytesSent.addAndGet(len.toLong())
                    }
                } catch (e: Exception) {
                    Log.w(TAG, "UDP send loop $host:$port: ${e.message}")
                } finally {
                    up.close()
                    silentClose(client)
                }
            }

            val buf = ByteArray(65535)
            val outLock = Any()
            try {
                while (isActive) {
                    val pkt = DatagramPacket(buf, buf.size)
                    try {
                        sock.receive(pkt)
                    } catch (_: SocketTimeoutException) {
                        Log.i(TAG, "UDP idle timeout $host:$port")
                        break
                    }
                    var off = pkt.offset
                    var len = pkt.length
                    if (up.isSocks) {
                        if (len < 10) continue
                        val frag = pkt.data[off + 2].toInt() and 0xff
                        if (frag != 0) continue
                        val atyp = pkt.data[off + 3].toInt() and 0xff
                        val headerLen = when (atyp) {
                            1 -> 4 + 4 + 2
                            4 -> 4 + 16 + 2
                            3 -> {
                                if (len < 5) continue
                                4 + 1 + (pkt.data[off + 4].toInt() and 0xff) + 2
                            }
                            else -> continue
                        }
                        if (len <= headerLen) continue
                        off += headerLen
                        len -= headerLen
                    }
                    if (len <= 0) continue
                    val frame = ByteArray(2 + len)
                    frame[0] = ((len shr 8) and 0xff).toByte()
                    frame[1] = (len and 0xff).toByte()
                    System.arraycopy(pkt.data, off, frame, 2, len)
                    synchronized(outLock) {
                        out.write(frame)
                        out.flush()
                    }
                    bytesReceived.addAndGet(len.toLong())
                }
            } catch (e: Exception) {
                Log.w(TAG, "UDP receive loop $host:$port: ${e.message}")
            } finally {
                up.close()
                silentClose(client)
                sender.cancel()
            }
        } catch (e: Exception) {
            Log.w(TAG, "UDP relay client error: ${e.message}")
        } finally {
            upstream?.close()
            silentClose(client)
            activeUdpClients.remove(client)
            activeConnections.decrementAndGet()
        }
    }

    private class UdpUpstream(
        val socket: DatagramSocket,
        private val control: Socket?,
        private val socksHeader: ByteArray?
    ) {
        val isSocks: Boolean get() = socksHeader != null

        fun send(data: ByteArray, length: Int) {
            val packet = if (socksHeader != null) {
                val buf = ByteArray(socksHeader.size + length)
                System.arraycopy(socksHeader, 0, buf, 0, socksHeader.size)
                System.arraycopy(data, 0, buf, socksHeader.size, length)
                DatagramPacket(buf, buf.size)
            } else {
                DatagramPacket(data, length)
            }
            socket.send(packet)
        }

        fun close() {
            try { socket.close() } catch (_: Exception) {}
            try { control?.close() } catch (_: Exception) {}
        }
    }

    // Tries the VPN app's local SOCKS5 UDP relay first (UDP ASSOCIATE).
    // Returns null when no local SOCKS5 proxy is reachable so callers can
    // fall back to a direct DatagramSocket.
    private fun openUdpUpstream(target: InetSocketAddress): UdpUpstream {
        val proxy = tryOpenLocalSocksUdp(target)
        if (proxy != null) return proxy
        val sock = DatagramSocket()
        sock.soTimeout = UDP_IDLE_TIMEOUT_MS
        sock.connect(target)
        return UdpUpstream(sock, null, null)
    }

    private fun tryOpenLocalSocksUdp(target: InetSocketAddress): UdpUpstream? {
        var control: Socket? = null
        try {
            val c = Socket()
            control = c
            c.connect(InetSocketAddress("127.0.0.1", LOCAL_SOCKS_PORT), 300)
            c.soTimeout = 1000
            c.tcpNoDelay = true
            val inp = c.getInputStream()
            val out = c.getOutputStream()

            out.write(byteArrayOf(5, 1, 0))
            out.flush()
            val greet = ByteArray(2)
            inp.readFully(greet)
            if (greet[0] != 5.toByte() || greet[1] != 0.toByte()) {
                silentClose(c)
                return null
            }

            // UDP ASSOCIATE with unspecified client address/port.
            out.write(byteArrayOf(5, 3, 0, 1, 0, 0, 0, 0, 0, 0))
            out.flush()
            val reply = ByteArray(4)
            inp.readFully(reply)
            if (reply[0] != 5.toByte() || reply[1] != 0.toByte()) {
                silentClose(c)
                return null
            }
            val atyp = reply[3].toInt() and 0xff
            val relayAddr: InetAddress = when (atyp) {
                1 -> {
                    val b = ByteArray(4)
                    inp.readFully(b)
                    InetAddress.getByAddress(b)
                }
                4 -> {
                    val b = ByteArray(16)
                    inp.readFully(b)
                    InetAddress.getByAddress(b)
                }
                3 -> {
                    val n = inp.read()
                    if (n <= 0) { silentClose(c); return null }
                    val b = ByteArray(n)
                    inp.readFully(b)
                    InetAddress.getByName(String(b, Charsets.US_ASCII))
                }
                else -> { silentClose(c); return null }
            }
            val pb = ByteArray(2)
            inp.readFully(pb)
            val relayPort = ((pb[0].toInt() and 0xff) shl 8) or (pb[1].toInt() and 0xff)
            if (relayPort <= 0) { silentClose(c); return null }
            val relayHost = if (relayAddr.isAnyLocalAddress) InetAddress.getByName("127.0.0.1") else relayAddr

            val dest = target.address ?: InetAddress.getByName(target.hostString)
            val destBytes = dest.address
            val atypOut: Byte = if (destBytes.size == 4) 1 else 4
            val header = ByteArray(4 + destBytes.size + 2)
            header[3] = atypOut
            System.arraycopy(destBytes, 0, header, 4, destBytes.size)
            header[4 + destBytes.size] = ((target.port shr 8) and 0xff).toByte()
            header[5 + destBytes.size] = (target.port and 0xff).toByte()

            val sock = DatagramSocket()
            sock.soTimeout = UDP_IDLE_TIMEOUT_MS
            sock.connect(InetSocketAddress(relayHost, relayPort))
            Log.i(TAG, "UDP via local SOCKS5 127.0.0.1:$LOCAL_SOCKS_PORT relay=$relayHost:$relayPort")
            return UdpUpstream(sock, c, header)
        } catch (e: Exception) {
            Log.i(TAG, "Local SOCKS5 UDP proxy unavailable: ${e.message}")
            silentClose(control)
            return null
        }
    }

    private fun readU16(inp: InputStream): Int {
        val hi = inp.read()
        if (hi < 0) return -1
        val lo = inp.read()
        if (lo < 0) return -1
        return (hi shl 8) or lo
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

    private fun notificationText(): String {
        val base = "SOCKS5 running on 127.0.0.1:$PORT, UDP relay $UDP_RELAY_PORT"
        return if (pcConnected) "Connected to PC - $base" else base
    }

    private fun buildNotification(text: String): Notification {
        val pi = PendingIntent.getActivity(
            this, 0,
            Intent(this, MainActivity::class.java),
            PendingIntent.FLAG_IMMUTABLE
        )
        return Notification.Builder(this, CHANNEL_ID)
            .setContentTitle("PCTether")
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
            putExtra("pc_connected", pcConnected)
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
