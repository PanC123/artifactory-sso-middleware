# CAS 接口规范（公共）

三个 SSO 方案共用的 CAS 接口约定。中台只依赖 CAS 的标准协议端点，不依赖具体实现。

## 1. 服务端点

| 端点 | 方法 | 用途 |
|---|---|---|
| `/cas/login` | GET | 浏览器登录页 |
| `/cas/serviceValidate` | GET | 服务端验票（CAS 2.0） |
| `/cas/logout` | GET | 清 TGC 登出 |

## 2. 登录与验票流程

1. 中台把浏览器 302 到 `/cas/login?service=<回调URL>`
2. 用户在 CAS 登录，CAS 签发一次性 ticket（ST-xxx），302 回 `<回调URL>?ticket=ST-xxx`
3. 中台服务端调 `/cas/serviceValidate?ticket=<ticket>&service=<回调URL>` 验票

`service` 参数在登录跳转和验票时**必须完全一致**（含 query），否则 CAS 拒绝验票。

中台配置：`cas_service_validate_url` 为验票端点完整 URL（如 `https://cas.example.com:8443/cas/serviceValidate`），代码只在其后拼 `?ticket=...&service=...`，路径不再硬编码。该字段可选，未配时从 `cas_api_base` 派生 `cas_api_base + "/serviceValidate"`（兼容旧配置）。CAS 部署若用非标准路径（如 `/cas/p3/serviceValidate` 或代理前缀），在配置里显式指定完整 URL 即可。

## 3. serviceValidate 返回（成功）

```xml
<cas:serviceResponse xmlns:cas="http://www.yale.edu/tp/cas">
  <cas:authenticationSuccess>
    <cas:user>user1</cas:user>
    <cas:attributes>
      <cas:credentialType>UsernamePasswordCredential</cas:credentialType>
      <cas:mail>user@example.com</cas:mail>
      <cas:authenticationDate>2026-11-17T10:00:00Z</cas:authenticationDate>
    </cas:attributes>
  </cas:authenticationSuccess>
</cas:serviceResponse>
```

关键点：

- `<cas:user>` 是用户名，中台用它做 Artifactory 的 NameID / username
- `<cas:attributes>` 里可能有邮箱，字段名依 CAS 配置而异常见（mail / email / userPrincipalName / user_email）。中台按候选名依次取第一个非空值；都没有则用 `<用户名>@artifactory.local` 占位
- 邮箱属性需要在 CAS 侧配置属性仓库并在 service 注册的 `attributeReleasePolicy` 里放行，否则 serviceValidate 不返回

## 4. serviceValidate 返回（失败）

```xml
<cas:serviceResponse xmlns:cas="http://www.yale.edu/tp/cas">
  <cas:authenticationFailure code="INVALID_TICKET">
    Ticket ST-xxx not recognized
  </cas:authenticationFailure>
</cas:serviceResponse>
```

常见 code：`INVALID_TICKET`（ticket 无效或已用过）、`INVALID_SERVICE`（service 不匹配）、`UNAUTHORIZED_SERVICE`（service 未注册）。中台把失败统一转成通用错误页，不向浏览器暴露 CAS 细节。

## 5. ticket 一次性

CAS ticket 只能消费一次。中台验票后不得重复调用 serviceValidate。多节点部署时 ticket 由 CAS  centrally 管理，任一节点验票后其他节点再验会失败——这是预期行为。

## 6. 登出

```text
GET /cas/logout?service=<回跳URL>
```

- 清除浏览器的 CAS TGC Cookie
- 带 `service` 时，清完 TGC 后 302 到该 URL
- 必须开启 `cas.logout.followServiceRedirects=true`，否则 service 参数被忽略
- 登出回跳 URL 不受验票 service 白名单约束（白名单只管验票）

**核心约束**：清 TGC 必须由浏览器主导航访问 CAS logout。XHR 跟随跨域重定向会被 CORS 拦截（CAS 默认不返回 CORS 头），curl -L 能过但真实浏览器不行。

## 7. service 注册

启用 `followServiceRedirects` 后 CAS 转严格模式，回调 URL 必须预先注册，否则验票失败。需注册的 service（正则）：

```text
^https://<ARTIFACTORY_HOST>/sso.*
^https://<ARTIFACTORY_HOST>/ui/login/?.*
```

`<ARTIFACTORY_HOST>` 为实际部署域名。第一条覆盖中台所有 SSO 回调，第二条供登出回跳备选页。

## 8. TLS

中台到 CAS 的调用默认可配置是否校验证书（`cas_tls_verify`）。测试环境 CAS 常用自签证书可设 false，生产必须设 true 并配 `cas_ca_file` 指向 CA，否则攻击者可伪造 serviceValidate 响应冒充任意用户。
