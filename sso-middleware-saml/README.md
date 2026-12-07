# SAML Scheme (Artifactory 7.x)

**中文** | [English](#english)

---

## 简介

中台伪装成 SAML 2.0 IdP，Artifactory 作为 SP 用原生 SAML SSO 对接，后端桥接 CAS。零插件、零前端改动。

- 签名：X.509 证书 + exclusive c14n（OpenSAML 兼容）
- ACS 校验：只校验 scheme + hostname，兼容 7.x 路径差异
- 邮箱：从 CAS attributes 取，按候选字段名依次尝试
- 全自动跳：服务端调 `loginRelatedData` 拿 SP 生成的 AuthnRequest

## 何时使用

Artifactory 7.x 且希望标准协议、强验签、升级免补丁。6.x 请用 sso-middleware-saml_v6。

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
- 老用户从 realm 方案迁移需先在 profile 页解绑或删旧账号

## 文档

- [设计文档](docs/设计文档.md) · [部署和使用手册](docs/部署和使用手册.md) · [API 接口设计与返回](docs/API接口设计与返回.md)
- 根目录：[README](../README.md) · [安全须知](../docs/SECURITY.md) · [共享约定](../docs/CONVENTIONS.md)


<a name="english"></a>

## English

### Overview

The middleware impersonates a SAML 2.0 IdP; Artifactory acts as the SP with native SAML SSO, bridged to CAS. No plugin, no frontend patching.

- Signing: X.509 certificate + exclusive c14n (OpenSAML compatible)
- ACS validation: scheme + hostname only, tolerant of path differences
- Email: first non-empty CAS attribute from candidate names
- Auto-login: server-side `loginRelatedData` to obtain the SP-generated AuthnRequest

### When to use

Artifactory 7.x deployments wanting a standard protocol, strong signature verification, and upgrade-safe setup. For 6.x use `sso-middleware-saml_v6`.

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
