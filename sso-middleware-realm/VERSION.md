# SSO 中台版本归档 v1.1.0

## 版本信息

| 项 | 值 |
|---|---|
| 版本号 | **v1.1.0** |
| 归档日期 | 2026-11-17 |
| 基于 | v1.0.0 |
| 部署状态 | 已上线（服务器 <SERVER_IP>） |
| 中台二进制 | `/opt/sso-middleware/sso-middleware`（Go 静态编译，linux/amd64） |

## 本版变更（相对 v1.0.0）

### 1. 日志分级 + journald 切割

- 应用内实现 DEBUG / INFO / WARN / ERROR 四级日志，输出带 `[LEVEL]` 前缀，底层仍写 stdout → systemd journal。
- 新增 `log_level` 配置项（可选，默认 INFO）：低于阈值的事件丢弃（如 INFO 时 DEBUG 事件不输出）。
- 事件分级映射：
  - ERROR：`ticket_failed`、`sign_failed`、`artifactory_login_failed`
  - WARN：`rate_limited`、`reject_user`
  - INFO：`login_ok`、`logout`、`redirect_to_cas`、`sso_already_logged_in`、启动信息
  - DEBUG：`artifactory_login_status`（噪声大，按需开）
- `sso-middleware.service` 显式 `StandardOutput=journal` / `StandardError=journal` / `SyslogIdentifier=sso-middleware`。切割与保留由 journald 负责（见使用文档运维章节）。

### 2. CAS CA 证书可选

- `cas_ca_file` 由必填改为可选：
  - `cas_tls_verify=false`：不校验证书（保持 v1.0.0 行为）
  - `cas_tls_verify=true` + 配了 `cas_ca_file`：用指定 CA 校验证书
  - `cas_tls_verify=true` + 未配 CA：**用 OS 默认信任库**（`tls.Config.RootCAs=nil`），适用于服务器已信任 CAS 证书的场景
- 不再强制要求 `cas_tls_verify=true` 时必须配 CA 文件。

### 3. config.json 大幅简化

- 只保留：`public_base_url` + CAS 全套（`cas_web_base`/`cas_api_base`/`cas_logout_url`） + `hmac_key_path` + 可选调优（`cas_tls_verify`/`cas_ca_file`/`log_level`）。
- 以下字段**删除**，由 `loadConfig` 从 `public_base_url` 自动派生：
  - `listen`（默认 `127.0.0.1:9000`）
  - `service_url` = base + `/sso`
  - `post_logout_url` = base（根路径；**保留为可选覆盖**，配置则优先）
  - `sso_button_url` = cas_web_base + `?service=` + service_url
  - `artifactory_login` = base + `/ui/api/v1/ui/auth/login?_spring_security_remember_me=true`
  - `artifactory_logout` = base + `/ui/auth/logout`
  - `token_ttl_seconds`（默认 60）、`rate_per_min`（默认 60）
- 必填校验收缩为：`public_base_url` / CAS 三项 / `hmac_key_path`。

## 归档文件清单

```
v1.1.0/
├── VERSION.md                      本文件
├── sso-middleware/
│   ├── main.go                     中台源码（含日志分级、配置派生、CA 可选）
│   ├── config.json                 精简后配置（8 字段）
│   ├── artifactory.conf            nginx 配置（同 v1.0.0）
│   ├── go.mod
│   ├── sso-middleware.service      systemd 单元（新增 journal 输出设置）
│   └── snippets/sso-proxy.conf
├── docs/
│   ├── 设计文档.md
│   └── 使用文档.md
├── ssoRealm.groovy
└── verifyToken.groovy
```

## 部署与回滚

- 部署：编译 `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build`，替换二进制 + config + service，`systemctl daemon-reload && systemctl restart sso-middleware`；nginx 无需改动（同 v1.0.0）。
- 回滚到 v1.0.0：用 `archive/v1.0.0/` 里的二进制/配置/service 覆盖重启即可；注意 v1.0.0 的 config 有更多字段，不能用 v1.1.0 的配置配 v1.0.0 的二进制（必填校验不同）。
- 密钥文件（`hmac.key`）不在归档内，仍在服务器 `/etc/sso-middleware/`，沿用。

## 验证记录

- 配置派生：`go test` 验证 7 个派生字段值与 v1.0.0 显式配置一致 ✅
- 日志分级：INFO 时启动日志带 `[INFO]` 前缀、DEBUG 事件不出现；ERROR 时 INFO 事件 0 条；恢复 INFO 后正常 ✅
- 登录/登出：派生 URL 生效，登录下发 REFRESHTOKEN、登出链 `/sso/logout → CAS logout → / → /sso → CAS login`、TGC 1→0 ✅
- health 200、按钮链接指向 CAS login ✅
- 归档源码交叉编译通过 ✅
