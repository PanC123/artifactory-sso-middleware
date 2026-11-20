# 配置与密钥目录

本目录存放配置模板。真实密钥、证书、填好的配置**绝不入库**。

- `config.json.example` — 配置模板（已脱敏，占位符需替换）
- `*.local.json` / `*.key` / `*.crt` — 本地真实文件，已被 .gitignore 排除

## 部署

复制模板为 `config.local.json`，填入真实值，配置服务指向该文件。
