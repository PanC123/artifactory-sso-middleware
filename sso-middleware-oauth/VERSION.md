# v2.0.0 版本说明（2026-11-17）

## 主题

架构大版本：**去掉 realm 插件，改用 Artifactory 原生 OAuth SSO**。中台伪装成标准 OIDC Provider 桥接 CAS，浏览器端、Artifactory 认证链完全原生。

## 与 v1.x 的本质区别

| 项 | v1.x | v2.0.0 |
|---|---|---|
| Artifactory 认证 | 自定义 `ssoRealm.groovy` 验 HMAC 令牌 | 原生 OAuth Provider（Type=OpenID），零插件 |
| 会话建立 | 中台调 UI login 接口 + 透传 Cookie | Artifactory 原生 OAuth 流程自己发会话 |
| 中台角色 | CAS 验票 + 签令牌 + 建会话 | 伪装 OIDC Provider（authorize/token/userinfo）+ CAS 验票 |
| 会话令牌 | 短 TTL HMAC（60s） | access_token（HMAC，TTL 3600）+ id_token（三段 JWT） |
| 按钮文案 | nginx sub_filter 改 "SAML SSO" | Artifactory Provider Name 原生提供 |
| 前端 sub_filter | 文案 + 登出两处 | 仅登出一处 |
| Artifactory 升级风险 | 插件兼容性 | 无插件 |
| 新增运维项 | — | 需把 nginx 自签证书导入 Artifactory JVM truststore |

## 核心实现

- **OAuth 三端点**（`/sso/oauth/authorize`、`/token`、`/userinfo`）：最小授权码流，client_secret 鉴权，不做 discovery/jwks/PKCE/refresh_token。
- **`/sso` 改为 OAuth 回调**：验 CAS ticket → 发授权码 → 302 回 `loginResponse?code&state`，state 原样回传。
- **id_token（关键）**：反编译 `OAuthOpenIDConnectProvider.getToken()` 确认 Artifactory 强制要求——id_token 恰好两个点（JWT 三段），第 2 段 base64 解码后读 `sub`/`email`/`preferred_username`，**不验签**。
- **授权码**：60 秒一次性内存存储；redirect_uri 白名单前缀 `<base>/artifactory/api/oauth2/loginResponse`（无尾部斜杠）；client_secret Basic/body 兼容。
- **全自动跳保留**：`/` → `/sso` → authorize → CAS；登出链路（XHR 清本地 + 主导航 `/sso/logout` → CAS 清 TGC）不变。
- **realm 删除**：`ssoRealm.groovy` 从插件目录移除（服务器备份 `.v1.bak`），插件 reload 卸载。

## 关键配置

中台 config 新增 `oauth_client_id`、`oauth_client_secret`、`oauth_access_ttl`（见 `sso-middleware/config.json`）。

Artifactory OAuth Provider（UI 手工配）：Provider Type=OpenID、Name=`CAS 统一登录`、Client ID=`artifactory-sso`、Secret=`<REPLACE_WITH_STRONG_SECRET>`、Auth/Token/API 三 URL 指向中台。全局开 Enable OAuth + Auto Create Users，取消 Disable Basic Authentication 保留密码兜底。

详见 `docs/部署和使用手册.md` 第 6/7 节、`docs/设计文档.md` 第 8 节。

## 四个踩坑（部署必读）

1. **redirect_uri 无尾部斜杠**：Artifactory 真实传 `.../loginResponse`（无 `/`），中台白名单必须无斜杠，否则 400。
2. **id_token 强制**：token 响应缺 id_token → `Received invalid OAuth2 response body`；必须三段 JWT、payload 含 sub/email。
3. **JVM 信任自签证书**：Artifactory 后端调中台 HTTPS 端点，自带 JVM 不信任 nginx 自签证书 → `SSLHandshakeException`；需 keytool 导入 cacerts + 重启 Artifactory（Artifactory 升级后要重做）。
4. **state mismatch（登出后再登录）**：Artifactory 的 `loginResponse` 校验"请求 state"与"`oauth_state` Cookie 中的 state"。中台自拼 authorize URL（自生成 state）时浏览器无该 Cookie → `No Cookies were sent` / `OAuth state mismatch`，**登出后重新登录必现**。修复：全自动跳改为中台服务端调 `loginRequestPlatform`，透传其 `oauth_state` Cookie + 302 到它返回的 authorize URL（日志 `oauth_start_ok`），与点按钮走同一原生链路。

