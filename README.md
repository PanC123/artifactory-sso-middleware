# Artifactory SSO 中台

Artifactory 接入企业 CAS 单点登录的 SSO 中台实现。四个方案按目录区分，各自独立、互不干扰，统一在 `master` 分支维护。版本通过 git tag 管理，不在文档里标注版本号。

## 四个方案

| 目录 | 方案 | 说明 |
|---|---|---|
| `sso-middleware-realm/` | Realm 插件 | Artifactory 自定义 Groovy realm 插件验 HMAC，中台签令牌。前端有改动，升级兼容性差 |
| `sso-middleware-oauth/` | OAuth 中转 | 中台伪装 OIDC Provider，Artifactory 用原生 OAuth SSO 对接，零插件。id_token 不验签 |
| `sso-middleware-saml/` | SAML 中转 | 中台伪装 SAML 2.0 IdP，Artifactory 用原生 SAML SSO 对接，零插件。签名用 X.509 + exclusive c14n（Artifactory 7.x） |
| `sso-middleware-saml_v6/` | SAML 中转（6.x） | saml 方案的 Artifactory 6.x 适配版，6.23.7 端到端实测通过；差异见该目录 VERSION.md |

三个方案的核心思路一致：**中台伪装成 Artifactory 原生支持的认证协议 Provider，后端桥接 CAS**，浏览器端与 Artifactory 认证链保持原生，不侵入前端磁盘文件。

## 目录结构

```
.
├── docs/                      公共文档（CAS 接口规范、安全须知、共享约定）
├── build-dist.sh              dist 打包脚本（增量判定 + shasum，产物不入库）
├── dist/                      打包产物（本地生成，gitignore；详见 docs/CONVENTIONS.md）
├── sso-middleware-realm/      Realm 插件方案（完整快照）
├── sso-middleware-oauth/      OAuth 中转方案（完整快照）
└── sso-middleware-saml/       SAML 中转方案（完整快照）

每个方案目录内：
├── sso-middleware/            中台源码（Go）与配置模板
├── docs/                      该方案的设计文档、部署和使用手册、API 接口设计与返回
├── secrets/                   配置模板（真实密钥不入库）
├── README.md / VERSION.md     方案说明、版本特性、验证结论、踩坑记录
└── SECURITY.md / CONVENTIONS.md
```

## 选型建议

新部署建议用 **SAML** 或 **OAuth** 方案，两者都是零插件方案，Artifactory 升级时前端无需重装补丁。Realm 方案依赖自定义插件和前端改动，仅作历史参考。

- OAuth 方案：配置简单，不验签 id_token，但依赖 Artifactory 特定内部行为（loginRequestPlatform）
- SAML 方案：标准协议、强制验签、安全性更好，但签名和 c14n 坑较多（见该目录文档）

## 安全须知

- 所有配置模板里的密钥、密码、IP 均为占位符或示例值，部署时替换
- 私钥、证书、密钥文件绝不进版本库（见 `.gitignore`）
- 原始代码目录 `sso-realm/` 已 gitignore 排除（含客户文档与历史脚本）
- 上线前必须收紧 CAS TLS 校验、确认密钥文件权限、改用非 root 运行
- 详见 `docs/SECURITY.md`

## 外部依赖

- Go 1.20+；SAML 方案依赖 `goxmldsig` 和 `etree`（`go mod tidy` 拉取）
- Artifactory 7.x（Enterprise 订阅，SAML/OAuth SSO 需对应许可证）
- CAS 6.4+（serviceValidate 端点）
- nginx（反代 + 登录态判断）
