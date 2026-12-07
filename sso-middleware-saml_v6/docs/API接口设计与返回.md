# SAML Middleware — API Reference

**中文正文见下方 / Chinese content follows** · [Overview](#english)

> Endpoint contracts for the SAML IdP middleware.

<a name="english"></a>

## English overview

All endpoints are served under `/sso` via nginx reverse proxy. Key endpoints: `/sso/saml/sso` (AuthnRequest entry), `/sso/saml/acs` (CAS callback and SAML Response POST), `/sso/saml/metadata`, `/sso/saml/slo`, `/sso/logout`, `/sso/health`.

**Key topics covered below (Chinese)**: endpoint tables, request/response formats, parameter definitions, error codes, and examples.

CAS-side API: [CAS-API.md](../../docs/CAS-API.md).

---


中台伪装成 SAML IdP，对 Artifactory（SP）和浏览器提供以下端点。所有端点挂 `/sso` 前缀，经 nginx 反代到中台 9002。CAS 侧接口见仓库根目录 docs/CAS-API.md。

## 1. 端点总览

| 端点 | 方法 | 调用方 | 用途 |
|---|---|---|---|
| `/sso/saml/sso` | GET/POST | 浏览器（SP 重定向） | 接收 AuthnRequest，跳 CAS |
| `/sso/saml/acs` | GET | CAS 回调 | 验票，签发 SAML Response |
| `/sso/saml/spinitiated` | GET | nginx（全自动跳） | 模拟点击 SAML 按钮 |
| `/sso/saml/metadata` | GET | Artifactory / 运维 | IdP metadata |
| `/sso/saml/slo` | GET | 浏览器（登出） | 清 CAS TGC |
| `/sso/logout` | GET | 浏览器（前端注入） | 登出兼容入口 |
| `/sso/health` | GET | 运维 | 健康检查 |

## 2. GET /sso/saml/sso

SP-initiated 入口，Artifactory 生成 AuthnRequest 后把浏览器重定向到这里。

请求（Redirect binding，SAMLRequest 在 query）：

```text
GET /sso/saml/sso?SAMLRequest=<deflate+base64>&RelayState=<回跳地址>
```

也支持 POST binding（SAMLRequest 在表单 body）。

SAMLRequest 解码后是 XML：

```xml
<saml2p:AuthnRequest
    AssertionConsumerServiceURL="https://artifactory.example.com/artifactory/webapp/saml/loginResponse"
    ID="f7c08f7c-..."
    ProtocolBinding="urn:oasis:names:tc:SAML:2.0:bindings:HTTP-POST"
    Version="2.0">
  <saml2:Issuer>cas</saml2:Issuer>
  <saml2p:NameIDPolicy AllowCreate="true"
      Format="urn:oasis:names:tc:SAML:1.1:nameid-format:unspecified"/>
</saml2p:AuthnRequest>
```

处理：解码 → 校验 Issuer 等于 `sp_entity_id`、ACS 是本域 HTTPS → 把 requestID/issuer/ACS/RelayState 封进 seal 令牌 → 302 到 CAS。

返回：

```http
HTTP/1.1 302 Found
Location: https://cas.example.com:8443/cas/login?service=https%3A%2F%2F...%2Fsso%2Fsaml%2Facs%3Fctx%3D<seal令牌>
```

失败（参数缺失 / 解析失败 / SP 校验不过）返回 `200` 通用错误页（含 request ID），不暴露内部原因。

## 3. GET /sso/saml/acs

CAS 登录成功后的回调端点。

请求：

```text
GET /sso/saml/acs?ctx=<seal令牌>&ticket=ST-xxx
```

处理：解 seal 令牌 → 调 CAS serviceValidate 验票 → 取用户名和邮箱 → 构造 SAML Response 并用私钥签名 Assertion（exclusive c14n）→ 输出 HTML 自动提交表单。

返回（200 HTML）：

```html
<form method="post" action="https://artifactory.example.com/artifactory/webapp/saml/loginResponse">
  <input type="hidden" name="SAMLResponse" value="<base64(XML)>" />
  <input type="hidden" name="RelayState" value="<原样回传>" />
</form>
<script>document.getElementById('samlPost').submit();</script>
```

SAMLResponse XML 结构（签名略）：

```xml
<samlp:Response ID="_..." Version="2.0"
    Destination="https://artifactory.example.com/artifactory/webapp/saml/loginResponse"
    InResponseTo="<AuthnRequest 的 ID>">
  <saml:Issuer>https://artifactory.example.com/sso/saml/metadata</saml:Issuer>
  <samlp:Status><samlp:StatusCode Value="...Success"/></samlp:Status>
  <saml:Assertion ID="_..." Version="2.0">
    <saml:Issuer>...</saml:Issuer>
    <ds:Signature>...</ds:Signature>
    <saml:Subject>
      <saml:NameID Format="...unspecified">user1</saml:NameID>
      <saml:SubjectConfirmation Method="...bearer">
        <saml:SubjectConfirmationData InResponseTo="..." Recipient="..." NotOnOrAfter="..."/>
      </saml:SubjectConfirmation>
    </saml:Subject>
    <saml:Conditions NotBefore="..." NotOnOrAfter="...">
      <saml:AudienceRestriction><saml:Audience>cas</saml:Audience></saml:AudienceRestriction>
    </saml:Conditions>
    <saml:AuthnStatement>...</saml:AuthnStatement>
    <saml:AttributeStatement>
      <saml:Attribute Name="email">
        <saml:AttributeValue>user@example.com</saml:AttributeValue>
      </saml:Attribute>
    </saml:AttributeStatement>
  </saml:Assertion>
</samlp:Response>
```

关键：签的是 Assertion（`getFirstAssertion().getSignature()`），用 exclusive c14n；InResponseTo 回写 AuthnRequest 的 ID；Audience 是 SP 的 Issuer（Display Name）。

失败：ticket 无效 / seal 过期 / 用户名非法 → 200 通用错误页。

## 4. GET /sso/saml/spinitiated

全自动跳入口。nginx 判无 session 时 302 到这里。

请求：无参数。

处理：服务端 POST Artifactory 的 `loginRelatedData`，取 `ssoProviderLink`（原生 SAML 按钮链接，含 AuthnRequest），校验是本域 HTTPS 后 302。

返回：

```http
HTTP/1.1 302 Found
Location: https://artifactory.example.com/sso/saml/sso?SAMLRequest=<deflate+base64>
```

失败（拿不到链接 / 链接非本域）→ 200 错误页。

## 5. GET /sso/saml/metadata

IdP metadata，供 Artifactory 或运维查看。

请求：无参数。

返回：

```http
HTTP/1.1 200 OK
Content-Type: application/samlmetadata+xml
```

```xml
<md:EntityDescriptor entityID="https://artifactory.example.com/sso/saml/metadata">
  <md:IDPSSODescriptor protocolSupportEnumeration="urn:oasis:names:tc:SAML:2.0:protocol">
    <md:KeyDescriptor use="signing">
      <ds:KeyInfo><ds:X509Data><ds:X509Certificate>...</ds:X509Certificate></ds:X509Data></ds:KeyInfo>
    </md:KeyDescriptor>
    <md:SingleSignOnService Binding="...HTTP-Redirect" Location=".../sso/saml/sso"/>
    <md:SingleSignOnService Binding="...HTTP-POST" Location=".../sso/saml/sso"/>
    <md:SingleLogoutService Binding="...HTTP-Redirect" Location=".../sso/saml/slo"/>
  </md:IDPSSODescriptor>
</md:EntityDescriptor>
```

## 6. GET /sso/saml/slo 与 /sso/logout

登出端点，行为相同：302 到 CAS logout 清 TGC，回跳到 spinitiated 触发重新登录。

请求：无参数。

返回：

```http
HTTP/1.1 302 Found
Location: https://cas.example.com:8443/cas/logout?service=https%3A%2F%2F...%2Fsso%2Fsaml%2Fspinitiated
```

前端实际登出是：XHR 清 Artifactory 会话 → nginx sub_filter 注入的主导航跳 `/sso/logout`。SAML LogoutRequest 的完整 SLO 未实现（Artifactory 不支持签名 Logout）。

## 7. GET /sso/health

健康检查。

返回：

```http
HTTP/1.1 200 OK
Content-Type: application/json

{"status":"ok"}
```

## 8. 通用约定

- 所有 302 目标限定本域 HTTPS（`isLocalURL` 校验）
- 错误统一返回通用 HTML 页 + request ID，不泄露内部异常
- 不可信输入（用户名、ACS、错误串）经 `logSafe` 清理控制字符后写日志
- 限流按 X-Real-IP（nginx 覆盖设置），单 IP 默认 60 次/分钟
- 自包含 seal 令牌用 HMAC-SHA256，300 秒过期，常量时间比较
