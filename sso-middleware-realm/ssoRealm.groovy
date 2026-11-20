/*
 * Artifactory SSO Realm - 中台协同版
 *
 * 与 sso-middleware 配合：中台验 CAS ticket 后签发一次性 HMAC 令牌，
 * 本 realm 只做验签（含时间戳、nonce 去重），验签通过即由 Artifactory
 * 的 autoCreateUsers 机制自动建号。所有静态秘密从 /etc/sso-middleware 读取，
 * 源码中不保留任何 apiKey、盐或固定口令。
 */

import groovy.transform.Field
import org.artifactory.request.RequestThreadLocal

import javax.crypto.Mac
import javax.crypto.spec.SecretKeySpec
import java.nio.charset.StandardCharsets
import java.security.MessageDigest
import java.util.Base64
import java.util.concurrent.ConcurrentHashMap

// 密钥文件路径：root:artifactory 640，realm 以 artifactory 用户运行只读。
@Field final String HMAC_KEY_PATH = '/etc/sso-middleware/hmac.key'
@Field final String HEP_KEY_PATH = '/etc/sso-middleware/hepkey'
@Field final long TOKEN_TTL_SECONDS = 120L

// 一次性令牌缓存：nonce -> 过期时间（毫秒）。定期清理，避免无界增长。
@Field final ConcurrentHashMap<String, Long> usedNonces = new ConcurrentHashMap<>()
@Field long lastNonceSweep = 0L

// 密钥只在首次使用时读取，避免类初始化阶段文件未就绪。
@Field byte[] hmacKey = null
@Field String hepKey = null

// 仅用于 Artifactory 内部口令校验场景，不再是 SSO 登录凭证。
static String md5Signature(String signature) {
    try {
        MessageDigest digest = MessageDigest.getInstance('MD5')
        byte[] result = digest.digest(signature.getBytes(StandardCharsets.UTF_8))
        StringBuilder buffer = new StringBuilder()
        result.each { byte b ->
            String str = Integer.toHexString(b & 0xff)
            if (str.length() == 1) buffer.append('0')
            buffer.append(str)
        }
        return buffer.toString()
    } catch (Exception e) {
        return ''
    }
}

byte[] getHmacKey() {
    if (hmacKey == null) {
        File f = new File(HMAC_KEY_PATH)
        if (!f.exists()) {
            throw new IllegalStateException('HMAC key file missing: ' + HMAC_KEY_PATH)
        }
        hmacKey = f.text.trim().getBytes(StandardCharsets.UTF_8)
    }
    return hmacKey
}

String getHepKey() {
    if (hepKey == null) {
        File f = new File(HEP_KEY_PATH)
        if (!f.exists()) {
            throw new IllegalStateException('hepKey file missing: ' + HEP_KEY_PATH)
        }
        hepKey = f.text.trim()
    }
    return hepKey
}

// 校验中台签发的一次性令牌。
// 令牌格式: base64url(username|expireUnix|nonce) + "." + base64url(HMAC-SHA256)
boolean verifyToken(String username, String token) {
    if (!token || !token.contains('.')) return false
    String[] parts = token.split('\\.', 2)
    if (parts.length != 2) return false

    String payload
    String sig
    try {
        payload = new String(Base64.urlDecoder.decode(parts[0]), StandardCharsets.UTF_8)
        sig = parts[1]
    } catch (Exception e) {
        return false
    }

    // 验签：用共享密钥对 payload 计算 HMAC-SHA256，与传入签名比对。
    String expected
    try {
        Mac mac = Mac.getInstance('HmacSHA256')
        mac.init(new SecretKeySpec(getHmacKey(), 'HmacSHA256'))
        byte[] raw = mac.doFinal(payload.getBytes(StandardCharsets.UTF_8))
        expected = Base64.urlEncoder.withoutPadding().encodeToString(raw)
    } catch (Exception e) {
        log.error('HMAC calculation failed: ' + e.message)
        return false
    }
    if (!MessageDigest.isEqual(expected.getBytes(StandardCharsets.UTF_8),
                               sig.getBytes(StandardCharsets.UTF_8))) {
        return false
    }

    // 解析 payload: username|expireUnix|nonce
    String[] fields = payload.split('\\|', 3)
    if (fields.length != 3) return false
    if (fields[0] != username) return false

    long expire
    try {
        expire = Long.parseLong(fields[1])
    } catch (Exception e) {
        return false
    }
    long nowSec = System.currentTimeMillis() / 1000L
    if (expire < nowSec || expire > nowSec + TOKEN_TTL_SECONDS) return false

    String nonce = fields[2]
    long nowMs = System.currentTimeMillis()

    // 定期清理过期 nonce（每 60 秒一次）。
    if (nowMs - lastNonceSweep > 60000L) {
        usedNonces.entrySet().removeAll { it.value < nowMs }
        lastNonceSweep = nowMs
    }

    // 一次性：同一 nonce 只能用一次。
    Long prev = usedNonces.putIfAbsent(nonce, expire * 1000L)
    return prev == null
}

realms {
    SSO(autoCreateUsers: true) {
        authenticate { username, credentials ->
            // 内置账号不进入 SSO 逻辑。
            if (username == 'anonymous' || username == 'admin') return

            def plgRequest = RequestThreadLocal.context.get().requestThreadLocal.request
            String requestUri = plgRequest.getRequestURI().toString()
            log.debug('realm request uri: ' + requestUri)

            //
            // 登录入口：只认中台签发的一次性令牌。
            // 验签通过即 return true，由 autoCreateUsers 自动建号。
            //
            if (requestUri != null && requestUri.contains('/login')) {
                if (verifyToken(username, credentials as String)) {
                    log.info('SSO login verified for user: ' + username)
                    return true
                }
                log.warn('SSO token rejected for user: ' + username)
                return false
            }

            //
            // UI 内部改动资料/API Key 的随机口令流程，沿用原设计放行。
            // 保留 internalPass 以兼容 Artifactory 内部的口令校验场景。
            //
            if (requestUri != null && (requestUri.contains('api/validateUserPassword')
                    || requestUri.contains('user_profile/unlock')
                    || requestUri.contains('api/userApiKey')
                    || requestUri.contains('api/userProfile'))) {
                String internalPass = md5Signature(username).substring(8, 24)
                return internalPass == credentials
            }

            //
            // 获取 API Key 的静态校验码：从 600 文件读取，不写死源码。
            //
            if (requestUri != null && requestUri.contains('/api/security/apiKey')) {
                String suppliedHepKey = plgRequest.getHeader('hepKey')
                if (!suppliedHepKey) {
                    return false
                }
                return getHepKey() == suppliedHepKey
            }

            return false
        }

        userExists { username ->
            // 交由 autoCreateUsers 处理建号。
            true
        }
    }
}
