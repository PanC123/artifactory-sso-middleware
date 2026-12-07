# 安全须知 / Security Guide

**中文** | [English](#english)

---

## 中文

### 版本库内容

所有配置模板中的密钥、密码、服务器 IP 均为占位符或示例值。真实凭据只在部署环境的受控配置文件中，不进版本库。私钥、证书绝不入库。

### 部署前必须处理

1. **CAS TLS 校验**：`cas_tls_verify=false` 仅用于测试。生产必须改为 `true` 并配置 `cas_ca_file`，否则攻击者可伪造验票结果冒充任意用户。
2. **密钥权限**：HMAC 密钥与 SAML 签名私钥权限设为 `600`。HMAC 密钥用 `openssl rand -hex 32 > /etc/sso-middleware/hmac.key` 生成（代码 TrimSpace 后要求 ≥32 字节）。
3. **运行用户**：中台默认以 root 运行，建议改专用用户，只授权其读取所需密钥文件。
4. **OAuth Secret / SAML 证书**：使用高熵随机值，不要沿用模板示例值。更换时同步更新 Artifactory 侧配置。
5. **多节点密钥一致**：LB 多节点必须分发同一把 HMAC 密钥（SAML 还需同一对签名密钥），否则验签与状态解码失败。

### 各方案特有风险

- **Realm**：依赖前端注入与自定义插件，Artifactory 升级可能破坏补丁；HMAC nonce 去重必须生效。
- **OAuth**：`id_token` 不验签，安全性依赖中台到 Artifactory 的可信通道；redirect_uri 必须精确校验防路径穿越；state 需防覆盖。
- **SAML**：签名必须用 exclusive c14n（否则 OpenSAML 验签 digest 不一致）；必须验 Assertion 级签名；需校验 AuthnRequest 的 Issuer 与 ACS 防签名断言外带；自动提交表单字段需 HTML 转义。

### 已做的安全加固

- SP 请求校验（Issuer + ACS 白名单）
- 自包含 HMAC 签名令牌（常量时间比较、过期、防篡改）
- 限流基于 nginx 覆盖的 `X-Real-IP`，不信任客户端可控的 XFF
- 日志脱敏（控制字符清理、限长、敏感字段指纹化）
- 开放重定向防护（302 目标限定本域）
- XML 解析限长、不展开外部实体
- DEBUG 错误页信息仅在内网排障时开放，生产务必用 INFO

---

<a name="english"></a>

## English

### Repository contents

All credentials, passwords, and IPs in templates are placeholders. Real secrets live only in controlled deployment configs. Private keys and certificates are never committed.

### Before production

1. **CAS TLS verification**: `cas_tls_verify=false` is for testing only. Set `true` and configure `cas_ca_file` in production, or attackers can forge ticket validation responses.
2. **Key permissions**: set HMAC key and SAML signing key to `600`. Generate with `openssl rand -hex 32`.
3. **Run as non-root**: the middleware defaults to root; use a dedicated user with access only to required keys.
4. **Secrets and certificates**: use high-entropy values; never reuse template samples. Update Artifactory config when rotating.
5. **Multi-node key consistency**: all nodes must share the same HMAC key (and signing keypair for SAML).

### Scheme-specific risks

- **Realm**: requires frontend patching and a custom plugin; upgrades may break it. HMAC nonce dedup must be effective.
- **OAuth**: `id_token` is not verified — security relies on a trusted middleware-to-Artifactory channel. Strict redirect_uri validation required.
- **SAML**: use exclusive c14n (OpenSAML digest mismatch otherwise); verify Assertion-level signatures; validate AuthnRequest Issuer and ACS; HTML-escape auto-post form fields.

### Hardening implemented

- SP request validation (Issuer + ACS allowlist)
- Self-contained HMAC tokens (constant-time compare, expiry, tamper-proof)
- Rate limiting based on nginx-set `X-Real-IP`
- Log sanitization (control chars, length cap, field fingerprinting)
- Open-redirect protection (302 target restricted to same origin)
- XML parsing limits, no external entity expansion
- DEBUG error-page diagnostics are for internal troubleshooting only — use INFO in production
