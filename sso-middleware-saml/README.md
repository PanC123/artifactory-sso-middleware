# SAML Scheme (Artifactory 7.x)

**中文** | [English](#english)

---

## 定位

用 SAML 2.0 把 Artifactory 7.x 接入企业 CAS：中台充当 IdP，Artifactory 作为 SP。不装 realm 插件、不改前端磁盘文件，登录走 Artifactory 自带的 SAML 协议，认证逻辑集中在服务端。

这是新部署的**首选方案**——标准协议、断言强制验签、升级免补丁。6.x 请用 [sso-middleware-saml_v6](../sso-middleware-saml_v6/)。

## 安全设计

- **票据校验**：CAS ticket 一次性核验，防重放
- **断言签名**：X.509 证书 + exclusive c14n（OpenSAML 兼容），对 Assertion 签名而非仅 Response
- **回调收敛**：ACS 只校验 scheme + hostname，兼容 7.x 路径差异
- **邮箱映射**：从 CAS attributes 按候选字段名依次尝试，字段名可用配置适配各家 CAS
- **限流与 TLS**：请求限流、CAS TLS 校验/CA 均可配置
- **可观测**：DEBUG 记录完整出站请求/响应，错误页只显示失败环节

## 对接不同 CAS

验证端点、ticket/service 参数、邮箱属性字段、返回格式（原生 XML 或 JSON 包裹的 XML）、TLS/CA 全部走配置。换一家 CAS 通常只改 `config.json`，按对方协议规范填写即可，无需改代码。详见 [CAS 接口规范](../docs/CAS-API.md)。

## 端点

| 端点 | 用途 |
|---|---|
| `/sso/saml/sso` | SP-initiated 入口，接 AuthnRequest → 302 CAS |
| `/sso/saml/acs` | CAS 回调，验票 → 签 SAML Response → POST 回 Artifactory |
| `/sso/saml/metadata` | IdP metadata |
| `/sso/saml/slo` | 登出 |
| `/sso/logout` | 清本地会话 → CAS logout |
| `/sso/health` | 健康检查 |

## 关键坑

- 签名必须用 exclusive c14n，否则 OpenSAML 验签 digest 不一致
- Assertion 必须签名（不能只签 Response）
- 自动提交表单字段需 HTML 转义
- 从 realm 方案迁移的老用户需先在 profile 页解绑或删旧账号

## 文档

- [设计文档](docs/设计文档.md) · [部署和使用手册](docs/部署和使用手册.md) · [API 接口设计与返回](docs/API接口设计与返回.md)
- 根目录：[README](../README.md) · [安全须知](../docs/SECURITY.md) · [共享约定](../docs/CONVENTIONS.md)


<a name="english"></a>

## English

### Overview

Connect Artifactory 7.x to enterprise CAS over SAML 2.0: the middleware acts as IdP, Artifactory as SP. No realm plugin, no frontend patching — login uses Artifactory's built-in SAML protocol while auth logic stays server-side.

This is the **recommended** scheme for new deployments: standard protocol, signed assertions, upgrade-safe. For 6.x use [sso-middleware-saml_v6](../sso-middleware-saml_v6/).

### Security design

- **Ticket validation** — one-time CAS ticket check, replay-safe
- **Signed assertions** — X.509 + exclusive c14n (OpenSAML compatible); signs the Assertion, not only the Response
- **Constrained ACS** — validates scheme + hostname only, tolerant of 7.x path differences
- **Email mapping** — first non-empty CAS attribute from configurable candidate names, adaptable per CAS
- **Rate limiting & TLS** — request throttling and CAS TLS/CA verification are configurable
- **Observability** — DEBUG full outbound dumps, error page shows only the failing step

### Adapting to different CAS systems

Validation endpoint, ticket/service parameters, email attribute names, response format (plain XML or JSON-wrapped XML) and TLS/CA are all config-driven. Switching CAS usually means editing `config.json` per its spec — no code changes. See [CAS API](../docs/CAS-API.md).

### Endpoints

| Endpoint | Purpose |
|---|---|
| `/sso/saml/sso` | SP-initiated entry, accepts AuthnRequest, redirects to CAS |
| `/sso/saml/acs` | CAS callback, validates ticket, signs SAML Response, POSTs to Artifactory |
| `/sso/saml/metadata` | IdP metadata |
| `/sso/saml/slo` | SAML logout |
| `/sso/logout` | Clear local session, redirect to CAS logout |
| `/sso/health` | Health check |

### Gotchas

- Use exclusive c14n or OpenSAML digest verification fails
- The Assertion itself must be signed (not only the Response)
- HTML-escape auto-post form fields
- Users migrating from the Realm scheme must unbind or delete old accounts first

### Documentation

- [Design](docs/设计文档.md) · [Deployment guide](docs/部署和使用手册.md) · [API reference](docs/API接口设计与返回.md)
- Root: [README](../README.md) · [Security](../docs/SECURITY.md) · [Conventions](../docs/CONVENTIONS.md)
