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
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import java.io.InputStream
import java.io.OutputStream
import java.net.DatagramPacket
import java.net.DatagramSocket
import java.net.Inet4Address
import java.net.InetAddress
import java.net.InetSocketAddress
import java.net.NetworkInterface
import java.net.ServerSocket
import java.net.Socket
import java.net.SocketAddress
import java.net.SocketTimeoutException
import java.security.MessageDigest
import java.security.SecureRandom
import java.util.Collections
import java.util.concurrent.Executors
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicLong

class Socks5Service : LifecycleService() {

    companion object {
        private const val TAG = "Socks5Service"
        const val PORT = 1080
        const val UDP_RELAY_PORT = 1081
        // PC app keeps a heartbeat connection here while its tunnel is up so
        // the phone screen can show "Phone is connected with PC" (USB) or
        // "Phone is connected with PC via Wi-Fi" (Wi-Fi mode).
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
        private const val WIFI_USERNAME = "pctether"
        private const val MAX_LOGIN_FAILURES = 5
        private const val LOGIN_BLOCK_MS = 60_000L
        private const val TOKEN_LENGTH = 4
        private const val TOKEN_ALPHABET = "0123456789"

        const val ACTION_GET_STATS = "com.linkbridge.tether.GET_STATS"
    }

    private data class LoginRecord(var failures: Int = 0, var blockedUntil: Long = 0L)

    inner class LocalBinder : Binder() {
        fun getService(): Socks5Service = this@Socks5Service
    }

    private val binder = LocalBinder()

    @Volatile var isRunning = false
        private set

    @Volatile var pcConnected = false
        private set

    @Volatile var pcWifiConnected = false
        private set

    @Volatile var wifiMode = false
        private set

    @Volatile var wifiToken = ""
        private set

    private val secureRandom = SecureRandom()
    private val authLock = Any()
    private val loginRecords = HashMap<String, LoginRecord>()

