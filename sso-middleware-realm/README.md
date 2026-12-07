# Realm Plugin Scheme (Legacy)

**中文** | [English](#english)

---

## 简介

自定义 Groovy realm 插件验 HMAC 令牌，中台签发令牌并桥接 CAS。是最早的方案，需要改 Artifactory 前端 JS。

## 状态

**仅作历史参考**。新部署请用 SAML 或 OAuth：

- 需要自定义 realm 插件，Artifactory 升级可能失效
- 前端需 sub_filter 注入按钮文案与登出主导航，升级后需重新校验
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
- 根目录：[README](../README.md) · [安全须知](../docs/SECURITY.md)


<a name="english"></a>

## English

### Overview

A custom Groovy realm plugin verifies HMAC tokens issued by the middleware, which bridges CAS. This is the earliest scheme and requires Artifactory frontend JS patching.

### Status

**Legacy — historical reference only.** Use SAML or OAuth for new deployments:

- Requires a custom realm plugin that may break on upgrades
- Frontend needs sub_filter injection for button text and logout navigation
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
