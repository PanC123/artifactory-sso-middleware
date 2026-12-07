# Realm Plugin Scheme (Legacy)

**中文** | [English](#english)

---

## 定位

最早的 CAS 对接实现：自定义 Groovy realm 插件验证中台签发的 HMAC 令牌，中台负责票据校验并桥接 CAS。

它正是本项目要**替换掉**的那类方案——依赖 realm 插件和前端 JS 补丁，升级易失效、安全边界模糊。**仅作历史参考**，新部署请用 SAML（[7.x](../sso-middleware-saml/) / [6.x](../sso-middleware-saml_v6/)）或 OAuth（[../sso-middleware-oauth/](../sso-middleware-oauth/)）。

## 为什么弃用

- 需装自定义 realm 插件，Artifactory 升级后可能失效
- 前端需 `sub_filter` 注入按钮文案与登出主导航，升级后要重新校验
- 认证逻辑散落在 Groovy、前端 JS、nginx 三处，排查困难
- 老用户绑定与同名账号处理复杂

## 端点

| 端点 | 用途 |
|---|---|
| `/sso` | CAS 回调，验票 → 签 HMAC → Artifactory login |
| `/sso/logout` | 清会话 → CAS logout |
| `/sso/login-related` | 前端登录相关数据 |
| `/sso/health` | 健康检查 |

## 文档

- [设计文档](docs/设计文档.md) · [部署和使用手册](docs/部署和使用手册.md) · [API 接口设计与返回](docs/API接口设计与返回.md)
- 根目录：[README](../README.md) · [安全须知](../docs/SECURITY.md) · [共享约定](../docs/CONVENTIONS.md)


<a name="english"></a>

## English

### Overview

The earliest CAS integration: a custom Groovy realm plugin verifies HMAC tokens issued by the middleware, which handles ticket validation and bridges CAS.

This is exactly the kind of approach this project **replaces** — it depends on a realm plugin and frontend JS patches, breaks on upgrades, and blurs the security boundary. **Kept as historical reference only.** For new deployments use SAML ([7.x](../sso-middleware-saml/) / [6.x](../sso-middleware-saml_v6/)) or [OAuth](../sso-middleware-oauth/).

### Why it was dropped

- Requires a custom realm plugin that may break on upgrades
- Frontend needs `sub_filter` injection for button text and logout navigation, re-verified after every upgrade
- Auth logic scattered across Groovy, frontend JS and nginx — hard to troubleshoot
- Legacy user binding and name collisions are complex

### Endpoints

| Endpoint | Purpose |
|---|---|
| `/sso` | CAS callback → validate ticket → sign HMAC → Artifactory login |
| `/sso/logout` | Clear session → CAS logout |
| `/sso/login-related` | Frontend login-related data |
| `/sso/health` | Health check |

### Documentation

- [Design](docs/设计文档.md) · [Deployment guide](docs/部署和使用手册.md) · [API reference](docs/API接口设计与返回.md)
- Root: [README](../README.md) · [Security](../docs/SECURITY.md) · [Conventions](../docs/CONVENTIONS.md)
