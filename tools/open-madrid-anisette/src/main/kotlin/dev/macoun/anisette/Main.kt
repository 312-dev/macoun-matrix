// open-madrid-anisette: a macoun anisette provider (docs/provider-contract.md) whose
// Mac-flavor anisette comes from Open Madrid's clean-room ClearADI, not from AOSKit.
//
// It serves GET /health (no auth) and GET /anisette (bearer token) over HTTPS with a
// self-signed certificate that the bridge pins by fingerprint. It does not serve
// /validation-data: NAC still comes from macoun-relay.
//
// The machine is provisioned with Apple once (two GSA round trips) and the result is kept
// in the state directory; later requests derive a fresh one-time password locally.
// Header values are never logged, only names and lengths.
package dev.macoun.anisette

import com.sun.net.httpserver.HttpExchange
import com.sun.net.httpserver.HttpsConfigurator
import com.sun.net.httpserver.HttpsServer
import dev.fenn.imessage.ids.AppleTrust
import dev.fenn.imessage.ids.IdsHttp
import dev.fenn.imessage.ids.IdsHttpResponse
import dev.fenn.imessage.registration.ClearAdiLoginInfo
import dev.fenn.imessage.registration.ClearAdiStateStore
import dev.fenn.imessage.registration.ClearAnisetteProvider
import java.io.ByteArrayInputStream
import java.io.File
import java.net.InetSocketAddress
import java.net.URI
import java.net.http.HttpClient
import java.net.http.HttpRequest
import java.net.http.HttpResponse
import java.nio.file.Files
import java.nio.file.attribute.PosixFilePermissions
import java.security.KeyFactory
import java.security.KeyStore
import java.security.MessageDigest
import java.security.SecureRandom
import java.security.cert.CertificateFactory
import java.security.cert.X509Certificate
import java.security.spec.PKCS8EncodedKeySpec
import java.time.Duration
import java.time.Instant
import java.util.Base64
import java.util.concurrent.Executors
import javax.net.ssl.KeyManagerFactory
import javax.net.ssl.SSLContext
import kotlinx.coroutines.runBlocking
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

private fun log(msg: String) = System.err.println("${Instant.now()} $msg")

private fun env(name: String): String? = System.getenv(name)?.trim()?.takeIf { it.isNotEmpty() }

private fun run(vararg cmd: String): String? = try {
    val p = ProcessBuilder(*cmd).redirectErrorStream(true).start()
    val out = p.inputStream.bufferedReader().readText().trim()
    if (p.waitFor() == 0) out else null
} catch (_: Exception) {
    null
}

/** Write [bytes] readable by the owner only. */
private fun writePrivate(file: File, bytes: ByteArray) {
    val tmp = File(file.parentFile, file.name + ".tmp")
    tmp.writeBytes(bytes)
    Files.setPosixFilePermissions(tmp.toPath(), PosixFilePermissions.fromString("rw-------"))
    Files.move(tmp.toPath(), file.toPath(), java.nio.file.StandardCopyOption.REPLACE_EXISTING,
        java.nio.file.StandardCopyOption.ATOMIC_MOVE)
}

/** The device this anisette claims to be. Must describe the same Mac as the bridge's hardware key. */
private data class Device(val product: String, val osVersion: String, val osBuild: String, val serial: String?) {
    /** akd's own form. GSA has answered 503 to `macOS;` since about 2026-11-20. */
    fun clientInfo(item: String) = "<$product> <Mac OS X;$osVersion;$osBuild> <$item>"

    companion object {
        /** OMA_PRODUCT / OMA_OS_VERSION / OMA_OS_BUILD, defaulting to this Mac's own values. */
        fun fromEnv(): Device {
            val product = env("OMA_PRODUCT") ?: run("sysctl", "-n", "hw.model")
            val version = env("OMA_OS_VERSION") ?: run("sw_vers", "-productVersion")
            val build = env("OMA_OS_BUILD") ?: run("sw_vers", "-buildVersion")
            require(product != null && version != null && build != null) {
                "set OMA_PRODUCT, OMA_OS_VERSION and OMA_OS_BUILD (no macOS defaults on this host)"
            }
            return Device(product, version, build, env("OMA_SERIAL"))
        }
    }
}