另：**已存在的本地用户禁止 OAuth 自动绑定**（`Binding token to existing user ... only through the user profile page`），迁移时需在 profile 页绑定或删旧账号；全新用户 Auto Create 正常。

## 验证记录（2026-11-17，全部通过）

- OAuth 三端点：authorize 302 / code 一次性 / client_secret 校验 / 白名单拒绝 evil redirect；
- 全新用户端到端登录：REFRESHTOKEN 下发、`/ui/` 200、user1 自动建号；
- 登出闭环：TGC 1→0，链 `/sso/logout → CAS/logout → / → /sso → authorize → CAS/login` 全程 302；
- 全自动跳、备选页 200、REST API basic auth 200、realm 卸载、sub_filter 仅登出注入——全部通过；
- **登出后重新登录（state 修复回归）**：经 `loginRequestPlatform` 原生发起，种 oauth_state Cookie、无 oauthMessage、REFRESHTOKEN 下发、`/ui/` 200；
- 死代码清理后重新编译部署，全链路回归通过；
- **login-related 清理**：删中台 `/sso/login-related` + nginx loginRelatedData 伪造反代，页面不再出现多余 "SAML SSO" 按钮（原生 loginRelatedData 返回 404/仅 canRememberMe），完整登录登出闭环回归通过；
- **安全 review + 加固**：redirect_uri 精确校验（拒 evil 域/@userinfo/路径穿越）、client 凭据 fail-closed、后台清理防内存增长、state 日志脱敏（state_fp）、userinfo 仅 Bearer、XFP 固定 https——全部验证生效，登录链路无回归。

## 安全加固清单（2026-11-17 第二轮）

做了对抗性安全 review 并修复可直接在代码/配置层处理的问题：

- **已修**：redirect_uri 用 URL 解析精确校验（原 `HasPrefix` 可被路径穿越绕过）；client_id/secret 启动必填 + 无条件校验（原漏配会 fail-open）；过期会话/授权码/限流记录后台清理（原无清理会内存增长）；state 日志改 SHA256 指纹；userinfo 只收 Bearer header；nginx XFP 固定 https；删除死代码 `sessionInfo`/`parseJWT`。
- **上线前必须处理**（见 `docs/部署和使用手册.md` 第 6 节）：① `cas_tls_verify=false` 改 true（MITM 可伪造 CAS 响应冒充任意用户，最高风险）；② 更换演示 client_secret；③ 处理 v1.x 老用户绑定。
- **建议加固**：中台改非 root 运行、授权码绑定 redirect_uri、安全头全覆盖、CAS systemd 托管。

## 登出后重新登录 state mismatch 根治（2026-11-17 追加）

第二个 state mismatch 根因（与早期"中台自拼 URL"不同）已定位并修复：

