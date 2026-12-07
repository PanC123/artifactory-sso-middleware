# 更新日志 / Changelog

**中文** | [English](#english)

本文件记录用户可见的重要变更。详细提交历史见 `git log`。
This file records user-visible changes. See `git log` for full commit history.

---

## 中文

### Unreleased

**新增 / Added**

- DEBUG 模式错误页展示失败环节的完整请求、响应与调用栈 / DEBUG error page shows failing HTTP call, response, and stack trace
- 错误页与启动日志显示 Build commit 和生效日志级别，便于确认部署版本 / Build commit and effective log level shown on error page and startup log
- 应用自己写日志文件（`log_file_path`），兼容 CentOS 7 等老 systemd / Application writes log file directly, compatible with CentOS 7 systemd 219
- CAS `serviceValidate` 兼容 JSON 字符串包裹的 XML 响应 / CAS serviceValidate supports JSON-string-wrapped XML responses
- `saml_v6` 方案：Artifactory 6.x 适配，6.23.7 端到端验证通过 / `saml_v6`: Artifactory 6.x support, verified end-to-end on 6.23.7
- `build-dist.sh` 增量打包：只打代码有变更的模块 / Incremental packaging: only rebuild modules with code changes

**改进 / Changed**

- 诊断信息只在 DEBUG 模式启用，INFO 模式零额外开销 / Diagnostics enabled only in DEBUG; zero overhead in INFO mode
- 日志按应用级别输出到独立文件，logrotate 每日切割 / Logs written to dedicated files with daily logrotate
- 文档全面中英双语化，精简重复副本 / Documentation made bilingual and duplicates removed

**安全 / Security**

- 敏感头自动脱敏，body 上限 64KB / Sensitive headers redacted, 64KB body cap
- redirect_uri 精确校验、client_id/secret 启动必填、state 指纹化 / Strict redirect_uri validation, mandatory credentials, state fingerprinting

### 方案状态 / Scheme status

| 方案 / Scheme | 状态 / Status |
|---|---|
| SAML 7.x | 推荐 / Recommended |
| SAML 6.x | 推荐（6.x 环境）/ Recommended for 6.x |
| OAuth / OIDC | 可用 / Available |
| Realm | 历史参考 / Legacy |

---

<a name="english"></a>

## English

### Unreleased

**Added**

- DEBUG error page shows the failing HTTP call, response, and stack trace
- Build commit and effective log level shown on error page and startup log
- Application-level log file output (`log_file_path`), compatible with CentOS 7 systemd 219
- CAS serviceValidate supports JSON-string-wrapped XML responses
- `saml_v6` scheme for Artifactory 6.x, verified end-to-end on 6.23.7
- Incremental `build-dist.sh`: rebuild only modules with code changes

**Changed**

- Diagnostics enabled only in DEBUG; zero overhead at INFO level
- Dedicated log files with daily logrotate
- Documentation made bilingual; duplicate copies removed

**Security**

- Sensitive headers redacted, 64KB body cap
- Strict redirect_uri validation, mandatory credentials, state fingerprinting

### Scheme status

| Scheme | Status |
|---|---|
| SAML 7.x | Recommended |
| SAML 6.x | Recommended for 6.x |
| OAuth / OIDC | Available |
| Realm | Legacy |
