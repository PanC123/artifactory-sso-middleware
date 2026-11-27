# 安全须知

## 版本库内容

本仓库所有配置模板中的密钥、密码、服务器 IP 均为占位符或示例值。提交前已做脱敏扫描。真实凭据只在部署环境的受控配置文件中，不进版本库。

## 部署前必须处理

1. **CAS TLS 校验**：`cas_tls_verify=false` 仅用于测试。生产必须改为 `true` 并配置 `cas_ca_file`（指向 CAS 证书的 CA），否则中台不校验 CAS 证书，攻击者可伪造验票结果冒充任意用户。
2. **密钥权限**：HMAC 密钥和 SAML 签名私钥权限设为 `600`，仅服务运行用户可读。私钥泄露等于 SSO 体系被攻破。HMAC 密钥用 `openssl rand -hex 32 > /etc/sso-middleware/hmac.key` 生成（代码读取时 TrimSpace 后要求 ≥32 字节，hex 输出 64 字节无空白，符合）；各方案部署手册均有完整步骤。
3. **运行用户**：中台当前以 root 运行，建议改专用用户，并只授权其读取所需密钥文件。
4. **OAuth Secret / SAML 证书**：使用高熵随机值，不要沿用模板里的示例值。更换 OAuth secret 时同步更新 Artifactory Provider 配置；更换 SAML 证书时同步更新 Artifactory SAML SSO 配置和 metadata。
5. **多节点密钥一致**：负载均衡多节点部署时，所有节点必须分发同一把 HMAC 密钥（SAML 方案还需同一对签名密钥），否则验签和状态解码失败。

## 各方案特有风险

- **Realm 方案**：依赖前端注入和自定义插件，Artifactory 升级可能破坏补丁。HMAC 令牌需确保 nonce 去重生效。
- **OAuth 方案**：id_token 不验签（Artifactory 内部行为），安全性依赖中台到 Artifactory 的可信通道；redirect_uri 必须精确校验防路径穿越；state 需防覆盖。
- **SAML 方案**：签名必须用 exclusive c14n（否则 OpenSAML 验签 digest 不一致）；必须验 Assertion 级签名；需校验 AuthnRequest 的 Issuer 和 ACS，防签名断言被投到外部服务器；自动提交表单字段需 HTML 转义。

## 已做的安全加固

- SP 请求校验（Issuer + ACS 白名单）
- 自包含 HMAC 签名令牌（常量时间比较、过期、防篡改）
- 限流基于 nginx 覆盖的 X-Real-IP，不信任客户端可控的 XFF
- 日志脱敏（控制字符清理、限长、敏感字段指纹化）
- 开放重定向防护（302 目标限定本域）
- XML 解析限长、不展开外部实体
