# OAuth Middleware — API Reference

**中文正文见下方 / Chinese content follows** · [Overview](#english)

> Endpoint contracts for the OAuth/OIDC middleware.

<a name="english"></a>

## English overview

All endpoints are served under `/sso`. Key endpoints: `/sso/oauth/authorize` (redirect to CAS), `/sso/oauth/token` (code to access token + id_token), `/sso/oauth/userinfo` (verified user info), `/sso` (CAS callback issuing code), `/sso/logout`, `/sso/health`.

**Key topics covered below (Chinese)**: endpoint tables, request/response formats, token and authorization code lifecycle, error codes, and examples.

---


中台伪装成 OIDC Provider，Artifactory 用原生 OAuth SSO 对接。以下是对 Artifactory 和浏览器暴露的端点。CAS 侧接口见仓库根目录 docs/CAS-API.md。

## 1. 端点总览

| 端点 | 方法 | 调用方 | 用途 |
|---|---|---|---|
| `/sso` | GET | 浏览器（全自动跳/CAS 回调） | 发起 OAuth / 处理 CAS 回调 |
| `/sso/oauth/authorize` | GET | Artifactory 重定向 | 授权端点，跳 CAS |
| `/sso/oauth/token` | POST | Artifactory 服务端 | 授权码换 token |
| `/sso/oauth/userinfo` | GET | Artifactory 服务端 | token 换用户信息 |
| `/sso/logout` | GET | 浏览器 | 清 CAS TGC |
| `/sso/health` | GET | 运维 | 健康检查 |

配置 Artifactory OAuth Provider 时，Auth/Token/API 三个 URL 分别指向 authorize / token / userinfo。

## 2. GET /sso

两个职责，由有无 ticket 区分。

**无 ticket（全自动跳入口）**：服务端调 Artifactory 的 `loginRequestPlatform`，拿原生 authorize URL 和 oauth_state Cookie，透传 Cookie 后 302。

```text
GET /sso
→ 302 <authorize URL>（含 Set-Cookie: oauth_state=...）
```

**有 ticket（CAS 回调）**：

```text
GET /sso?oauth_sid=<seal令牌>&ticket=ST-xxx
```

处理：验票取用户名/邮箱 → 发授权码 → 纠正 oauth_state Cookie → 302 到 Artifactory 的 loginResponse。

```http
HTTP/1.1 302 Found
Location: <base>/artifactory/api/oauth2/loginResponse?code=<seal>&state=<原样回传>
```

`state` 由 Artifactory 生成，格式 `<随机数>~~~~<回跳地址>`，中台原样回传。`code` 是自包含令牌（60 秒，绑用户名+邮箱）。

## 3. GET /sso/oauth/authorize

Artifactory 触发登录时把浏览器重定向到这里。

请求：

```text
GET /sso/oauth/authorize?client_id=artifactory-sso&redirect_uri=<Artifactory回调>&state=<原样>&response_type=code
```

处理：校验 client_id 和 redirect_uri（精确 URL 解析，含 path 边界、拒 ../ 和 userinfo）→ 302 到 CAS login，service 回调 `/sso?oauth_sid=<seal>`。

返回：

```http
HTTP/1.1 302 Found
Location: https://cas.example.com:8443/cas/login?service=<回调>
```

失败返回 OAuth 标准错误 JSON（`invalid_request` / `unauthorized_client`）。

## 4. POST /sso/oauth/token

Artifactory 服务端用授权码换 token。

请求（Content-Type: application/x-www-form-urlencoded）：

```text
grant_type=authorization_code
code=<授权码>
client_id=artifactory-sso
client_secret=<密钥>
redirect_uri=<与 authorize 一致>
```

处理：校验 client_id/client_secret（启动必填，无条件校验）→ 解 code 令牌 → 签发 access_token 和 id_token。

返回（200）：

```json
{
  "access_token": "<base64url(JSON).base64url(HMAC)>",
  "token_type": "Bearer",
  "expires_in": 3600,
  "id_token": "<三段式 JWT>"
}
```

`Cache-Control: no-store`。

关键点：`id_token` 必须有且恰好两个点。Artifactory 的 OpenID provider 不验签，只把第 2 段 base64 解码读 `sub` / `email` / `preferred_username`。缺 id_token 会报 `Received invalid OAuth2 response body`。

id_token 的 claims：

```json
{
  "sub": "user1",
  "preferred_username": "user1",
  "email": "user@example.com",
  "iat": 1790000000,
  "exp": 1790003600
}
```

失败返回：`{"error":"invalid_grant"}` 等，HTTP 400/401。

## 5. GET /sso/oauth/userinfo

Artifactory 用 access_token 换用户信息。

请求（只接受 Bearer header，不接受 query 参数，防令牌进日志）：

```http
GET /sso/oauth/userinfo
Authorization: Bearer <access_token>
```

处理：验签 access_token（HMAC-SHA256 常量时间比较）→ 检查过期 → 取用户名和邮箱。

返回（200）：

```json
{
  "sub": "user1",
  "preferred_username": "user1",
  "name": "user1",
  "email": "user@example.com"
}
```

失败：`{"error":"invalid_token"}`，HTTP 401。

## 6. GET /sso/logout

302 到 CAS logout 清 TGC，回跳到 `/sso` 触发重新登录。

```http
HTTP/1.1 302 Found
Location: https://cas.example.com:8443/cas/logout?service=<base>/sso
```

前端实际登出：XHR POST `/ui/api/v1/ui/auth/logout` 清 Artifactory 会话 → nginx sub_filter 注入的主导航跳 `/sso/logout`。

## 7. GET /sso/health

```http
HTTP/1.1 200 OK
Content-Type: application/json

{"status":"ok"}
```

## 8. 通用约定

- token / code / sid 都是自包含 seal 令牌：`base64url(JSON{v,exp}).base64url(HMAC-SHA256)`，共用 hmacKey，多节点可互解
- state 用 SHA256 指纹记日志，不记明文（state 含回跳地址）
- 授权码 60 秒、access_token 默认 3600 秒、sid 300 秒
- 所有 OAuth 错误走标准 `{"error":"..."}` JSON
- 限流按 X-Real-IP，单 IP 默认 60 次/分钟
- 无内存会话，状态全自包含；多节点必须分发同一把 hmac.key