- **现象**：正常登录没问题；点右上角登出、CAS 重新登录后报 `OAuth state mismatch`。
- **根因**：`loginRequestPlatform` 种的 `oauth_state` Cookie 是**覆盖式**的（states map 每次只留最新 state，已实测）。登出时 CAS 回跳根路径 → nginx `location = /` 判无 REFRESHTOKEN → 302 `/ui/` 备选登录页 → 前端 JS 调一次 `loginRequestPlatform`；同时 nginx 全自动跳又调一次 → 两次覆盖。用户用第一次的 state 完成 CAS 登录，回调时 Cookie 已是第二次的 state → mismatch。日志证据：request state `108884...` vs cookie state `546871...`（两个不同值）。
- **修复**：`post_logout_url` 派生默认值由根路径改为 `<base>/sso`（`main.go` loadConfig）。CAS 清 TGC 后直接回 `/sso` → 中台全自动跳一次，不经过 `/ui/` 备选页，全程只调一次 `loginRequestPlatform`。config 可用 `post_logout_url` 显式覆盖，但必须保持 `<base>/sso`。
- **验证**：登出链 302 `/sso/logout → CAS/logout?service=/sso → /sso → authorize(一次) → CAS login`，不经过 `/ui/login/`、TGC 清 0；重新登录 REFRESHTOKEN 下发、无 oauthMessage、`/ui/` 200；修复后无新增 mismatch 日志（最后一条停在修复前 10:01:59 UTC）。
- **排错要点**：见 `docs/设计文档.md` 第 9 节（两个独立根因：中台自拼 URL / 一次登录两次调用）。

## 横向扩展支持（2026-11-17 追加）

架构支持"统一域名 + LB 后挂多节点，每节点各跑 nginx + 中台 + Artifactory"：

- **OAuth 状态全无状态化**：`oauthSess[sid]`（编码 redirect_uri+state，5 分钟）与 `oauthCode[code]`（编码 username，60 秒）改为 HMAC 自包含令牌，删除进程内 map/mutex；access_token/userinfo 本就无状态。LB 把同一次登录的 authorize/回调/token/userinfo 分到任意节点都能处理，无需会话粘滞。
- **关键修复**：unseal 验签曾错误复用 `verifySig`（后者先解码 raw，与 seal 的"对 payloadB64 原文签名"不对称），导致所有自包含令牌解签失败。已改为直接对 payloadB64 原文验签 + `hmac.Equal`。单元测试 `stateless_test.go` 覆盖跨节点 seal/unseal、篡改/过期/异密钥拒绝。
- **部署约束**：所有节点必须分发同一把 `hmac.key`（≥32 字节），否则跨节点验签失败。限流按节点独立（总容量 N× 单节点）。
- **权衡**：无状态 code 在 60s 内理论可重复兑换（需 client_secret + HTTPS，且仍是同一用户，无法提权）；严格一次性需 Redis 共享状态（备选方案）。
- **已验证**：两实例（9000/9001）交叉流程 authorize→A、回调→B、token→A、userinfo→B 全链路成功；单节点与单元测试均通过。

## 归档内容

`sso-middleware/`（main.go/config/artifactory.conf/go.mod/service/snippets/stateless_test.go）、`docs/`（设计文档 + 用户手册）、本 VERSION.md。

## 同名账号绑定限制调研（2026-11-17 第七轮，仅文档，未改代码）

用户问"其他 realm 的同名用户 OAuth 登不了有没有解"。查 JFrog 官方文档 + GitHub issue #1856 + 生产日志，结论：

- 报错 `Binding token to existing user: '<user>' ... only through the user profile page`。Artifactory 三种判断：不存在→Auto Create；存在且已绑定本 Provider→放行；存在但未绑定→拒绝（安全策略，中台/CAS 无法绕过）。生产日志确有 user1 该报错；当前版本 7.71.8（低于 7.80）。
- 四种方案：① 删除旧账号→Auto Create→恢复权限（issue 验证有效，user1 即由此修复，代价是丢权限需导出恢复）；② 转 internal + Profile 页绑定（官方仅支持 internal realm 且有内部密码）——**实测** admin API `PUT /artifactory/api/security/users/casuser` 可把 realm=sso 改为 internal 并补密码，密码登录 200，但 OAuth 仍报同样错，因缺 Profile 里 "Click to bind" 一步，且该绑定无 REST API，只能逐用户 UI 操作；③ 中台给用户名加命名空间（cas-user1 形式）从源头避开同名，需改中台代码，用户选择暂不采用；④ 升级 7.80+ 按 email 自动配对，但官方文档列在 JFrog Cloud，自建版不确定，不为此升级。
- 迁移排查线索：`access_users_custom_data` 里 `authinfo.` 开头的 PropKEY 要与当前 OAuth configuration 的 key 一致。Artifactory `realm` 字段只读，sso→internal 可改，改不回去。
- 用户决策：冲突账号是旧版 SSO/realm 遗留（如 casuser，realm=sso + internalPasswordDisabled=true）；不改中台代码，只把方案和限制写进文档。
- 文档：用户手册新增第 5 节「同名账号登录不了的问题」（5.1 现象原因 / 5.2 四种方式 / 5.3 建议），修正"profile 页绑定"的过时说法；设计文档 10.1 同步。测试账号 casuser 已尽量恢复（realm 因只读停在 internal，但 internalPasswordDisabled=true 且无有效密码，等同原不可登录状态）。