/** java.net.http transport for the three GSA calls. Trusts the system store plus Apple's roots. */
private class JdkHttp : IdsHttp {
    private val client = HttpClient.newBuilder()
        .sslContext(SSLContext.getInstance("TLS").apply {
            init(null, arrayOf(AppleTrust.platformTrustManager()), null)
        })
        .followRedirects(HttpClient.Redirect.NEVER)
        .connectTimeout(Duration.ofSeconds(20))
        .build()

    private fun request(url: String, headers: Map<String, String>) =
        HttpRequest.newBuilder(URI(url)).timeout(Duration.ofSeconds(60)).apply {
            headers.forEach { (k, v) -> setHeader(k, v) }
        }

    private fun send(req: HttpRequest): IdsHttpResponse {
        val resp = client.send(req, HttpResponse.BodyHandlers.ofByteArray())
        val h = resp.headers().map().entries.associate { (k, v) -> k.lowercase() to v.joinToString(", ") }
        return IdsHttpResponse(resp.statusCode(), h, resp.body())
    }

    override suspend fun get(url: String, headers: Map<String, String>) = send(request(url, headers).GET().build())

    override suspend fun put(url: String, headers: Map<String, String>, body: ByteArray, contentType: String) =
        send(request(url, headers).apply { if (contentType.isNotEmpty()) setHeader("Content-Type", contentType) }
            .PUT(HttpRequest.BodyPublishers.ofByteArray(body)).build())

    override suspend fun post(url: String, headers: Map<String, String>, body: ByteArray, contentType: String) =
        send(request(url, headers).apply { if (contentType.isNotEmpty()) setHeader("Content-Type", contentType) }
            .POST(HttpRequest.BodyPublishers.ofByteArray(body)).build())
}

private class FileStateStore(private val file: File) : ClearAdiStateStore {
    override fun save(json: String) = writePrivate(file, json.toByteArray())
    override fun load(): String? = file.takeIf { it.exists() }?.readText()
}

private class Anisette(stateDir: File, private val device: Device) {
    private val rng = SecureRandom()

    /** 16 random bytes fixed for the life of the state: X-Mme-Device-Id and X-Apple-I-MD-LU derive from it. */
    private val keychainId: ByteArray = File(stateDir, "keychain-id").let { f ->
        if (f.exists()) Base64.getDecoder().decode(f.readText().trim())
        else ByteArray(16).also(rng::nextBytes).also { writePrivate(f, Base64.getEncoder().encode(it)) }
    }

    private val provider = ClearAnisetteProvider(
        http = JdkHttp(),
        stateStore = FileStateStore(File(stateDir, "provisioned.json")),
        loginInfo = ClearAdiLoginInfo(
            akdUserAgent = "akd/1.0 CFNetwork/1494.0.7 Darwin/23.4.0",
            mmeClientInfo = device.clientInfo("com.apple.AuthKit/1 (com.apple.akd/1.0)"),
            hardwareHeaders = device.serial?.let { mapOf("X-Apple-I-SRL-NO" to it) } ?: emptyMap(),
        ),
        rng = { n -> ByteArray(n).also(rng::nextBytes) },
        keychainIdentifier = keychainId,
    )

    @Volatile var provisioned = false
        private set
    @Volatile var lastError: String? = null
        private set

    @Synchronized
    fun headers(): Map<String, String> = try {
        val state = runBlocking { provider.ensureProvisioned() }
        provisioned = true
        val out = LinkedHashMap(provider.anisetteValues(state, System.currentTimeMillis()))
        out["X-Apple-I-MD-LU"] = MessageDigest.getInstance("SHA-256").digest(keychainId)
            .joinToString("") { "%02x".format(it) }
        device.serial?.let { out["X-Apple-SRL-NO"] = it }
        lastError = null
        out
    } catch (e: Exception) {
        lastError = "${e.javaClass.simpleName}: ${e.message}"
        throw e
    }
}

/** HTTPS context from PEM files: an X.509 certificate and a PKCS#8 EC or RSA private key. */
private fun sslContext(certFile: File, keyFile: File): Pair<SSLContext, X509Certificate> {
    val cert = CertificateFactory.getInstance("X.509")
        .generateCertificate(ByteArrayInputStream(certFile.readBytes())) as X509Certificate
    val pem = keyFile.readText()
    require("BEGIN PRIVATE KEY" in pem) { "$keyFile must be an unencrypted PKCS#8 key (BEGIN PRIVATE KEY)" }
    val der = Base64.getMimeDecoder().decode(pem.substringAfter("-----BEGIN PRIVATE KEY-----").substringBefore("-----END"))
    val key = listOf("EC", "RSA").firstNotNullOfOrNull { alg ->
        runCatching { KeyFactory.getInstance(alg).generatePrivate(PKCS8EncodedKeySpec(der)) }.getOrNull()
    } ?: error("$keyFile is neither an EC nor an RSA key")
    val pass = CharArray(0)
    val ks = KeyStore.getInstance("PKCS12").apply { load(null, null); setKeyEntry("tls", key, pass, arrayOf(cert)) }
    val kmf = KeyManagerFactory.getInstance(KeyManagerFactory.getDefaultAlgorithm()).apply { init(ks, pass) }
    return SSLContext.getInstance("TLS").apply { init(kmf.keyManagers, null, null) } to cert
}

