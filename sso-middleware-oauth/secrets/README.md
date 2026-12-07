# Secrets / Configuration Template

**中文** | [English](#english)

---

## 中文

本目录只放配置模板（`config.json.example`），真实密钥与证书绝不入库。

部署步骤：

```bash
cp config.json.example /etc/sso-middleware/config.json
chmod 600 /etc/sso-middleware/config.json
vi /etc/sso-middleware/config.json    # 更换所有占位符
```

占位符说明：

- `example.com` / `example.org`：换成实际域名
- `REPLACE_WITH_STRONG_SECRET`：换成高熵随机值
- 密钥路径：指向受控目录下的真实密钥文件（权限 600）

详见根目录 [SECURITY.md](../../docs/SECURITY.md)。

---

<a name="english"></a>

## English

This directory contains only the config template (`config.json.example`). Real keys and certificates are never committed.

```bash
cp config.json.example /etc/sso-middleware/config.json
chmod 600 /etc/sso-middleware/config.json
vi /etc/sso-middleware/config.json    # replace all placeholders
```

Placeholders:

- `example.com` / `example.org` — replace with real domains
- `REPLACE_WITH_STRONG_SECRET` — replace with a high-entropy random value
- Key paths — point to real key files (mode 600) in a controlled directory

See [SECURITY.md](../../docs/SECURITY.md).
