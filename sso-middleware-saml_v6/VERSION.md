# saml_v6 —— Artifactory 6.x 适配版

从 `sso-middleware-saml`（7.x 版）复制而来，专门适配 **Artifactory 6.23.7**。
来源方案保持不变，本目录仅承载 6.x 差异。

## 与 7.x 版的差异（实测确认）

| 项 | Artifactory 7.x | Artifactory 6.x（本版） | 代码改动 |
|---|---|---|---|
| loginRelatedData 端点 | `/ui/api/v1/ui/auth/loginRelatedData` | `/artifactory/ui/auth/loginRelatedData` | `handlers.go:samlButtonLink()` 路径已改 |
| AuthnRequest 的 Issuer | 带 display name（如 `cas`） | **空 `<saml:Issuer/>`** | `saml.go:validateSPRequest()` 允许空 Issuer |
| ACS 路径 | `/ui/api/v1/auth/saml/loginResponse/<name>` | `/artifactory/webapp/saml/loginResponse`（带 `:443`） | 只校验 scheme+hostname，不校验端口/路径；Destination 优先取 AuthnRequest 里的 ACS |
| Audience（SP Entity ID） | display name | Custom URL Base（如 `https://artifactory.com`） | Issuer 空时 buildSignedResponse 兜底用 `cfg.PublicBaseURL` |
| SAML 配置方式 | UI 多配置（带 display name） | `PUT /artifactory/api/saml/config` 单配置全局 | 见下方配置 |
| 默认 saml_acs_url | `.../ui/api/v1/auth/saml/loginResponse/cas` | `.../artifactory/webapp/saml/loginResponse` | `main.go:loadConfig()` 默认值已改 |

## Artifactory 6.23.7 的 SAML 配置（实测可用）

```bash
PUT https://artifactory.com/artifactory/api/saml/config
Content-Type: application/json
{
  "enableIntegration": true,
  "loginUrl": "https://artifactory.com/sso/saml/sso",
  "logoutUrl": "https://artifactory.com/sso/saml/slo",
  "certificate": "<中台 saml.crt 全文>",
  "emailAttribute": "email",
  "noAutoUserCreation": false,
  "allowUserToAccessProfile": true,
  "autoRedirect": false,
  "syncGroups": false,
  "verifyAudienceRestriction": false
}
```

注意：6.x 是**单 SAML 配置**（无 display name），字段与 7.x 不同（`noAutoUserCreation` 为反向语义）。

## 端到端验证结果（2026-12-07，Artifactory 6.23.7）

全链路通过：
1. 6.x `loginRelatedData` 返回 `ssoProviderLink`（带 SAMLRequest）✓
2. 中台 `/sso/saml/sso` 接 AuthnRequest → 302 CAS ✓
3. CAS 登录拿 ticket → 回中台 `/sso/saml/acs` ✓
4. 中台验票 → 签发 SAML Response：
   - Destination=`https://artifactory.com:443/artifactory/webapp/saml/loginResponse`
   - Audience=`https://artifactory.com`
   - NameID=`user1` ✓
5. POST 到 6.x ACS → 验签通过 → 302 到 `/artifactory/webapp/` ✓
6. 会话有效：拿到 `SESSION`+`TGC` cookie，`/api/system/version` 200 ✓

注意：`user1` 未出现在用户列表（6.x 临时用户机制），但会话可用、能访问 API。

## 部署注意

- nginx：`/sso` 前缀反代到中台（6.x 原生 conf 没有此路由，需手动加）
- 中台 config：与 7.x 版相同（复用密钥/证书/CAS 配置），`saml_acs_url` 可显式配 6.x 路径
- 编译/打包：`build-dist.sh saml_v6`

## 踩坑记录

- **HTML 实体编码**：中台签发的表单里 base64 含 `+`，etree 序列化成 `&#43;`；浏览器提交自动解码，脚本模拟时需 `html.unescape()`，否则 6.x 报 `XML Parsing Error: end-tag for element type "saml:Issuer" must end with '>'`（实际是 base64 被破坏，非 XML 本身问题）
- 6.x AuthnRequest 的 Issuer 为空，7.x 版的严格校验会直接拒绝