## 登出 state mismatch 第三根因：多标签页 SPA 污染（2026-11-17 第六轮）

用户反馈登出再登录仍报 `OAuth state mismatch`，日志时间 20:11:07/20:11:32（前两轮修复后）。nginx 时序揭示与之前不同的根因：

- **根因**：用户浏览器其他标签页的 Artifactory SPA 在后台轮询 `auth/current`，检测未登录后自动调 `loginRequestPlatform`（nginx 日志 20:11:01→02 见 `auth/current ×2` + `loginRequestPlatform`），把 `oauth_state` Cookie 覆盖成新 state。中台全自动跳种的 state S1 被 SPA 的 S2 覆盖，CAS 回调带 S1、cookie 是 S2 → mismatch。即使回跳 `/sso`（第二轮修复）也躲不开——污染发生在 CAS 停留期间，不在回跳路径上，且 curl 模拟不执行 JS，所以前两轮 curl 验证都漏掉了。
- **修复**：`handleSSO` 签发 code 前调用新增的 `fixOAuthStateCookie`：读浏览器 `oauth_state` Cookie（base64 JSON `{"userToken":..,"states":{id:name}}`），保留 userToken，把 states 重写为只含本次 stateId 一项，经 302 的 Set-Cookie 写回。Cookie 缺失/格式异常时静默跳过。通用兜底，不依赖标签页状态。
- **验证**：新增单测 `TestFixOAuthStateCookie`（模拟污染 Cookie，校验纠正后 states 只剩当前 state、userToken 保留）。实测完整污染场景"中台种 S1 → 再调 loginRequestPlatform 种 S2 → CAS 登录 → 回调 → 中台纠正 → loginResponse"：无 oauthMessage、REFRESHTOKEN 下发、/ui/ 200。修复部署后（20:14）至 20:22 多次登录无新增 mismatch（最后一条停在 20:11:32）。
- 设计文档新增 6.6 节与排错要点③；加回 `appLogger.Debug` 方法（fixOAuthStateCookie 调试日志有调用）。

## nginx 优化 / 邮箱属性 / 手册改写（2026-11-17 第五轮）

**nginx（对照 `/etc/nginx/conf.d/artifactory.conf.bak` 官方推荐）**：
- `snippets/sso-proxy.conf` 的 `X-Forwarded-For` 由 `$remote_addr` 改为官方推荐的 `$proxy_add_x_forwarded_for`（保留上游 LB 传来的 XFF 并追加本跳地址）；此前所有 UI location 与 `location /` 已是该写法，现中台反代也一致。HA+LB 下中台 `clientIP()` 才能取到真实客户端 IP，避免所有用户共用一个限流桶。
- 按官方模板补 `client_max_body_size 0`（不限制请求体，制品上传可能很大）与 `chunked_transfer_encoding on`。
- 安全响应头 `X-Content-Type-Options` / `Strict-Transport-Security` 由 `location /` 提到 server 级，覆盖含 `/sso*` 与登录页的全部路径（已验证 `/sso/health` 返回这两个头）。
- 保留当前更安全的写法：TLS 仅 1.2/1.3（官方模板含 TLSv1/1.1）、`X-Forwarded-Proto` 与 `X-JFrog-Override-Base-Url` 固定 https（防客户端伪造降级）。`nginx -t` 通过，已 reload。

