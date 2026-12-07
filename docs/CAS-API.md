# CAS 接口规范 / CAS API Reference

**中文** | [English](#english)

所有方案共用的 CAS 接口约定。中台只依赖 CAS 标准协议端点，不依赖具体实现。
Shared CAS conventions. The middleware depends only on standard CAS protocol endpoints.

---

## 中文

### 1. 服务端点

| 端点 | 方法 | 用途 |
|---|---|---|
| `/cas/login` | GET | 浏览器登录页 |
| `/cas/serviceValidate` | GET | 服务端验票（CAS 2.0） |
| `/cas/logout` | GET | 清 TGC 登出 |

### 2. 登录与验票流程

1. 中台把浏览器 302 到 `/cas/login?service=<回调URL>`
2. 用户在 CAS 登录，CAS 签发一次性 ticket（ST-xxx），302 回 `<回调URL>?ticket=ST-xxx`
3. 中台服务端调 `/cas/serviceValidate?ticket=<ticket>&service=<回调URL>` 验票

`service` 参数在登录跳转和验票时**必须完全一致**（含 query），否则 CAS 拒绝验票。

中台配置 `cas_service_validate_url` 为验票端点完整 URL（必填），代码只在其后拼 `?ticket=...&service=...`。非标准路径（如 `/cas/p3/serviceValidate` 或代理前缀）在配置里写完整 URL 即可。

### 3. serviceValidate 返回（成功）

```xml
<cas:serviceResponse xmlns:cas="http://www.yale.edu/tp/cas">
  <cas:authenticationSuccess>
    <cas:user>testuser</cas:user>
    <cas:attributes>
      <cas:credentialType>UsernamePasswordCredential</cas:credentialType>
      <cas:mail>user@example.com</cas:mail>
      <cas:authenticationDate>2026-11-17T10:00:00Z</cas:authenticationDate>
    </cas:attributes>
  </cas:authenticationSuccess>
</cas:serviceResponse>
```

- `<cas:user>` 是用户名，中台用它做 Artifactory 的 NameID / username
- `<cas:attributes>` 里可能有邮箱，按候选字段名依次取第一个非空值；都没有则用 `<用户名>@artifactory.local` 占位
- 邮箱属性需在 CAS 侧 `attributeReleasePolicy` 放行，否则不返回

部分网关会把 XML 包成 JSON 字符串返回（`"\\"<cas:serviceResponse ...>"\\""`）。中台自动检测并解包，两种格式都支持。

### 4. serviceValidate 返回（失败）

```xml
<cas:serviceResponse xmlns:cas="http://www.yale.edu/tp/cas">
  <cas:authenticationFailure code="INVALID_TICKET">
    Ticket ST-xxx not recognized
  </cas:authenticationFailure>
</cas:serviceResponse>
```

常见 code：`INVALID_TICKET`（无效或已用过）、`INVALID_SERVICE`（service 不匹配）、`UNAUTHORIZED_SERVICE`（未注册）。中台统一转成通用错误页，不向浏览器暴露 CAS 细节。

### 5. ticket 一次性

CAS ticket 只能消费一次。多节点部署时 ticket 由 CAS 集中管理，任一节点验票后其他节点再验会失败——这是预期行为。

### 6. 登出

```text
GET /cas/logout?service=<回跳URL>
```

- 清除浏览器的 CAS TGC Cookie
- 带 `service` 时清完 TGC 后 302 到该 URL
- 必须开启 `cas.logout.followServiceRedirects=true`
- 登出回跳 URL 不受验票 service 白名单约束

**核心约束**：清 TGC 必须由浏览器主导航访问 CAS logout。XHR 跨域重定向会被 CORS 拦截，`curl -L` 能过但真实浏览器不行。

### 7. service 注册

启用 `followServiceRedirects` 后 CAS 转严格模式，回调 URL 必须预先注册：

```text
^https://<ARTIFACTORY_HOST>/sso.*
^https://<ARTIFACTORY_HOST>/ui/login/?.*
```

第一条覆盖中台所有 SSO 回调，第二条供登出回跳备选页。

### 8. TLS

中台到 CAS 的调用由 `cas_tls_verify` 控制是否校验证书。测试环境自签证书可设 false，生产必须设 true 并配 `cas_ca_file`，否则攻击者可伪造 serviceValidate 响应冒充任意用户。

---

<a name="english"></a>

## English

### 1. Endpoints

| Endpoint | Method | Purpose |
|---|---|---|
| `/cas/login` | GET | Browser login page |
| `/cas/serviceValidate` | GET | Server-side ticket validation (CAS 2.0) |
| `/cas/logout` | GET | Clear TGC and log out |

### 2. Login and validation flow

1. Middleware 302s the browser to `/cas/login?service=<callback>`
2. User logs in; CAS issues a single-use ticket (ST-xxx) and 302s to `<callback>?ticket=ST-xxx`
3. Middleware server calls `/cas/serviceValidate?ticket=<ticket>&service=<callback>`

The `service` parameter must match **exactly** (including query) between redirect and validation.

Configure `cas_service_validate_url` with the full validation endpoint (required); the code appends `?ticket=...&service=...`. Non-standard paths are supported by setting the full URL.

### 3. Validation response (success)

See the Chinese section for the XML sample. `<cas:user>` becomes the Artifactory NameID/username. Email is taken from the first non-empty candidate attribute; a `<username>@artifactory.local` placeholder is used otherwise. CAS must release the email attribute via `attributeReleasePolicy`.

Some gateways wrap the XML in a JSON string. The middleware detects and unwraps it automatically.

### 4. Validation response (failure)

Common codes: `INVALID_TICKET`, `INVALID_SERVICE`, `UNAUTHORIZED_SERVICE`. The middleware converts failures into a generic error page and never exposes CAS internals to the browser.

### 5. Single-use tickets

Tickets can be consumed once. In multi-node setups CAS manages tickets centrally; validation by a second node fails — expected behavior.

### 6. Logout

`GET /cas/logout?service=<return-url>` clears the TGC cookie and, with `service`, 302s to that URL. Requires `cas.logout.followServiceRedirects=true`. The logout return URL is not subject to the validation service allowlist.

**Key constraint**: clearing TGC requires a browser main navigation; XHR cross-origin redirects are blocked by CORS (`curl -L` works, real browsers do not).

### 7. Service registration

With `followServiceRedirects` enabled CAS runs in strict mode. Register:

```text
^https://<ARTIFACTORY_HOST>/sso.*
^https://<ARTIFACTORY_HOST>/ui/login/?.*
```

### 8. TLS

`cas_tls_verify` controls certificate verification. Self-signed certs are acceptable in testing; production must set `true` and configure `cas_ca_file`, or attackers can forge validation responses.
