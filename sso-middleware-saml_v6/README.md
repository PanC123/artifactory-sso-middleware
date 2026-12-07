# SAML Scheme (Artifactory 6.x)

**中文** | [English](#english)

---

## 简介

sso-middleware-saml 的 6.x 适配版，在 Artifactory **6.23.7** 上完成端到端验证。零插件、零前端改动。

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
- 根目录：[README](../README.md) · [安全须知](../docs/SECURITY.md)


<a name="english"></a>

## English

### Overview

Artifactory 6.x adaptation of `sso-middleware-saml`, verified end-to-end on **6.23.7**. No plugin, no frontend patching.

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
