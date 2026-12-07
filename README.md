# Artifactory SSO Middleware

[![Go](https://img.shields.io/badge/Go-1.20%2B-00ADD8?logo=go)](https://go.dev/)
[![Artifactory](https://img.shields.io/badge/Artifactory-6.x%20%7C%207.x-41B8F5)](https://jfrog.com/artifactory/)
[![CAS](https://img.shields.io/badge/CAS-2.0-serviceValidate-8A2BE2)](https://apereo.github.io/cas/)
[![License](https://img.shields.io/badge/License-MIT-green.svg)](LICENSE)

> 用一套可定制的安全登录流程替换 Artifactory 的 realm 插件；对接任意后端 CAS，只需按对方的协议规范配置。
> Replace Artifactory realm plugins with one configurable, secure login flow — adapt to any backend CAS by following its protocol spec.

**中文** | [English](#english)

---

## 为什么做这个项目 / Why

Artifactory 对接企业 CAS，过去的常见做法是装一个自定义 realm 插件，再改前端 JS、用 `sub_filter` 注入按钮和登出跳转。这套做法能跑，但代价很重：

- 插件和前端补丁在 Artifactory 升级后容易失效，每次升级都要重新校验；
- 认证逻辑散落在 Groovy 脚本、前端 JS 和 nginx 三处，安全边界模糊、排查困难；
- 每接一家 CAS 就要改一遍代码，难以复用。

本项目换了一种思路：**彻底不用 realm 插件**。在 Artifactory 前面放一层轻量 Go 服务，由它完成 CAS 对接和票据校验，再用 Artifactory 自己支持的认证协议把用户送进去。要适配新的 CAS 环境，绝大多数情况只改配置——按客户的协议规范填好端点、字段和返回格式即可。

Instead of a Groovy realm plugin plus patched frontend JS, this project puts a small Go service in front of Artifactory. It handles CAS integration and ticket validation, then hands the user to Artifactory through protocols Artifactory already understands. Adapting to a new CAS is mostly a config change: fill in its endpoints, attributes and response format per that site's spec.

---

## 核心能力 / What it does

- **弃用 realm 插件 / No realm plugin**：不装 Groovy、不改前端磁盘文件，Artifactory 升级无需重装补丁。
- **安全的登录流程 / Secure login flow**：票据一次性校验、state 防重放、断言/令牌签名、请求限流、CAS TLS 校验可配。
- **灵活对接各类 CAS / Adapts to any CAS**：验证端点、属性字段、返回格式（原生 XML 或 JSON 包裹的 XML）、TLS/CA 全部配置化——按客户 CAS 协议规范定制，无需改代码。
- **无状态、可横扩 / Stateless**：自包含签名令牌，多节点负载均衡下无需共享会话。
- **全链路可观测 / Observable**：DEBUG 级记录完整请求/响应，错误页只显示失败环节，并常驻显示 Build commit 与日志级别，便于确认部署是否生效。

---

## 方案对比 / Schemes

不同 Artifactory 版本走不同的接入协议，四套方案共用同一套 CAS 对接逻辑。

| 方案 / Scheme | 目录 / Directory | Artifactory | 接入方式 / Integration | 推荐度 / Recommended |
|---|---|---|---|---|
| SAML（7.x） | [`sso-middleware-saml/`](sso-middleware-saml/) | 7.x | SAML 2.0 IdP，断言验签 | ⭐⭐⭐ 首选 |
| SAML（6.x） | [`sso-middleware-saml_v6/`](sso-middleware-saml_v6/) | 6.x | SAML 2.0 IdP（6.23.7 适配） | ⭐⭐⭐ 6.x 首选 |
| OAuth / OIDC | [`sso-middleware-oauth/`](sso-middleware-oauth/) | 7.x | OIDC Provider | ⭐⭐ 备选 |
| Realm 插件 | [`sso-middleware-realm/`](sso-middleware-realm/) | 7.x | Groovy realm + 前端补丁 | ⭐ 历史参考 / Legacy |

**怎么选 / Which to pick**

- 新部署优先 SAML：标准协议、强制验签、升级免补丁。/ Prefer SAML for new deployments: standard protocol, signed assertions, upgrade-safe.
- OAuth 配置更简单，但依赖 Artifactory 内部端点，且 `id_token` 不验签。/ OAuth is simpler but relies on internal endpoints and does not verify `id_token`.
- Realm 方案只是历史参考——它正是本项目要替换掉的那类实现。/ Realm is kept only as a reference — it is exactly the kind of implementation this project replaces.

---

## 架构 / Architecture

```text
浏览器 / Browser
    │
    ▼
nginx (统一域名 / single domain)
    ├── /sso/*        → SSO Middleware (127.0.0.1:9002)
    │                       │
    │                       ├── serviceValidate ──► CAS Server
    │                       └── 校验票据、签发断言/令牌
    └── /*            → Artifactory (8081/8082)
                            └── 由自带认证协议完成登录
```

登录链（以 SAML 为例）/ Login flow (SAML):

```text
Browser → Artifactory → /sso/saml/sso (middleware) → CAS login
        ← signed SAML Response ← ticket validation ← CAS
        → Artifactory ACS → session established
```

---

## 快速开始 / Quick start

```bash
# 1. 克隆 / Clone
git clone https://github.com/PanC123/artifactory-sso-middleware.git
cd artifactory-sso-middleware

# 2. 选一个方案，这里以 SAML 7.x 为例 / Pick a scheme (SAML 7.x here)
cd sso-middleware-saml

# 3. 生成密钥 / Generate keys
openssl rand -hex 32 > /etc/sso-middleware/hmac.key
openssl req -x509 -newkey rsa:2048 -keyout saml.key -out saml.crt \
  -days 3650 -nodes -subj "/CN=artifactory-sso-idp"

# 4. 配置（模板在 secrets/）/ Configure (template in secrets/)
cp secrets/config.json.example /etc/sso-middleware/config.json
# 按客户 CAS 协议规范填 public_base_url / cas_* / saml_* 等字段
# Fill public_base_url / cas_* / saml_* per your CAS spec

# 5. 编译部署 / Build and deploy
cd sso-middleware
go test ./...
go build -o sso-middleware .
install -m 755 sso-middleware /opt/sso-middleware/sso-middleware
install -m 644 sso-middleware.service /etc/systemd/system/
systemctl enable --now sso-middleware

# 6. 配置 nginx（见方案部署手册）/ Configure nginx (see scheme's deployment guide)
```

完整步骤见各方案的[部署和使用手册](sso-middleware-saml/docs/部署和使用手册.md)。
See each scheme's [deployment guide](sso-middleware-saml/docs/部署和使用手册.md) for full steps.

---

## 文档 / Documentation

| 文档 / Document | 说明 / Description |
|---|---|
| [共享约定](docs/CONVENTIONS.md) / Conventions | 部署拓扑、nginx、日志、打包策略 / Topology, nginx, logging, packaging |
| [安全须知](docs/SECURITY.md) / Security | 上线前必读、各方案风险 / Must-read before production, per-scheme risks |
| [CAS 接口规范](docs/CAS-API.md) / CAS API | CAS 2.0 端点与返回格式 / CAS 2.0 endpoints and response format |
| [贡献指南](CONTRIBUTING.md) / Contributing | 如何贡献代码与文档 / How to contribute |
| [更新日志](CHANGELOG.md) / Changelog | 版本演进 / Version history |

每个方案目录内含设计文档、部署手册、API 说明（中英双语）。
Each scheme directory contains design, deployment, and API docs (bilingual).

---

## 打包 / Packaging

```bash
./build-dist.sh              # 增量打包 / incremental build
./build-dist.sh --all        # 全部模块 / all modules
./build-dist.sh saml         # 指定模块 / specific module
cd dist/sso-middleware-saml && shasum -c sso-middleware.sha256
```

产物仅含静态二进制与 SHA256 校验文件，不入库。详见[共享约定](docs/CONVENTIONS.md)。
Artifacts contain only static binaries and SHA256 checksums, gitignored. See [Conventions](docs/CONVENTIONS.md).

---

## 安全 / Security

- 所有配置模板中的密钥、密码、域名均为占位符 / All credentials and domains in templates are placeholders
- 私钥、证书绝不入库 / Private keys and certificates are never committed
- 生产环境必须开启 CAS TLS 校验、替换示例密钥 / Enable CAS TLS verification and replace sample secrets in production

详见[安全须知](docs/SECURITY.md)。See [SECURITY.md](docs/SECURITY.md).

---

## License

MIT — 详见 [LICENSE](LICENSE)。

---

<a name="english"></a>

## English

### Why

The usual way to connect Artifactory to enterprise CAS is a custom realm plugin plus patched frontend JS. It works, but breaks on upgrades, scatters auth logic across Groovy, JavaScript and nginx, and needs a code change for every new CAS.

This project drops the realm plugin entirely. A small Go service handles CAS integration and ticket validation, then hands the user to Artifactory via a protocol it already supports. Adapting to a new CAS is mostly configuration — endpoints, attributes and response format per that site's spec.

### What it does

- **No realm plugin** — no Groovy, no frontend patching, upgrade-safe.
- **Secure login flow** — one-time ticket validation, state replay protection, signed assertions/tokens, rate limiting, configurable CAS TLS verification.
- **Adapts to any CAS** — validation endpoint, attribute names, response format (plain XML or JSON-wrapped XML) and TLS/CA are all configurable per the customer's CAS spec.
- **Stateless** — self-contained signed tokens, safe behind a load balancer.
- **Observable** — DEBUG-level full request/response dumps, an error page showing only the failing step, and an always-on Build commit + log level so you can confirm a deployment took effect.

### Schemes

- **SAML 7.x** (`sso-middleware-saml/`) — standard protocol, signed assertions, recommended
- **SAML 6.x** (`sso-middleware-saml_v6/`) — Artifactory 6.x variant, end-to-end verified on 6.23.7
- **OAuth/OIDC** (`sso-middleware-oauth/`) — simpler setup, no `id_token` verification
- **Realm** (`sso-middleware-realm/`) — legacy reference, the approach this project replaces

### Quick start

```bash
git clone https://github.com/PanC123/artifactory-sso-middleware.git
cd artifactory-sso-middleware/sso-middleware-saml/sso-middleware
go test ./... && go build -o sso-middleware .
```

See each scheme's deployment guide for configuration and nginx setup.

### Documentation

- [Conventions](docs/CONVENTIONS.md) — topology, nginx, logging, packaging
- [Security](docs/SECURITY.md) — production checklist and per-scheme risks
- [CAS API](docs/CAS-API.md) — CAS 2.0 endpoints and response format
- [Contributing](CONTRIBUTING.md) — contribution guidelines
- [Changelog](CHANGELOG.md) — version history

### License

MIT. See [LICENSE](LICENSE).
