# SAML 中转方案 — 实现记录

SAML 中转：中台伪装成 SAML 2.0 IdP，Artifactory 用原生 SAML SSO 作为 SP，后端桥接 CAS。本文件记录实现特性、验证结论与踩坑；版本演进见 git tag 与提交历史。

## 目录与部署

- 源码：`sso-middleware/`（main.go / saml.go / handlers.go / saml_test.go）
- 服务：`sso-middleware-v3`，监听 127.0.0.1:9002，二进制 `/opt/sso-middleware-v3/sso-middleware-v3`
- 配置：`/etc/sso-middleware-v3/config.json`
- 签名密钥：`/etc/sso-middleware-v3/saml.key`（RSA 2048，600）+ `saml.crt`（自签 10 年）
- nginx：`/sso` 反代 9002；无 session 302 到 `/sso/saml/spinitiated`
- Artifactory SAML SSO：Display Name=cas，Login/Logout/EntityID 指向中台，证书=签名证书，Email Attribute=email，开 Auto Create + Auto Redirect

## 五个端点

- `/sso/saml/sso`：SP-initiated 入口，解析 AuthnRequest → CAS
- `/sso/saml/acs`：CAS 回调，签 SAML Response → POST 到 Artifactory ACS
- `/sso/saml/spinitiated`：全自动跳，模拟点击 SAML 按钮
- `/sso/saml/metadata`：IdP metadata
- `/sso/saml/slo`、`/sso/logout`：登出；`/sso/health`：健康

## 关键坑与解法（按踩坑顺序）

1. **ACS 路径**：Artifactory 7.71.8 的 AuthnRequest 里 ACS 是 `/artifactory/webapp/saml/loginResponse`（旧路径），不是文档/new 路径。解法：从 AuthnRequest 动态读 ACS，不硬编码；校验只查 scheme+host。
2. **Issuer 是 Display Name**：实测 Issuer=`cas`（不是 URL）。中台从 AuthnRequest 读，校验用 `sp_entity_id`（默认 cas）。
3. **按钮链接来源**：SAML 按钮链接来自 `loginRelatedData` 的 `ssoProviderLink`（POST + Content-Type/X-Requested-With）。全自动跳服务端调它拿链接，等价点击按钮，AuthnRequest 天然合法。
4. **签哪个签名**：反编译 `SamlResolver.verifySamlLoginResponse` 确认验的是 `getFirstAssertion().getSignature()`（Assertion 级），不是 Response 级。只签 Assertion。
5. **exclusive c14n（最重要）**：goxmldsig 默认 c14n11，签名时基于 etree 内存树算 digest，Artifactory/OpenSAML 解析后重新规范化，命名空间上下文不同 → digest 不一致 → `Failed to verify response signature`（日志 Expected≠Actual）。解法：`signCtx.Canonicalizer = MakeC14N10ExclusiveCanonicalizerWithPrefixList("")`。用 Artifactory 自带 Santuario（xmlsec-2.2.3.jar）写验证程序实测 `valid=true`。
6. **goxmldsig 签名 API**：`SignEnveloped` 返回带签名的**副本**，不改原元素；必须把副本放回文档。构造元素时用 `resp.CreateElement` 让其在 Response 上下文里。
7. **登出后点“返回”卡死（bfcache）**：登出后浏览器“返回”会从 bfcache 直接恢复登出前的 Artifactory 页面，JS 状态是已登录但会话已清 → API 全部失败、页面转圈（Network 面板为空）。解法：nginx 给 UI 页面（`/ui/` 排除 api/js/css/img/login）加 `Cache-Control: no-store`，后退时重新请求→无 session→跳 CAS。见部署手册 5.1。登出时的 `cancel` 请求是主导航取消在途 XHR，正常现象。

## 验证

- 单测：AuthnRequest 解析、签名 Response 结构、exclusive c14n 验签、seal/unseal、SP 校验、isLocalURL — 全过
- 端到端（curl 前 5 步）：全自动跳 → SAMLRequest → CAS → 签名 Response → ACS 307，全过
- 浏览器：用户实测登录、登出符合预期
- 签名：Santuario（Artifactory 同款）验证 `valid=true`

## 安全加固

- SP 请求校验：Issuer 匹配 sp_entity_id，ACS 必须本域 HTTPS（防签名断言外带）
- HTML 注入：自动提交表单用 html/template 转义
- 限流：用 nginx 覆盖的 X-Real-IP，不信任客户端 XFF
- 日志脱敏：logSafe 清理控制字符、限长
- 开放重定向：302 目标必须本域 HTTPS
- TLS：cas_tls_verify=false 启动有 WARN；生产必须 true + CA
- 密钥：私钥 600，签名 RSA-SHA256，服务 root（建议改专用用户）

## 上线前 TODO

1. cas_tls_verify 改 true + 配 cas_ca_file（否则可伪造 CAS 响应冒充用户）
2. 中台改非 root 运行
3. 多节点分发同一对签名密钥 + hmac.key
4. CAS 用 systemd 托管（当前手动启动）