private fun HttpExchange.reply(status: Int, contentType: String, body: ByteArray) {
    responseHeaders.set("Content-Type", contentType)
    sendResponseHeaders(status, if (body.isEmpty()) -1 else body.size.toLong())
    if (body.isNotEmpty()) responseBody.use { it.write(body) } else close()
}

private fun constantTimeEquals(a: String, b: String) =
    MessageDigest.isEqual(a.toByteArray(), b.toByteArray())

fun main() {
    val stateDir = File(env("OMA_STATE_DIR") ?: error("set OMA_STATE_DIR")).apply { mkdirs() }
    val listen = env("OMA_LISTEN") ?: "127.0.0.1:5002"
    val certFile = File(env("OMA_CERT") ?: File(stateDir, "cert.pem").path)
    val keyFile = File(env("OMA_KEY") ?: File(stateDir, "key.pem").path)

    val tokenFile = File(stateDir, "token")
    if (!tokenFile.exists()) {
        val t = ByteArray(32).also(SecureRandom()::nextBytes).joinToString("") { "%02x".format(it) }
        writePrivate(tokenFile, t.toByteArray())
        log("created a new bearer token in $tokenFile")
    }
    val token = tokenFile.readText().trim()

    val device = Device.fromEnv()
    val anisette = Anisette(stateDir, device)
    val (ssl, cert) = sslContext(certFile, keyFile)
    val fp = MessageDigest.getInstance("SHA-256").digest(cert.encoded).joinToString("") { "%02x".format(it) }

    val host = listen.substringBeforeLast(':')
    val port = listen.substringAfterLast(':').toInt()
    val server = HttpsServer.create(InetSocketAddress(host, port), 16)
    server.httpsConfigurator = HttpsConfigurator(ssl)
    server.executor = Executors.newFixedThreadPool(4)

    server.createContext("/health") { ex ->
        val ok = anisette.lastError == null
        val body = buildJsonObject {
            put("ok", ok)
            put("provider", "open-madrid-clearadi")
            put("anisette", buildJsonObject {
                put("provisioned", anisette.provisioned)
                anisette.lastError?.let { put("error", it) }
            })
        }.toString().toByteArray()
        ex.reply(if (ok) 200 else 503, "application/json", body)
    }

    server.createContext("/anisette") { ex ->
        val auth = ex.requestHeaders.getFirst("Authorization").orEmpty()
        if (ex.requestMethod != "GET") return@createContext ex.reply(405, "text/plain", "GET only\n".toByteArray())
        if (!constantTimeEquals(auth, "Bearer $token")) {
            log("401 for /anisette from ${ex.remoteAddress.address.hostAddress}")
            return@createContext ex.reply(401, "text/plain", "unauthorized\n".toByteArray())
        }
        val start = System.nanoTime()
        try {
            val h = anisette.headers()
            val body = buildJsonObject { h.forEach { (k, v) -> put(k, JsonPrimitive(v)) } }.toString().toByteArray()
            ex.reply(200, "application/json", body)
            log("served ${h.size} anisette headers in ${(System.nanoTime() - start) / 1_000_000} ms to " +
                "${ex.remoteAddress.address.hostAddress}: " + h.entries.joinToString(", ") { "${it.key}(${it.value.length})" })
        } catch (e: Exception) {
            log("anisette failed: ${anisette.lastError}")
            ex.reply(502, "text/plain", "anisette failed: ${anisette.lastError}\n".toByteArray())
        }
    }

    server.createContext("/") { ex -> ex.reply(404, "text/plain", "not found\n".toByteArray()) }

    server.start()
    log("open-madrid-anisette listening on https://$listen as ${device.clientInfo("...")}; " +
        "certificate sha256 $fp; state in $stateDir")
}
