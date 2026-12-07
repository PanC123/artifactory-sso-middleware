# 共享约定 / Shared Conventions

**中文** | [English](#english)

所有方案共用的部署约定。各方案实现细节见对应方案目录。
Shared deployment conventions. Scheme-specific details live in each scheme directory.

---

## 中文

### 部署拓扑

浏览器 → nginx（统一域名 `https://artifactory.example.com`）→ SSO 中台（127.0.0.1 回环）+ Artifactory（8081/8082）。外部只暴露一个域名，中台与 CAS 的交互都在服务端。

### nginx

- 中台端点统一挂 `/sso` 前缀，一条 `location ^~ /sso` 完整反代到中台端口
- 公共头用独立 snippet（Host、X-Real-IP、X-Forwarded-For、X-Forwarded-Proto、Cookie）
- `X-Real-IP` 用 `$remote_addr`（nginx 覆盖，客户端不可伪造），供中台限流使用
- 不在 nginx 用 `proxy_set_header X-JFrog-Art-Api ""` 清空伪造头，会连带清掉合法 API Key，交给 Artifactory 自己校验拒绝
- `location /` 必须保留 Artifactory 原始完整写法（proxy_cookie_path 等），否则 `/ui/api/v1/*` 会 404

### 登录态判断

nginx 用 map 判断 Cookie 里 `REFRESHTOKEN` 是否存在：无则 302 到中台的全自动跳入口，有则放行。REST API 鉴权仍由 Artifactory 负责。

### CAS 集成

- 中台调 CAS `serviceValidate`（CAS 2.0）验票，ticket 一次性
- 测试环境可用自签证书；生产必须校验证书（见 SECURITY.md）
- 邮箱属性按候选字段名（mail / email / userPrincipalName 等）依次取第一个非空值

### 登出

前端 XHR 调 Artifactory logout 清本地会话，随后主导航到中台 `/sso/logout`，中台 302 到 CAS logout 清 TGC，CAS 回跳到全自动跳入口。一次点击清两端会话。

**核心约束**：清 CAS TGC 必须由浏览器主导航（`window.location.assign`）访问，XHR 跨域重定向会被 CORS 拦截。

### 日志

中台按 `log_file_path` 配置由**应用自己写日志文件**（兼容 CentOS 7 systemd 219，不依赖 `append:` 语法）；未配则写 stdout 由 journald 收集。logrotate 每日切割保留 30 天（`copytruncate` 无需重启服务）。四级 DEBUG/INFO/WARN/ERROR，`log_level` 控制阈值。DEBUG 级记录所有出站 HTTP 完整请求/响应（敏感头脱敏、body 上限 64KB）。事件带 `rid` 请求 ID，敏感字段（state/ticket）指纹化。

### 多节点

统一域名 + LB 后挂多节点，每节点各跑 nginx + 中台 + Artifactory。中台状态全自包含（签名令牌），无内存会话，任意节点可处理回调。前提是所有节点分发同一份密钥。

### 打包策略

```bash
./build-dist.sh              # 增量：只打代码有改动的模块
./build-dist.sh --all        # 强制全打
./build-dist.sh saml         # 只打指定模块
cd dist/sso-middleware-saml && shasum -c sso-middleware.sha256
```

产物在 `dist/`，**不入库**。每个模块目录只放 `sso-middleware` 二进制 + `sso-middleware.sha256`。`dist/.baseline` 记录上次全量打包的 commit，脚本据此判断增量。

---

<a name="english"></a>

## English

### Topology

Browser → nginx (single domain `https://artifactory.example.com`) → SSO middleware (127.0.0.1 loopback) + Artifactory (8081/8082). Only one domain is exposed externally; all CAS interaction happens server-side.

### nginx

- Middleware endpoints live under `/sso`; one `location ^~ /sso` proxies to the middleware port
- Common headers via a shared snippet (Host, X-Real-IP, X-Forwarded-For, X-Forwarded-Proto, Cookie)
- `X-Real-IP` uses `$remote_addr` (nginx-set, not client-forgeable) for rate limiting
- Do not clear `X-JFrog-Art-Api` in nginx — it also clears legitimate API keys; let Artifactory reject forged ones
- Keep nginx `location /` in Artifactory's original form (proxy_cookie_path etc.), or `/ui/api/v1/*` returns 404

### Session check

nginx uses a map on the `REFRESHTOKEN` cookie: absent → 302 to the middleware auto-login entry; present → pass through. REST API auth remains Artifactory's responsibility.

### CAS integration

- Middleware calls CAS `serviceValidate` (CAS 2.0); tickets are single-use
- Self-signed certs are acceptable in testing; production must verify certificates (see SECURITY.md)
- Email attribute is taken from the first non-empty candidate (mail / email / userPrincipalName, etc.)

### Logout

Frontend XHR clears the Artifactory session, then a main navigation visits `/sso/logout`; the middleware 302s to CAS logout to clear TGC, and CAS redirects back to the auto-login entry. One click clears both sessions.

**Key constraint**: clearing CAS TGC requires a browser main navigation; XHR cross-origin redirects are blocked by CORS.

### Logging

With `log_file_path`, the **application writes the log file itself** (compatible with CentOS 7 systemd 219, no `append:` dependency); otherwise it writes stdout for journald. logrotate rotates daily, keeps 30 days, uses `copytruncate` (no restart needed). Levels: DEBUG/INFO/WARN/ERROR. DEBUG dumps full outbound HTTP request/response (sensitive headers redacted, 64KB body cap). Events carry `rid`; sensitive fields (state/ticket) are fingerprinted.

### Multi-node

Single domain + LB with multiple nodes, each running nginx + middleware + Artifactory. Middleware state is fully self-contained (signed tokens), no in-memory sessions — any node can handle a callback. All nodes must share the same keys.

### Packaging

See the Chinese section above for commands. Artifacts live in `dist/` and are **gitignored**: only the binary and SHA256 checksum per module. `dist/.baseline` records the last full-build commit for incremental detection.
