# SAML Scheme (Artifactory 6.x)

**中文** | [English](#english)

---

## 定位

SAML 方案在 Artifactory 6.x 上的适配版，已在 **6.23.7** 完成端到端验证：中台充当 IdP，Artifactory 作为 SP，后端桥接 CAS。不装 realm 插件、不改前端磁盘文件，认证逻辑集中在服务端。

如果你的 Artifactory 是 6.x，用本方案；7.x 请用 [sso-middleware-saml](../sso-middleware-saml/)。

## 安全设计

- **票据校验**：CAS ticket 一次性核验，防重放
- **断言签名**：X.509 证书 + exclusive c14n（OpenSAML 兼容），对 Assertion 签名
- **回调收敛**：ACS 只校验 scheme + hostname，6.x 路径带 `:443` 也能兼容
- **邮箱映射**：从 CAS attributes 按候选字段名依次尝试，可用配置适配各家 CAS
- **限流与 TLS**、**DEBUG 全链路日志 + 失败环节错误页**：与 7.x 方案一致

## 对接不同 CAS

验证端点、邮箱属性字段、返回格式（原生 XML / JSON 包裹 XML）、TLS/CA 全部走配置，按客户 CAS 协议规范填写即可，无需改代码。详见 [CAS 接口规范](../docs/CAS-API.md)。

## 与 7.x 的差异

| 项 | 7.x | 6.x（本版） |
|---|---|---|
| loginRelatedData 端点 | `/ui/api/v1/ui/auth/loginRelatedData` | `/artifactory/ui/auth/loginRelatedData` |
| AuthnRequest 的 Issuer | 带 display name | 空元素，本版放宽校验 |
| ACS 路径 | `/ui/api/v1/auth/saml/loginResponse/<name>` | `/artifactory/webapp/saml/loginResponse`（带 `:443`） |
| Audience | display name | Custom URL Base，本版自动兜底 |
| SAML 配置 | UI 多配置 | `PUT /artifactory/api/saml/config` 单配置全局 |

## Artifactory 6.x SAML 配置

```bash
curl -X PUT -u admin:<password> -H 'Content-Type: application/json' \
  -d '{"enableIntegration":true,"loginUrl":"https://<host>/sso/saml/sso","logoutUrl":"https://<host>/sso/saml/slo","certificate":"<saml.crt>","emailAttribute":"email","noAutoUserCreation":false,"allowUserToAccessProfile":true,"autoRedirect":false,"syncGroups":false,"verifyAudienceRestriction":false}' \
  https://<host>/artifactory/api/saml/config
```

**注意**：6.x 的 PUT 是**全量替换**。改单一字段必须先 GET 全量 → 修改 → PUT 全量，否则其他配置会被清空。

## 踩坑

- 6.x 前端若残留 realm 方案的硬编码 CAS 跳转，会绕过 SAML 流程导致 `/sso/ticket` 404 —— 迁移时必须恢复原始前端 JS
- 表单里 base64 的 `+` 会被序列化成 HTML 实体；浏览器自动解码，脚本模拟需 unescape

## 文档

- [设计文档](docs/设计文档.md) · [部署和使用手册](docs/部署和使用手册.md) · [API 接口设计与返回](docs/API接口设计与返回.md)
- 根目录：[README](../README.md) · [安全须知](../docs/SECURITY.md) · [共享约定](../docs/CONVENTIONS.md)


<a name="english"></a>

## English

### Overview

Artifactory 6.x adaptation of the SAML scheme, verified end-to-end on **6.23.7**: the middleware acts as IdP, Artifactory as SP, bridged to CAS. No realm plugin, no frontend patching — auth logic stays server-side.

For Artifactory 6.x use this scheme; for 7.x use [sso-middleware-saml](../sso-middleware-saml/).

### Security design

- **Ticket validation** — one-time CAS ticket check, replay-safe
- **Signed assertions** — X.509 + exclusive c14n (OpenSAML compatible), signs the Assertion
- **Constrained ACS** — validates scheme + hostname only, tolerant of the 6.x `:443` path
- **Email mapping** — first non-empty CAS attribute from configurable candidate names
- **Rate limiting & TLS**, plus DEBUG full-chain logs and a failing-step error page — same as the 7.x scheme

### Adapting to different CAS systems

Validation endpoint, email attribute names, response format (plain XML / JSON-wrapped XML) and TLS/CA are all config-driven per the customer's CAS spec — no code changes. See [CAS API](../docs/CAS-API.md).

### Differences from 7.x

| Item | 7.x | 6.x (this scheme) |
|---|---|---|
| loginRelatedData | `/ui/api/v1/ui/auth/loginRelatedData` | `/artifactory/ui/auth/loginRelatedData` |
| AuthnRequest Issuer | display name | empty element — validation relaxed here |
| ACS path | `/ui/api/v1/auth/saml/loginResponse/<name>` | `/artifactory/webapp/saml/loginResponse` (with `:443`) |
| Audience | display name | Custom URL Base, auto-fallback |
| SAML config | UI, multiple configs | `PUT /artifactory/api/saml/config`, single global config |

**Important**: 6.x PUT is a **full replacement**. To change one field, GET the full config, modify, and PUT it back — otherwise other settings are wiped.

### Gotchas

- If the 6.x frontend still has Realm-scheme hardcoded CAS redirects, they bypass SAML and cause `/sso/ticket` 404 — restore original frontend JS when migrating
- Base64 `+` in auto-post forms is HTML-escaped; browsers decode automatically, scripts need unescaping

### Documentation

- [Design](docs/设计文档.md) · [Deployment guide](docs/部署和使用手册.md) · [API reference](docs/API接口设计与返回.md)
- Root: [README](../README.md) · [Security](../docs/SECURITY.md) · [Conventions](../docs/CONVENTIONS.md)
