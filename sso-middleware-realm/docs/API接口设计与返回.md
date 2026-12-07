# Realm Plugin Middleware — API Reference (Legacy)

**中文正文见下方 / Chinese content follows** · [Overview](#english)

> Endpoint contracts for the legacy Realm scheme.

<a name="english"></a>

## English overview

All endpoints are served under `/sso`: `/sso` (CAS callback), `/sso/logout`, `/sso/login-related`, `/sso/health`.

**Key topics covered below (Chinese)**: endpoint tables, token format, request/response formats, and error codes.

---


中台把 CAS 认证转换成 Artifactory 内部登录，配合自定义 realm 插件验签建号。以下是对浏览器和前端暴露的端点。CAS 侧接口见仓库根目录 docs/CAS-API.md。

## 1. 端点总览

| 端点 | 方法 | 调用方 | 用途 |
|---|---|---|---|
| `/sso` | GET | 浏览器 | 发起 CAS 跳转换回调建号 |
| `/sso/logout` | GET | 浏览器 | 清 CAS TGC |
| `/sso/login-related` | GET | Artifactory 前端 | 伪造 SSO 按钮链接 |
| `/sso/health` | GET | 运维 | 健康检查 |

## 2. GET /sso

两个职责，由有无 ticket 区分。

**无 ticket（发起登录）**：如果浏览器已有有效会话（REFRESHTOKEN Cookie），直接放行到 `/ui/`，避免重复跳 CAS；否则 302 到 CAS。

```text
GET /sso
→ 302 https://cas.example.com:8443/cas/login?service=<ServiceURL>
```

**有 ticket（CAS 回调）**：

```text
GET /sso?ticket=ST-xxx
```

处理流程：

1. 调 CAS serviceValidate 验票，取用户名
2. 用 HMAC 密钥签发一次性令牌（格式 `base64url(username|expireUnix|nonce).base64url(HMAC-SHA256)`）
3. 服务端调 Artifactory UI login API（`/ui/api/v1/ui/auth/login`，必须走 8082 router）完成登录
4. 透传上游 Set-Cookie（去 Domain，保留 HttpOnly/Secure/SameSite/Path）
5. 302 到 `/ui/`

返回：

```http
HTTP/1.1 302 Found
Location: https://artifactory.example.com/ui/
Set-Cookie: REFRESHTOKEN=...; Path=/; HttpOnly; Secure
```

失败（验票失败 / 签令牌失败 / Artifactory 登录失败）返回 200 通用错误页（含 request ID），不回显内部原因。

## 3. Artifactory 内部登录请求

中台服务端调 Artifactory（这是本方案特有的服务端调用，不对浏览器暴露）：

```http
POST http://127.0.0.1:8082/ui/api/v1/ui/auth/login
Content-Type: application/json

{"user":"<用户名>","password":"<HMAC令牌>","type":"login"}
```

Artifactory 的 realm 插件拦截这个登录请求，用共享 HMAC 密钥验签令牌，验过则自动建号（autoCreateUsers）并建立会话。令牌里的 nonce 由 realm 做内存去重防重放。

关键点：
- 端点必须在 8082 router 上，8081 直连返回 404
- 令牌格式必须与 realm 插件一致，密钥文件两边同路径同内容
- realm 只验 HMAC，不涉及 admin apiKey / 固定盐 / 旧 hepKey（已全部消除）

## 4. GET /sso/login-related

给 Artifactory 前端提供 SSO 按钮链接。Realm 方案里中台伪造这个响应来显示"CAS 统一登录"按钮。

请求：无参数。

返回（200）：

```json
{
  "canRememberMe": true,
  "ssoProviderLink": "https://artifactory.example.com/sso?ticket=",
  "ssoLoginLink": "https://artifactory.example.com/sso?ticket="
}
```

`ssoProviderLink` / `ssoLoginLink` 是兼容字段，指向中台 `/sso`（前端拼 ticket 参数）。

## 5. GET /sso/logout

302 到 CAS logout 清 TGC，回跳到根路径触发重新登录。

```http
HTTP/1.1 302 Found
Location: https://cas.example.com:8443/cas/logout?service=<base>/
```

前端实际登出：XHR POST Artifactory logout 清本地会话 → nginx sub_filter 注入的主导航跳 `/sso/logout`。清 TGC 必须主导航，XHR 跨域会被 CORS 拦截。

## 6. GET /sso/health

```http
HTTP/1.1 200 OK
Content-Type: application/json

{"status":"ok"}
```

## 7. Realm 插件接口

`ssoRealm.groovy` 部署在 Artifactory 插件目录，实现 `org.artifactory.security.Realm`：

- `authenticationProviderName()`：`sso`
- `authenticate(username, credentials)`：credentials 是 HMAC 令牌，验签通过且 nonce 未用过 → 返回认证用户（触发 autoCreateUsers）
- 验签逻辑：从 `/etc/sso-middleware/hmac.key` 读密钥（与中台同一文件），对 `payload` 计算 HMAC-SHA256 常量时间比较，检查过期和 nonce

热加载（不重启 Artifactory）：

```bash
curl -u <admin> -X POST http://127.0.0.1:8081/artifactory/api/plugins/reload
```

## 8. 通用约定

- 令牌是自包含 HMAC 签名串，无服务端会话状态；nonce 内存去重在 realm 侧
- 错误统一返回通用 HTML 页 + request ID，不泄露内部异常
- 出站调用带浏览器 header（UA/Referer/Origin）
- 限流按 X-Real-IP（nginx 覆盖设置）
- 本方案依赖前端 sub_filter 注入（登录按钮 + 登出主导航），Artifactory 升级后必须重新校验
