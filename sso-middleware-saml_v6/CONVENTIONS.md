# 共享约定

三个方案共用的部署约定。各方案的实现细节见对应方案目录（sso-middleware-realm / -oauth / -saml）。

## 部署拓扑

浏览器 → nginx（统一域名 `https://artifactory.example.com`）→ SSO 中台（127.0.0.1 回环）+ Artifactory（8081/8082）。外部只暴露一个域名，中台和 CAS 的交互都在服务端。

## nginx

- 中台端点统一挂 `/sso` 前缀，一条 `location ^~ /sso` 完整反代到中台端口
- 公共头用独立 snippet（Host、X-Real-IP、X-Forwarded-For、X-Forwarded-Proto、Cookie）
- X-Real-IP 用 `$remote_addr`（nginx 覆盖，客户端不可伪造），供中台限流使用
- 不在 nginx 用 `proxy_set_header X-JFrog-Art-Api ""` 清空伪造头，会连带清掉合法 API Key，交给 Artifactory 自己校验拒绝
- `location /` 必须保留 Artifactory 原始完整写法（proxy_cookie_path 等），不能随意改成 include snippet，否则 `/ui/api/v1/*` 会 404

## 登录态判断

nginx 用 map 判断 Cookie 里 REFRESHTOKEN 是否存在：无则 302 到中台的全自动跳入口，有则放行到 Artifactory。REST API 鉴权仍由 Artifactory 负责。

## CAS 集成

- 中台调 CAS `serviceValidate`（CAS 2.0）验票，ticket 一次性
- 所有到 CAS 的调用忽略域名证书校验（测试环境自签证书），生产环境按 SECURITY.md 收紧
- 邮箱属性从 CAS attributes 里按候选字段名（mail/email/userPrincipalName 等）依次取

## 登出

前端 XHR 调 Artifactory logout 清本地会话，nginx sub_filter 在主导航后追加跳中台 logout，中台再 302 到 CAS logout（带 TGC），CAS 清 TGC 后回跳到触发全自动跳的入口。一次点击同时清两端会话。

关键点：清 CAS TGC 必须是浏览器主导航（window.location.assign），XHR 跨域重定向会被 CORS 拦截。

## 日志

中台按 `log_file_path` 配置由**应用自己写日志文件**（兼容 CentOS 7 等老 systemd，不依赖 append: 语法）；未配则写 stdout 由 journald 收集。logrotate 每日切割保留 30 天（copytruncate 无需重启服务）。四级 DEBUG/INFO/WARN/ERROR，`log_level` 配置阈值。DEBUG 级记录所有出站 HTTP 完整请求/响应（敏感头脱敏、body 上限 64KB），用于排查 CAS/Artifactory 调用黑盒。事件带 `rid` 请求 ID，敏感字段（state/ticket）指纹化，不记明文。

## 多节点

统一域名 + LB 后挂多节点，每节点各跑 nginx + 中台 + Artifactory。中台状态全自包含（签名令牌），无内存会话，任意节点可处理回调。前提是所有节点分发同一份密钥。

## 打包策略（dist）

统一用仓库根的 `build-dist.sh` 打包，产物在 `dist/`，**不入库**（`.gitignore` 已排除）。每个模块目录下只放两样：`sso-middleware`（linux/amd64 静态二进制）和 `sso-middleware.sha256`。

```bash
./build-dist.sh              # 增量：只打自上次基线以来代码有改动的模块
./build-dist.sh --all        # 强制全打
./build-dist.sh saml         # 只打指定模块（realm/oauth/saml）
cd dist/sso-middleware-saml && shasum -c sso-middleware.sha256   # 校验
```

- **增量判定**：`dist/.baseline` 记录上次全量打包的 git commit；脚本对比该基线到当前（含未提交改动），只打代码有变的模块。无基线或 `--all` 时打全部。部分打包不更新基线，避免漏打。
- **清理**：打包前 `rm -rf dist/<模块>`，只重建该模块，不残留旧文件。
- **产物内容**：只有二进制和 shasum，不含源码、文档、密钥、配置模板。密钥永远不进 dist。
- **交付**：把对应模块目录整个交付给现场，用 shasum 校验完整性。