**用户邮箱（CAS 属性 → 中台 → Artifactory，全链路可用）**：
- CAS 侧：在 `/etc/cas/users/file.json` 给 user1 加 `mail=user@example.com`；在 service 注册 `artifactory-sso-100.json` 加 `ReturnAllowedAttributeReleasePolicy` 放行 `mail/firstName/lastName`；两处路径（`/etc/cas/services` 与 overlay src）都更新，rebuild + 重启 CAS（备份 `.bak-sso-email`）。实测 `serviceValidate` 已返回 `<cas:mail>user@example.com</cas:mail>`。
- 中台：Config 新增 `cas_email_attributes`（逗号分隔候选字段名，默认 `mail,email,userPrincipalName,user_email`，大小写不敏感）；`casServiceResponse` 解析 `<cas:attributes>` 下任意字段（XMLName.Local 取字段名）；`validateTicket` 返回 username+email；授权码/access_token（payload 从 3 段扩为 4 段，email 用 base64url）/id_token/userinfo 全程携带真实 email；CAS 无邮箱时退回 `用户名@artifactory.local`；parseTokenPayload 兼容旧 3 段令牌。
- 新增单测 `TestTokenCarriesEmail`、`TestEmailFromCASConfigurable`（客户字段名特殊/候选不匹配）。端到端验证 id_token 与 userinfo 的 email 均为 `user@example.com`。
- 字段兼容性：客户 CAS 字段名不同只需改 config 的 `cas_email_attributes`，不改代码。

**用户手册改写**：去掉模板化表格与 AI 腔调，改为自然、精简的叙述文风；邮箱章节按最新实现重写（来源、字段名可配置、CAS 侧配置）。

## 文档合并与代码清理（2026-11-17 第四轮）

- **文档合并**：`docs/使用文档.md` + `docs/功能说明.md` 合并为单一 `docs/部署和使用手册.md`——纯用户视角（是什么/支持什么/怎么用/邮箱说明/限制/上线待办/HA 部署），去掉内部推理与排错过程。运维命令、日志事件表、排错要点并入 `docs/设计文档.md` 第 9 节。
- **用户邮箱说明**：实测 CAS `serviceValidate` 只返回 `<cas:user>` + 认证元数据（credentialType/clientIp/authenticationDate 等），**无邮箱字段**——测试 CAS 用静态用户（`user1::password`）本身无邮箱属性，中台 `email` 是占位值 `user@artifactory.local`。手册第 4 节写明通过 CAS JSON 属性仓库或 LDAP `mail` 属性 + service `attributeReleasePolicy` 释放后，CAS 返回 `<cas:mail>`，中台解析即可写入真实邮箱（需同步增强中台代码）。
- **代码清理**：删除无调用的 `appLogger.Debug` 方法、`startOAuth` 匿名结构体里未读的 `Name`/`Type` 字段。保留的 Config 字段均有读取（含 JSON tag 派生的 service_url/post_logout_url）。
- **HA review 确认**：无状态设计可多节点；硬约束=同 hmac.key + config 语义一致 + NTP 时钟同步（code 60s）+ CAS service 注册。新增提醒：nginx `X-Forwarded-For=$remote_addr` 在 LB 场景会取到 LB IP 导致限流失真，需按实际 LB 配 `set_real_ip_from`/`real_ip_header`。

- 不含密钥（`hmac.key`）、不含二进制（源码已验证可交叉编译）；
- realm 插件不在归档内（v2.0.0 已删除，回滚用服务器 `.v1.bak` 或 v1.1.0 归档）；
- 回滚 v1.x 需用对应版本 config（字段不同）+ 恢复 realm 插件 + 恢复文案 sub_filter。

## 遗留

1. CAS 非 systemd 托管，机器重启后需手动 `nohup ./gradlew run -Pvalidate=false`。
2. CAS 侧 `cas_tls_verify=false`，上线收紧改 `true` + 信任 CAS 证书。
3. Artifactory 升级会替换自带 JDK，需重新导入 nginx 自签证书。
