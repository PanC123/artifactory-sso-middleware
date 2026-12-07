# Artifactory SSO Middleware

[![Go](https://img.shields.io/badge/Go-1.20%2B-00ADD8?logo=go)](https://go.dev/)
[![Artifactory](https://img.shields.io/badge/Artifactory-6.x%20%7C%207.x-41B8F5)](https://jfrog.com/artifactory/)
[![CAS](https://img.shields.io/badge/CAS-2.0-serviceValidate-8A2BE2)](https://apereo.github.io/cas/)
[![License](https://img.shields.io/badge/License-MIT-green.svg)](LICENSE)

> 让 Artifactory 通过原生 SSO 对接 CAS，无需修改前端磁盘文件。
> Bridge Artifactory native SSO with CAS — no vendor frontend files patched.

**中文** | [English](#english)

---

## 简介 / Overview

本项目提供一个轻量 Go 中间件，作为 Artifactory 与企业 CAS 之间的认证桥接层。中间件伪装成 Artifactory 原生支持的认证协议 Provider（OIDC Provider / SAML IdP / Realm），浏览器端与 Artifactory 的认证链保持原生，所有定制集中在服务端与 nginx 配置层。

A lightweight Go middleware that bridges Artifactory and enterprise CAS. It impersonates an authentication provider that Artifactory natively supports (OIDC Provider / SAML IdP / Realm), keeping the browser-to-Artifactory chain native. All customization lives in the middleware and nginx configuration.

**核心设计 / Key design**

- 零前端侵入（推荐方案）：升级 Artifactory 无需重装补丁 / No frontend patching for recommended schemes
- 中台无状态：自包含签名令牌，支持多节点 LB / Stateless middleware, safe behind a load balancer
- 单一入口：nginx 统一域名，中台与 CAS 交互均在服务端 / Single entry point, server-side CAS calls
- 全链路可观测：DEBUG 级记录完整请求/响应，错误页展示失败环节 / Full-chain observability in DEBUG mode

---

## 方案对比 / Schemes

| 方案 / Scheme | 目录 / Directory | Artifactory | 插件 / Plugin | 前端改动 / Frontend patch | 推荐度 / Recommended |
|---|---|---|---|---|---|
| SAML（7.x） | [`sso-middleware-saml/`](sso-middleware-saml/) | 7.x | 无 / None | 无 / None | ⭐⭐⭐ 首选 |
| SAML（6.x） | [`sso-middleware-saml_v6/`](sso-middleware-saml_v6/) | 6.x | 无 / None | 无 / None | ⭐⭐⭐ 6.x 首选 |
| OAuth / OIDC | [`sso-middleware-oauth/`](sso-middleware-oauth/) | 7.x | 无 / None | 无 / None | ⭐⭐ 备选 |
| Realm 插件 | [`sso-middleware-realm/`](sso-middleware-realm/) | 7.x | Groovy realm | 有 / Yes | ⭐ 历史参考 / Legacy |

**选型建议 / Selection guide**

- 新部署优先 SAML：标准协议、强制验签、安全性最好 / Prefer SAML for new deployments: standard protocol, signature verification, best security
- OAuth 配置更简单，但依赖 Artifactory 内部端点且 `id_token` 不验签 / OAuth is simpler but relies on internal endpoints and does not verify `id_token`
- Realm 方案需改前端 JS，升级兼容性差，仅作历史参考 / Realm requires frontend JS patching and breaks on upgrades — legacy only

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
    │                       └── 签发令牌 / sign token
    └── /*            → Artifactory (8081/8082)
                            │
                            └── 原生 SSO 验证 / native SSO verification
```

登录链 / Login flow:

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
# 编辑 public_base_url / cas_* / saml_* 等字段
# Edit public_base_url / cas_* / saml_* fields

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

### Overview

A lightweight Go middleware bridging Artifactory and enterprise CAS. It impersonates an authentication provider Artifactory natively supports (OIDC Provider / SAML IdP / Realm), keeping the browser-to-Artifactory chain native. Recommended schemes require zero frontend patching.

### Schemes

- **SAML 7.x** (`sso-middleware-saml/`) — standard protocol, signed assertions, recommended
- **SAML 6.x** (`sso-middleware-saml_v6/`) — Artifactory 6.x variant, end-to-end verified on 6.23.7
- **OAuth/OIDC** (`sso-middleware-oauth/`) — simpler setup, no `id_token` verification
- **Realm** (`sso-middleware-realm/`) — legacy, requires frontend JS patching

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
