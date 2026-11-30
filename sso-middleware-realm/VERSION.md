# Realm 插件方案 — 实现记录

中台服务端接管认证 + Artifactory 自定义 Groovy realm 插件验签建号。消除了前端凭证，但需要在 Artifactory 装插件、改前端注入。本文件记录实现特性与验证结论；版本演进见 git tag 与提交历史。

## 运行时

| 项 | 值 |
|---|---|
| 中台二进制 | `/opt/sso-middleware/sso-middleware`（Go 静态编译，linux/amd64） |
| 服务 | `sso-middleware`，监听 127.0.0.1:9000 |
| 密钥 | `/etc/sso-middleware/hmac.key`（不在版本库，沿用） |

## 实现特性

### 日志分级

- 应用内 DEBUG / INFO / WARN / ERROR 四级，输出带 `[LEVEL]` 前缀，底层写 stdout → systemd journal。
- `log_level` 配置（默认 INFO）控制阈值，低于阈值的事件丢弃。
- 事件映射：ERROR=`ticket_failed`/`sign_failed`/`artifactory_login_failed`；WARN=`rate_limited`/`reject_user`；INFO=`login_ok`/`logout`/`redirect_to_cas`；DEBUG=`artifactory_login_status`。
- service 用 `StandardOutput=append:` 写 `/var/log/sso-middleware/sso-middleware.log`，logrotate 每日切割保留 30 天。DEBUG 级记录所有出站 HTTP 完整请求/响应（敏感头脱敏）。

### CAS CA 证书可选

- `cas_tls_verify=false`：不校验证书（仅测试）。
- `cas_tls_verify=true` + `cas_ca_file`：用指定 CA 校验。
- `cas_tls_verify=true` 无 CA：用 OS 默认信任库（`RootCAs=nil`）。

### 配置精简

只保留 `public_base_url` + CAS 三项 + `hmac_key_path` + 可选调优（`cas_tls_verify`/`cas_ca_file`/`log_level`）。以下由 `loadConfig` 从 `public_base_url` 派生，不写进配置：

- `listen`（默认 127.0.0.1:9000）
- `service_url` = base + `/sso`
- `post_logout_url` = base（根路径，可选覆盖）
- `sso_button_url` = cas_web_base + `?service=` + service_url
- `artifactory_login` / `artifactory_logout`
- `token_ttl_seconds`（默认 60）、`rate_per_min`（默认 60）

## 目录清单

```
.
├── VERSION.md                      本文件
├── sso-middleware/
│   ├── main.go                     中台源码（日志分级、配置派生、CA 可选）
│   ├── artifactory.conf            nginx 配置
│   ├── go.mod
│   ├── sso-middleware.service      systemd 单元
│   └── snippets/sso-proxy.conf
├── docs/                           设计文档、部署和使用手册、API 接口设计与返回
├── secrets/                        配置模板（真实密钥不入库）
└── ssoRealm.groovy                 Artifactory realm 插件
```

## 部署

编译 `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build`，替换二进制 + config + service，`systemctl daemon-reload && systemctl restart sso-middleware`；nginx 配置就绪后无需改动。realm 插件放 Artifactory 插件目录后热加载（`POST /artifactory/api/plugins/reload`）。

三个方案之间不存在回退或就地切换。要换方案，卸载本方案后按目标方案目录的《部署和使用手册》重新安装。

## 验证记录

- 配置派生：派生字段值与显式配置一致 ✅
- 日志分级：INFO 时带 `[INFO]`、DEBUG 不出现；ERROR 时 INFO 0 条 ✅
- 登录/登出：下发 REFRESHTOKEN、登出链 `/sso/logout → CAS logout → / → /sso → CAS login`、TGC 1→0 ✅
- health 200、按钮链接指向 CAS login ✅
- 源码交叉编译通过 ✅