    private val wifiLock = Any()
    private val wifiTcpServers = HashMap<String, ServerSocket>()
    private val wifiPcLinkServers = HashMap<String, ServerSocket>()
    private val wifiClients: MutableSet<Socket> =
        Collections.synchronizedSet(HashSet())
    private var wifiRefreshJob: Job? = null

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
    private val pcLinkWifiClients: MutableSet<Socket> =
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
                    launch { handlePcLink(client, requireAuth = false) }
                }
            } catch (e: Exception) {
                if (isRunning) {
                    Log.e(TAG, "PC link accept error: ${e.message}")
                }
            }
        }

        if (wifiMode) startWifiListeners()
    }

    // ── Wi-Fi mode API ─────────────────────────────────────────────────────

    fun setWifiMode(enabled: Boolean) {
        if (!isRunning) return
        if (wifiMode == enabled) return
        wifiMode = enabled
        if (enabled) {
            if (wifiToken.isEmpty()) wifiToken = generateWifiToken()
            Log.i(TAG, "Wi-Fi mode ON")
            startWifiListeners()
            updateNotification()
        } else {
            Log.i(TAG, "Wi-Fi mode OFF")
            stopWifiListeners()
            wifiToken = ""
            updateNotification()
        }
        broadcastStatus(if (isRunning) "running" else "stopped")
    }

    fun regenerateWifiToken() {
        if (!isRunning || !wifiMode) return
        val newToken = generateWifiToken()
        synchronized(wifiLock) { wifiToken = newToken }
        Log.i(TAG, "Wi-Fi token regenerated")
        broadcastStatus("running")
    }

    fun wifiAddresses(): List<String> = wifiIPv4Addresses()

    private fun generateWifiToken(): String {
        val sb = StringBuilder(TOKEN_LENGTH)
        repeat(TOKEN_LENGTH) {
            sb.append(TOKEN_ALPHABET[secureRandom.nextInt(TOKEN_ALPHABET.length)])
        }
        return sb.toString()
    }

    private fun wifiIPv4Addresses(): List<String> {
        val result = ArrayList<String>()
        try {
            val ifaces = NetworkInterface.getNetworkInterfaces() ?: return result
            for (iface in Collections.list(ifaces)) {
                try {
                    if (!iface.isUp || iface.isLoopback) continue
                    for (addr in Collections.list(iface.inetAddresses)) {
                        if (addr is Inet4Address && !addr.isLoopbackAddress && !addr.isLinkLocalAddress) {
                            if (!isWifiOrHotspotInterface(iface.name, addr)) continue
                            val host = addr.hostAddress
                            if (host != null && host !in result) result.add(host)
                        }
                    }
                } catch (_: Exception) {
                }
            }
        } catch (e: Exception) {
            Log.w(TAG, "Wi-Fi address lookup failed: ${e.message}")
        }
        return result
    }

    private fun isWifiOrHotspotInterface(name: String, addr: Inet4Address): Boolean {
        val n = name.lowercase()
        // Never expose the listener on cellular, VPN/TUN, USB-tether, loopback
        // or virtual bridge/ethernet interfaces.
        if (n == "lo" ||
            n.startsWith("ccmni") || n.startsWith("rmnet") || n.startsWith("tun") ||
            n.startsWith("ppp") || n.startsWith("vpn") || n.startsWith("usb") ||
            n.startsWith("rndis") || n.startsWith("dummy") || n.startsWith("sit") ||
            n.startsWith("ip6tnl") || n.startsWith("gre") || n.startsWith("erspan") ||
            n.startsWith("clat") || n.startsWith("v4-") || n.startsWith("p2p") ||
            n.startsWith("eth") || n.startsWith("enp") || n.startsWith("eno") ||
            n.startsWith("ens") || n.startsWith("bond") || n.startsWith("br")) {
            return false
        }
        if (n.startsWith("wlan") || n.startsWith("swlan") || n.startsWith("wifi") ||
            n.startsWith("ap") || n.startsWith("softap") || n.startsWith("hotspot")) {
            return true
        }
        // Vendor hotspot interfaces can have other names; accept any other
        // non-cellular/non-VPN interface that has a private IPv4 address.
        return addr.isSiteLocalAddress
    }

    private fun startWifiListeners() {
        stopWifiListeners()
        wifiRefreshJob = lifecycleScope.launch(ioDispatcher) {
            while (isActive && isRunning && wifiMode) {
                refreshWifiListeners()
                delay(3000)
            }
        }
    }

    private fun refreshWifiListeners() {
        if (!isRunning || !wifiMode) return
        val ips = wifiIPv4Addresses()
        synchronized(wifiLock) {
            if (!isRunning || !wifiMode) return
            // ── SOCKS5 servers ──
            val staleTcp = wifiTcpServers.keys.filter { it !in ips }
            for (ip in staleTcp) {
                silentClose(wifiTcpServers.remove(ip))
            }
            for (ip in ips) {
                if (!wifiTcpServers.containsKey(ip)) {
                    try {
                        val ss = ServerSocket()
                        ss.reuseAddress = true
                        ss.bind(InetSocketAddress(InetAddress.getByName(ip), PORT))
                        wifiTcpServers[ip] = ss
                        Log.i(TAG, "Wi-Fi SOCKS5 listening on $ip:$PORT (auth required)")
                        startWifiTcpAccept(ss)
                    } catch (e: Exception) {
                        Log.e(TAG, "Wi-Fi TCP listener $ip:$PORT failed: ${e.message}")
                    }
                }
            }
            // ── PC-link servers ──
            val stalePcLink = wifiPcLinkServers.keys.filter { it !in ips }
            for (ip in stalePcLink) {
                silentClose(wifiPcLinkServers.remove(ip))
            }
            for (ip in ips) {
                if (!wifiPcLinkServers.containsKey(ip)) {
                    try {
                        val ss = ServerSocket()
                        ss.reuseAddress = true
                        ss.bind(InetSocketAddress(InetAddress.getByName(ip), PC_LINK_PORT))
                        wifiPcLinkServers[ip] = ss
                        Log.i(TAG, "Wi-Fi PC-link listening on $ip:$PC_LINK_PORT")
                        startWifiPcLinkAccept(ss)
                    } catch (e: Exception) {
                        Log.e(TAG, "Wi-Fi PC-link listener $ip:$PC_LINK_PORT failed: ${e.message}")
                    }
                }
            }
        }
    }

    private fun startWifiPcLinkAccept(ss: ServerSocket) {
        lifecycleScope.launch(ioDispatcher) {
            try {
                while (isActive && isRunning && wifiMode && !ss.isClosed) {
                    val client = ss.accept()
                    if (!isActive || !isRunning || !wifiMode || ss.isClosed) {
                        silentClose(client)
                        break
                    }
                    launch { handlePcLink(client, requireAuth = true) }
                }
            } catch (e: Exception) {
                if (isRunning && wifiMode && !ss.isClosed) {
                    Log.e(TAG, "Wi-Fi PC-link accept error: ${e.message}")
                }
            }
        }
    }

    private fun startWifiTcpAccept(ss: ServerSocket) {
        lifecycleScope.launch(ioDispatcher) {
            try {
                while (isActive && isRunning && wifiMode && !ss.isClosed) {
                    val client = ss.accept()
                    if (!isActive || !isRunning || !wifiMode || ss.isClosed) {
                        silentClose(client)
                        break
                    }
                    wifiClients.add(client)
                    if (!isRunning || !wifiMode) {
                        wifiClients.remove(client)
                        silentClose(client)
                        break
                    }
                    launch {
                        try {
                            handleClient(client, requireAuth = true)
                        } finally {
                            wifiClients.remove(client)
                            silentClose(client)
                        }
                    }
                }
            } catch (e: Exception) {
                if (isRunning && wifiMode && !ss.isClosed) {
                    Log.e(TAG, "Wi-Fi SOCKS5 accept error: ${e.message}")
                }
            }
        }
    }

    private fun stopWifiListeners() {
        wifiRefreshJob?.cancel()
        wifiRefreshJob = null
        val tcp: List<ServerSocket>
        val pcLink: List<ServerSocket>
        synchronized(wifiLock) {
            tcp = wifiTcpServers.values.toList()
            wifiTcpServers.clear()
            pcLink = wifiPcLinkServers.values.toList()
            wifiPcLinkServers.clear()
        }
        for (ss in tcp) silentClose(ss)
        for (ss in pcLink) silentClose(ss)
        val clients = synchronized(wifiClients) { wifiClients.toList() }
        for (c in clients) silentClose(c)
        synchronized(wifiClients) { wifiClients.clear() }
        val wifiPcClients = synchronized(pcLinkWifiClients) { pcLinkWifiClients.toList() }
        for (c in wifiPcClients) silentClose(c)
    }

    private fun updateNotification() {
        if (!isRunning) return
        try {
            val nm = getSystemService(NotificationManager::class.java)
            nm.notify(NOTIF_ID, buildNotification(notificationText()))
        } catch (_: Exception) {
        }
    }

    // Keeps the "connected to PC" indicator in sync with the PC heartbeat
    // connection (adb forward tcp:1082, or token-authenticated over Wi-Fi).
    private suspend fun handlePcLink(client: Socket, requireAuth: Boolean) = withContext(ioDispatcher) {
        var added = false
        try {
            client.tcpNoDelay = true
            // The PC sends a heartbeat every 5 seconds. If none arrives for
            // 20 seconds the cable/PC is gone, so drop the stale link. A new
            // Wi-Fi link must authenticate within 5 seconds.
            client.soTimeout = if (requireAuth) 5_000 else 20_000
            val inp = client.getInputStream()
            if (requireAuth && !verifyWifiPcLinkAuth(inp, client)) return@withContext
            synchronized(pcLinkClients) {
                pcLinkClients.add(client)
                if (requireAuth) pcLinkWifiClients.add(client)
                added = true
            }
            syncPcLinkState()
            client.soTimeout = 20_000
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
            synchronized(pcLinkClients) {
                if (added) {
                    pcLinkClients.remove(client)
                    pcLinkWifiClients.remove(client)
                }
            }
            silentClose(client)
            syncPcLinkState()
        }
    }

    private fun verifyWifiPcLinkAuth(inp: InputStream, client: Socket): Boolean {
        val ip = client.inetAddress?.hostAddress ?: "unknown"
        if (isLoginBlocked(ip)) {
            Log.w(TAG, "Rejected blocked Wi-Fi PC-link from $ip")
            return false
        }
        val line = try {
            readPcLinkAuthLine(inp, 512)
        } catch (_: Exception) {
            null
        }
        val prefix = "AUTH "
        val token = wifiToken
        val ok = line != null && token.isNotEmpty() && line.startsWith(prefix) &&
            MessageDigest.isEqual(
                line.substring(prefix.length).toByteArray(Charsets.UTF_8),
                token.toByteArray(Charsets.UTF_8)
            )
        if (!ok) {
            recordLoginFailure(ip)
            Log.w(TAG, "Wi-Fi PC-link auth failed from $ip")
            return false
        }
        recordLoginSuccess(ip)
        return true
    }

    private fun readPcLinkAuthLine(inp: InputStream, maxLength: Int): String? {
        val line = StringBuilder()
        while (line.length <= maxLength) {
            val b = inp.read()
            if (b < 0) return null
            if (b == '\n'.code) return line.toString()
            if (b == '\r'.code) continue
            if (b < 0x20 || b == 0x7f) return null
            line.append(b.toChar())
        }
        return null
    }

    @Synchronized
    private fun syncPcLinkState() {
        val any: Boolean
        val wifi: Boolean
        synchronized(pcLinkClients) {
            any = pcLinkClients.isNotEmpty()
            wifi = pcLinkWifiClients.isNotEmpty()
        }
        if (pcConnected == any && pcWifiConnected == wifi) return
        pcConnected = any
        pcWifiConnected = wifi
        Log.i(TAG, when {
            !any -> "PC link disconnected"
            wifi -> "PC link connected (Wi-Fi)"
            else -> "PC link connected (USB)"
        })
        if (isRunning) {
            val nm = getSystemService(NotificationManager::class.java)
            nm.notify(NOTIF_ID, buildNotification(notificationText()))
            broadcastStatus("running")
        }
    }

    fun stopProxy() {
        isRunning = false
        stopWifiListeners()
        wifiMode = false
        wifiToken = ""
        try { serverSocket?.close() } catch (_: Exception) {}
        try { udpServerSocket?.close() } catch (_: Exception) {}
        try { pcLinkServerSocket?.close() } catch (_: Exception) {}
        val clients = synchronized(activeUdpClients) { activeUdpClients.toList() }
        for (c in clients) silentClose(c)
        activeUdpClients.clear()
        val pcClients = synchronized(pcLinkClients) { pcLinkClients.toList() }
        for (c in pcClients) silentClose(c)
        synchronized(pcLinkClients) {
            pcLinkClients.clear()
            pcLinkWifiClients.clear()
        }
        pcConnected = false
        pcWifiConnected = false
        acceptJob?.cancel()
        udpAcceptJob?.cancel()
        pcLinkJob?.cancel()
        stopForeground(STOP_FOREGROUND_REMOVE)
        stopSelf()
        broadcastStatus("stopped")
    }

    // ── Wi-Fi auth (RFC 1929) ──────────────────────────────────────────────

    private fun isLoginBlocked(ip: String): Boolean {
        synchronized(authLock) {
            val r = loginRecords[ip] ?: return false
            val now = System.currentTimeMillis()
            if (r.blockedUntil > now) return true
            if (r.blockedUntil != 0L && now >= r.blockedUntil) {
                loginRecords.remove(ip)
            }
        }
        return false
    }

    private fun recordLoginFailure(ip: String) {
        var blockedNow = false
        synchronized(authLock) {
            val now = System.currentTimeMillis()
            val r = loginRecords.getOrPut(ip) { LoginRecord() }
            r.failures++
            if (r.failures >= MAX_LOGIN_FAILURES) {
                r.blockedUntil = now + LOGIN_BLOCK_MS
                r.failures = 0
                blockedNow = true
            }
        }
        Log.w(TAG, "Wi-Fi login failed from $ip")
        if (blockedNow) {
            Log.w(TAG, "Wi-Fi login blocked from $ip for ${LOGIN_BLOCK_MS / 1000}s after $MAX_LOGIN_FAILURES failures")
        }
    }

    private fun recordLoginSuccess(ip: String) {
        synchronized(authLock) { loginRecords.remove(ip) }
    }

    private fun readAndVerifyWifiAuth(inp: InputStream, out: OutputStream, ip: String): Boolean {
        if (isLoginBlocked(ip)) {
            Log.w(TAG, "Rejected blocked Wi-Fi login from $ip")
            try {
                out.write(byteArrayOf(1, 1))
                out.flush()
            } catch (_: Exception) {}
            return false
        }
        val authVer = inp.read()
        val ulen = inp.read()
        if (authVer != 1 || ulen < 0) {
            recordLoginFailure(ip)
            try { out.write(byteArrayOf(1, 1)); out.flush() } catch (_: Exception) {}
            return false
        }
        val user = ByteArray(ulen)
        inp.readFully(user)
        val plen = inp.read()
        if (plen < 0) {
            recordLoginFailure(ip)
            try { out.write(byteArrayOf(1, 1)); out.flush() } catch (_: Exception) {}
            return false
        }
        val pass = ByteArray(plen)
        inp.readFully(pass)
        val token = wifiToken
        val userOk = MessageDigest.isEqual(user, WIFI_USERNAME.toByteArray(Charsets.UTF_8))
        val passOk = token.isNotEmpty() &&
            MessageDigest.isEqual(pass, token.toByteArray(Charsets.UTF_8))
        if (!userOk || !passOk) {
            recordLoginFailure(ip)
            try { out.write(byteArrayOf(1, 1)); out.flush() } catch (_: Exception) {}
            return false
        }
        recordLoginSuccess(ip)
        out.write(byteArrayOf(1, 0))
        out.flush()
        return true
    }

    // ── SOCKS5 handler ─────────────────────────────────────────────────────

    private suspend fun handleClient(client: Socket, requireAuth: Boolean = false) = withContext(ioDispatcher) {
        if (requireAuth && (!isRunning || !wifiMode)) return@withContext
        activeConnections.incrementAndGet()
        try {
            client.soTimeout = IDLE_TIMEOUT_MS.toInt()
            client.tcpNoDelay = true
            val inp = client.getInputStream()
            val out = client.getOutputStream()
            val remoteIp = client.inetAddress?.hostAddress ?: "unknown"

            // --- Greeting ---
            // +----+----------+----------+
            // | 5  | NMETHODS | METHODS  |
            val ver = inp.read()
            if (ver != 5) { Log.w(TAG, "Not SOCKS5 (ver=$ver)"); return@withContext }

            val nMethods = inp.read()
            val methods = ByteArray(nMethods)
            inp.readFully(methods)

            if (requireAuth) {
                // Wi-Fi mode: RFC 1929 username/password is mandatory.
                if (isLoginBlocked(remoteIp)) {
                    Log.w(TAG, "Rejected blocked Wi-Fi login from $remoteIp")
                    out.write(byteArrayOf(5, 0xFF.toByte()))
                    out.flush()
                    return@withContext
                }
                if (2.toByte() !in methods) {
                    Log.w(TAG, "Wi-Fi client $remoteIp did not offer username/password auth")
                    try {
                        out.write(byteArrayOf(5, 0xFF.toByte()))
                        out.flush()
                    } catch (_: Exception) {}
                    recordLoginFailure(remoteIp)
                    return@withContext
                }
                out.write(byteArrayOf(5, 2))
                out.flush()
                if (!readAndVerifyWifiAuth(inp, out, remoteIp)) return@withContext
            } else {
                // USB loopback: unchanged no-auth (0x00).
                if (0.toByte() !in methods) {
                    out.write(byteArrayOf(5, 0xFF.toByte()))   // no acceptable method
                    return@withContext
                }
                out.write(byteArrayOf(5, 0))   // chosen: NO AUTH
            }

            // --- Request ---
            // +----+-----+-------+------+----------+----------+
            // | 5  |  CMD| 0x00  | ATYP | DST.ADDR | DST.PORT |
            val reqVer   = inp.read()
            val cmd      = inp.read()
            val rsv      = inp.read()   // must be 0x00
            val atyp     = inp.read()

            // CONNECT is always supported; authenticated Wi-Fi clients may
            // also open a standard RFC1928 UDP ASSOCIATE relay.
            val udpAssociate = requireAuth && cmd == 3
            if (reqVer != 5 || (cmd != 1 && !udpAssociate)) {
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

            if (udpAssociate) {
                handleWifiUdpAssociate(client, inp, out)
                return@withContext
            }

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

    private data class SocksUdpRequest(
        val host: String,
        val port: Int,
        val payloadOffset: Int,
        val payloadLength: Int
    )

    // RFC1928 UDP ASSOCIATE for authenticated Wi-Fi clients. Keeps one
    // ephemeral UDP relay socket bound to the Wi-Fi IP for the lifetime of
    // the TCP control connection, and relays each destination through
    // openUdpUpstream() (local VPN app SOCKS5 UDP when present, else direct).
    private suspend fun handleWifiUdpAssociate(
        client: Socket,
        inp: InputStream,
        out: OutputStream
    ) = withContext(ioDispatcher) {
        val localAddr = client.localAddress
        val clientUdp = DatagramSocket(null)
        try {
            clientUdp.reuseAddress = true
            clientUdp.bind(InetSocketAddress(localAddr, 0))
        } catch (e: Exception) {
            Log.w(TAG, "UDP ASSOCIATE bind failed: ${e.message}")
            try { sendReply(out, 1) } catch (_: Exception) {}
            silentClose(clientUdp)
            return@withContext
        }

        try {
            sendUdpAssociateReply(out, localAddr, clientUdp.localPort)
        } catch (e: Exception) {
            Log.w(TAG, "UDP ASSOCIATE reply failed: ${e.message}")
            silentClose(clientUdp)
            return@withContext
        }
        Log.i(TAG, "UDP ASSOCIATE relay on ${localAddr.hostAddress}:${clientUdp.localPort} (auth)")
        clientUdp.soTimeout = 1000
        try { client.soTimeout = 0 } catch (_: Exception) {}

        val upstreams = HashMap<String, UdpUpstream>()
        val sendLock = Any()
        val closed = AtomicBoolean(false)
        val clientIp = client.inetAddress
        var clientAddr: SocketAddress? = null

        val controlJob = lifecycleScope.launch(ioDispatcher) {
            try {
                val buf = ByteArray(64)
                while (isActive && inp.read(buf) >= 0) {
                    // Keep the association open until the client closes it.
                }
            } catch (_: Exception) {
            } finally {
                closed.set(true)
                silentClose(clientUdp)
            }
        }

        try {
            val buf = ByteArray(65535)
            while (isActive && isRunning && wifiMode && !closed.get()) {
                val pkt = DatagramPacket(buf, buf.size)
                try {
                    clientUdp.receive(pkt)
                } catch (_: SocketTimeoutException) {
                    continue
                } catch (_: Exception) {
                    break
                }
                val from = pkt.socketAddress ?: continue
                // RFC 1928: only relay datagrams from the authenticated TCP
                // client's own IP; ignore other LAN devices on the same network.
                if (from !is InetSocketAddress || from.address != clientIp) continue
                if (clientAddr == null) {
                    clientAddr = from
                } else if (clientAddr != from) {
                    continue
                }
                val parsed = parseSocksUdpRequest(pkt.data, pkt.offset, pkt.length) ?: continue
                val targetAddr = try {
                    InetSocketAddress(InetAddress.getByName(parsed.host), parsed.port)
                } catch (_: Exception) {
                    continue
                }
                val key = "${parsed.host}:${parsed.port}"
                var created = false
                var upstream: UdpUpstream? = null
                try {
                    synchronized(upstreams) {
                        upstream = upstreams[key]
                        if (upstream == null) {
                            val opened = openUdpUpstream(targetAddr)
                            upstreams[key] = opened
                            upstream = opened
                            created = true
                        }
                    }
                } catch (e: Exception) {
                    Log.w(TAG, "UDP ASSOCIATE upstream $key failed: ${e.message}")
                    continue
                }
                val up = upstream ?: continue
                if (created) {
                    startUdpReplyReader(up, targetAddr, clientUdp, from, sendLock, closed, upstreams, key)
                }
                bytesSent.addAndGet(parsed.payloadLength.toLong())
                val payload = pkt.data.copyOfRange(
                    parsed.payloadOffset,
                    parsed.payloadOffset + parsed.payloadLength
                )
                try {
                    up.send(payload, payload.size)
                } catch (_: Exception) {
                }
            }
        } finally {
            closed.set(true)
            controlJob.cancel()
            silentClose(client)
            val toClose = synchronized(upstreams) {
                val list = upstreams.values.toList()
                upstreams.clear()
                list
            }
            for (u in toClose) u.close()
            silentClose(clientUdp)
            Log.i(TAG, "UDP ASSOCIATE closed ${localAddr.hostAddress}")
        }
    }

    private fun startUdpReplyReader(
        up: UdpUpstream,
        target: InetSocketAddress,
        clientUdp: DatagramSocket,
        clientAddr: SocketAddress,
        sendLock: Any,
        closed: AtomicBoolean,
        upstreams: HashMap<String, UdpUpstream>,
        key: String
    ) {
        lifecycleScope.launch(ioDispatcher) {
            val buf = ByteArray(65535)
            try {
                while (isActive && isRunning && wifiMode && !closed.get()) {
                    val pkt = DatagramPacket(buf, buf.size)
                    try {
                        up.socket.receive(pkt)
                    } catch (_: SocketTimeoutException) {
                        break
                    } catch (_: Exception) {
                        break
                    }
                    var off = pkt.offset
                    var len = pkt.length
                    if (up.isSocks) {
                        val stripped = stripLocalSocksUdpHeader(pkt.data, off, len) ?: continue
                        off = stripped.first
                        len = stripped.second
                    }
                    if (len <= 0) continue
                    val reply = encodeSocksUdpReply(target, pkt.data, off, len)
                    synchronized(sendLock) {
                        if (!closed.get()) {
                            try {
                                clientUdp.send(DatagramPacket(reply, reply.size, clientAddr))
                            } catch (_: Exception) {
                            }
                        }
                    }
                    bytesReceived.addAndGet(len.toLong())
                }
            } finally {
                up.close()
                synchronized(upstreams) {
                    if (upstreams[key] === up) upstreams.remove(key)
                }
            }
        }
    }

    private fun parseSocksUdpRequest(data: ByteArray, offset: Int, length: Int): SocksUdpRequest? {
        if (length < 4) return null
        if ((data[offset + 2].toInt() and 0xff) != 0) return null // FRAG must be 0
        val atyp = data[offset + 3].toInt() and 0xff
        val end = offset + length
        var pos = offset + 4
        val host: String
        when (atyp) {
            1 -> {
                if (end - pos < 4) return null
                host = try {
                    InetAddress.getByAddress(data.copyOfRange(pos, pos + 4)).hostAddress ?: return null
                } catch (_: Exception) {
                    return null
                }
                pos += 4
            }
            4 -> {
                if (end - pos < 16) return null
                host = try {
                    InetAddress.getByAddress(data.copyOfRange(pos, pos + 16)).hostAddress ?: return null
                } catch (_: Exception) {
                    return null
                }
                pos += 16
            }
            3 -> {
                if (end - pos < 1) return null
                val n = data[pos].toInt() and 0xff
                pos++
                if (n <= 0 || end - pos < n) return null
                host = String(data, pos, n, Charsets.US_ASCII)
                pos += n
            }
            else -> return null
        }
        if (end - pos < 2) return null
        val port = ((data[pos].toInt() and 0xff) shl 8) or (data[pos + 1].toInt() and 0xff)
        pos += 2
        if (port <= 0) return null
        val payloadLength = end - pos
        if (payloadLength <= 0) return null
        return SocksUdpRequest(host, port, pos, payloadLength)
    }

    private fun encodeSocksUdpReply(
        target: InetSocketAddress,
        payload: ByteArray,
        payloadOffset: Int,
        payloadLength: Int
    ): ByteArray {
        val addrBytes = target.address.address
        val atyp: Byte = if (addrBytes.size == 4) 1 else 4
        val headerLen = 4 + addrBytes.size + 2
        val reply = ByteArray(headerLen + payloadLength)
        reply[3] = atyp
        System.arraycopy(addrBytes, 0, reply, 4, addrBytes.size)
        reply[4 + addrBytes.size] = ((target.port shr 8) and 0xff).toByte()
        reply[5 + addrBytes.size] = (target.port and 0xff).toByte()
        System.arraycopy(payload, payloadOffset, reply, headerLen, payloadLength)
        return reply
    }

    private fun stripLocalSocksUdpHeader(data: ByteArray, offset: Int, length: Int): Pair<Int, Int>? {
        if (length < 10) return null
        if ((data[offset + 2].toInt() and 0xff) != 0) return null
        val atyp = data[offset + 3].toInt() and 0xff
        val headerLen = when (atyp) {
            1 -> 4 + 4 + 2
            4 -> 4 + 16 + 2
            3 -> {
                if (length < 5) return null
                4 + 1 + (data[offset + 4].toInt() and 0xff) + 2
            }
            else -> return null
        }
        if (length <= headerLen) return null
        return Pair(offset + headerLen, length - headerLen)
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
                        val stripped = stripLocalSocksUdpHeader(pkt.data, off, len) ?: continue
                        off = stripped.first
                        len = stripped.second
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

    private fun sendUdpAssociateReply(out: OutputStream, addr: InetAddress, port: Int) {
        val addrBytes = addr.address
        val atyp: Byte = if (addrBytes.size == 4) 1 else 4
        val reply = ByteArray(4 + addrBytes.size + 2)
        reply[0] = 5
        reply[1] = 0
        reply[2] = 0
        reply[3] = atyp
        System.arraycopy(addrBytes, 0, reply, 4, addrBytes.size)
        reply[4 + addrBytes.size] = ((port shr 8) and 0xff).toByte()
        reply[5 + addrBytes.size] = (port and 0xff).toByte()
        out.write(reply)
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
        ).apply { description = "USB/Wi-Fi tether proxy" }
        getSystemService(NotificationManager::class.java).createNotificationChannel(ch)
    }

    private fun notificationText(): String {
        if (pcWifiConnected) {
            return "Phone is connected with PC via Wi-Fi"
        }
        if (wifiMode) {
            return if (pcConnected) {
                "Wi-Fi mode is ON - Connected to PC"
            } else {
                "Wi-Fi mode is ON - use only on trusted networks"
            }
        }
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
            putExtra("pc_wifi", pcWifiConnected)
            putExtra("wifi_mode", wifiMode)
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
