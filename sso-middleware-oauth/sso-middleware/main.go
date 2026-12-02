// sso-middleware 是微型 SSO 中台（v2.0.0）：伪装成 OIDC Provider，让 Artifactory
// 用原生 OAuth SSO 对接，后端桥接 CAS。实现 authorize/token/userinfo 三端点，
// CAS 验票后发授权码；全自动跳由 Artifactory loginRequestPlatform 原生发起。
// 所有静态秘密离开前端与源码，外部只看到 artifactory.example.com 一个域名。
package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// BuildCommit 由构建脚本通过 -ldflags -X 注入（git commit）；未注入时为 dev。
var BuildCommit = "dev"

// Config 全部运行时参数来自外部 JSON，避免任何硬编码地址或密钥。
type Config struct {
	Listen           string `json:"listen"`             // 中台监听地址，仅回环
	PublicBaseURL    string `json:"public_base_url"`    // 浏览器访问的 Artifactory 根地址
	CASWebBase       string `json:"cas_web_base"`       // 浏览器跳转的 CAS 登录基址
	CASServiceValidateURL string `json:"cas_service_validate_url"` // CAS serviceValidate 完整端点（必填）
	CASLogoutURL     string `json:"cas_logout_url"`     // CAS 登出地址
	ServiceURL       string `json:"service_url"`        // CAS service 参数，必须是浏览器回跳地址
	PostLogoutURL    string `json:"post_logout_url"`    // 登出后回跳地址（CAS 清会话后回到此页）
	HMACKeyPath      string `json:"hmac_key_path"`      // 签名密钥文件
	RatePerMin       int    `json:"rate_per_min"`       // 单 IP 每分钟请求上限
	CASTLsVerify     bool   `json:"cas_tls_verify"`     // 中台调 CAS 是否校验证书
	CASCAFile        string `json:"cas_ca_file"`        // 可选：CAS CA 证书路径，未配用 OS 信任库
	LogLevel         string `json:"log_level"`          // 可选：DEBUG/INFO/WARN/ERROR，默认 INFO
	LogFilePath      string `json:"log_file_path"`       // 可选：日志文件路径，配了则写文件，否则写 stdout
	OAuthClientID    string `json:"oauth_client_id"`    // OAuth Client ID（Artifactory 侧同值）
	OAuthClientSecret string `json:"oauth_client_secret"` // OAuth Client Secret（Artifactory 侧同值）
	OAuthRedirectAllow string `json:"oauth_redirect_allow"` // 可选：redirect_uri 白名单前缀，默认 Artifactory loginResponse
	OAuthAccessTTL   int    `json:"oauth_access_ttl"`   // 可选：access_token 有效期秒，默认 3600
	LoginRequestPlatformURL string `json:"login_request_platform_url"` // 可选：Artifactory OAuth 发起端点，默认 base+/ui/api/v1/ui/oauth2/loginRequestPlatform
	CASEmailAttributes  string `json:"cas_email_attributes"`   // 可选：CAS 邮箱属性名候选（逗号分隔，按优先级），默认 mail,email,userPrincipalName
	EmailDomain         string `json:"email_domain"`           // 可选：配置后邮箱优先用 username@email_domain，覆盖 CAS 返回的邮箱
}

// 日志级别：DEBUG < INFO < WARN < ERROR。数字越大越严重，低于阈值的丢弃。
type logLevel int

const (
	levelDebug logLevel = iota
	levelInfo
	levelWarn
	levelError
)

func parseLogLevel(s string) logLevel {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case "DEBUG":
		return levelDebug
	case "WARN", "WARNING":
		return levelWarn
	case "ERROR":
		return levelError
	default:
		return levelInfo
	}
}

// appLogger 提供按级别过滤的日志输出。配了 log_file_path 则应用自己写文件
// （兼容 CentOS 7 等老 systemd，不依赖 StandardOutput=append: 语法）；
// 未配则写 stdout（由 systemd/journald 收集）。切割交给 logrotate copytruncate。
type appLogger struct {
	l     *log.Logger
	level logLevel
	file  *os.File     // 非 nil 时持有日志文件句柄
	diag  *diagBuffer  // 非 nil 时记录诊断信息供错误页展示（仅 DEBUG）
}

func newAppLogger(level, logFilePath string) *appLogger {
	w := io.Writer(os.Stdout)
	var f *os.File
	if strings.TrimSpace(logFilePath) != "" {
		if err := os.MkdirAll(filepath.Dir(logFilePath), 0755); err == nil {
			f, err = os.OpenFile(logFilePath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
			if err == nil {
				w = f
			} else {
				fmt.Fprintf(os.Stderr, "warn: open log file %s failed: %v, fallback stdout\n", logFilePath, err)
				f = nil
			}
		} else {
			fmt.Fprintf(os.Stderr, "warn: mkdir log dir for %s failed: %v, fallback stdout\n", logFilePath, err)
		}
	}
	lvl := parseLogLevel(level)
	logger := &appLogger{l: log.New(w, "", log.LstdFlags), level: lvl, file: f}
	if lvl <= levelDebug {
		logger.diag = newDiagBuffer(30)
	}
	return logger
}

func (a *appLogger) logAt(lvl logLevel, tag, format string, args ...interface{}) {
	if lvl < a.level {
		return
	}
	if a.diag == nil {
		// 生产（INFO 及以上）走原路径：一次 Printf，零额外分配。
		a.l.Printf("["+tag+"] "+format, args...)
		return
	}
	// 仅 DEBUG 模式才预先格式化并写入诊断缓冲区。
	line := fmt.Sprintf("["+tag+"] "+format, args...)
	a.l.Print(line)
	if lvl >= levelWarn {
		// WARN/ERROR：附带出错点调用栈，错误页展示的是真正有用的原始栈
		a.diag.Add("%s\n-- stack at error --\n%s", line, Stack())
	} else if strings.Contains(format, "event=http_out") {
		a.diag.Add("%s", line)
	}
}
func (a *appLogger) Debug(f string, args ...interface{}) { a.logAt(levelDebug, "DEBUG", f, args...) }

// logSafe 清理日志中的控制字符并限长 200 字节。
func logSafe(s string) string { return logSafeN(s, 200) }

// logSafeN 清理控制字符并按 max 字节限长，避免异常响应污染日志或全量泄露。
func logSafeN(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return '_'
		}
		return r
	}, s)
	if len(s) > max {
		s = s[:max] + "..."
	}
	return s
}
func (a *appLogger) Info(f string, args ...interface{})  { a.logAt(levelInfo, "INFO", f, args...) }
func (a *appLogger) Warn(f string, args ...interface{})  { a.logAt(levelWarn, "WARN", f, args...) }
func (a *appLogger) Error(f string, args ...interface{}) { a.logAt(levelError, "ERROR", f, args...) }

// LevelName 返回当前生效的日志级别名称（错误页与启动日志用，便于确认配置是否生效）
func (a *appLogger) LevelName() string {
	if a == nil {
		return "UNKNOWN"
	}
	switch a.level {
	case levelDebug:
		return "DEBUG"
	case levelWarn:
		return "WARN"
	case levelError:
		return "ERROR"
	default:
		return "INFO"
	}
}

// App 持有运行时状态。OAuth 会话与授权码均为自包含签名令牌（无内存 map），
// 因此任意节点可独立处理 authorize 回调与 token 兑换，支持多节点横向扩展。
type App struct {
	cfg     Config
	hmacKey []byte
	httpCLI *http.Client
	limiter *rateLimiter
	logger  *appLogger
}

// cleanupStale 清理限流窗口的过期记录，防止内存无限增长。
// OAuth 会话/授权码已无状态（自包含令牌），无需清理。
func (a *App) cleanupStale() {
	a.limiter.sweep(time.Minute)
}

// sealedFields 是自包含令牌里编码的载荷：任意字段 + 过期时间。
type sealedFields struct {
	V   []string `json:"v"`
	Exp int64    `json:"exp"`
}

// seal 把字段列表封装成 base64url(JSON).base64url(HMAC) 自包含令牌，ttl 秒后过期。
// 与 access_token 共用 hmacKey，多节点只要同一把密钥即可互相验签。
func (a *App) seal(values []string, ttl int) (string, error) {
	p := sealedFields{V: values, Exp: time.Now().Add(time.Duration(ttl) * time.Second).Unix()}
	raw, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	payloadB64 := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, a.hmacKey)
	mac.Write([]byte(payloadB64))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return payloadB64 + "." + sig, nil
}

// unseal 验证自包含令牌签名与过期，成功返回编码时的字段列表。
func (a *App) unseal(token string) ([]string, error) {
	payloadB64, sig, ok := splitSigned(token)
	if !ok {
		return nil, errors.New("bad token format")
	}
	// 签名覆盖 payloadB64 原文（与 seal 一致），不能用 verifySig（它先解码 raw）。
	mac := hmac.New(sha256.New, a.hmacKey)
	mac.Write([]byte(payloadB64))
	expected := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(expected), []byte(sig)) {
		return nil, errors.New("bad signature")
	}
	raw, err := base64.RawURLEncoding.DecodeString(payloadB64)
	if err != nil {
		return nil, errors.New("bad payload encoding")
	}
	var p sealedFields
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, errors.New("bad payload json")
	}
	if p.Exp <= time.Now().Unix() {
		return nil, errors.New("expired")
	}
	return p.V, nil
}

// rateLimiter 是基于滑动窗口的简单计数器，无外部依赖。
type rateLimiter struct {
	mu     sync.Mutex
	visits map[string][]time.Time
}

func newRateLimiter() *rateLimiter {
	return &rateLimiter{visits: make(map[string][]time.Time)}
}

func (rl *rateLimiter) allow(key string, limit int, window time.Duration) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	now := time.Now()
	cutoff := now.Add(-window)
	ts := rl.visits[key]
	kept := ts[:0]
	for _, t := range ts {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= limit {
		rl.visits[key] = kept
		return false
	}
	rl.visits[key] = append(kept, now)
	return true
}

// sweep 删除已过期的访问记录及空 key，防止 IP 维度无限增长。
func (rl *rateLimiter) sweep(window time.Duration) {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	cutoff := time.Now().Add(-window)
	for k, ts := range rl.visits {
		kept := ts[:0]
		for _, t := range ts {
			if t.After(cutoff) {
				kept = append(kept, t)
			}
		}
		if len(kept) == 0 {
			delete(rl.visits, k)
		} else {
			rl.visits[k] = kept
		}
	}
}

func loadConfig(path string) (Config, error) {
	var cfg Config
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg, fmt.Errorf("read config %s: %w", path, err)
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return cfg, fmt.Errorf("parse config: %w", err)
	}
	// 必填：Artifactory 域名 + CAS 全套 + 密钥路径 + OAuth client 凭据。
	// OAuth 凭据强制必填，避免漏配时 client 校验被静默跳过（fail-open）。
	if cfg.PublicBaseURL == "" || cfg.CASWebBase == "" || cfg.CASServiceValidateURL == "" ||
		cfg.CASLogoutURL == "" || cfg.HMACKeyPath == "" ||
		cfg.OAuthClientID == "" || cfg.OAuthClientSecret == "" {
		return cfg, errors.New("config missing required field (public_base_url / cas_* / hmac_key_path / oauth_client_id / oauth_client_secret)")
	}
	base := strings.TrimRight(cfg.PublicBaseURL, "/")
	// 派生字段：用户显式配置了则保留（如 post_logout_url 可覆盖），否则自动填充。
	if cfg.ServiceURL == "" {
		cfg.ServiceURL = base + "/sso"
	}
	if cfg.PostLogoutURL == "" {
		// 登出后 CAS 清 TGC 直接回跳 /sso：经中台全自动跳一次即可重新登录。
		// 不能回根路径——根路径会落 /ui/ 备选登录页，其前端会再调一次
		// loginRequestPlatform 覆盖 oauth_state Cookie，与中台那次冲突导致 state mismatch。
		cfg.PostLogoutURL = base + "/sso"
	}
	if cfg.Listen == "" {
		cfg.Listen = "127.0.0.1:9000"
	}
	if cfg.RatePerMin <= 0 {
		cfg.RatePerMin = 60
	}
	if cfg.OAuthAccessTTL <= 0 {
		cfg.OAuthAccessTTL = 3600
	}
	if cfg.LoginRequestPlatformURL == "" {
		cfg.LoginRequestPlatformURL = base + "/ui/api/v1/ui/oauth2/loginRequestPlatform"
	}
	if strings.TrimSpace(cfg.CASEmailAttributes) == "" {
		// 常见 CAS/LDAP 邮箱属性名，按优先级排列；客户字段名不同可在 config 覆盖。
		cfg.CASEmailAttributes = "mail,email,userPrincipalName,user_email"
	}
	if cfg.OAuthRedirectAllow == "" {
		// Artifactory 实际发起时 redirect_uri 无尾部斜杠（ .../loginResponse 或 .../loginResponse/<provider> ）。
		cfg.OAuthRedirectAllow = base + "/artifactory/api/oauth2/loginResponse"
	}
	cfg.LogLevel = strings.ToUpper(strings.TrimSpace(cfg.LogLevel))
	if cfg.LogLevel == "" {
		cfg.LogLevel = "INFO"
	}
	return cfg, nil
}

func buildHTTPClient(cfg Config) (*http.Client, error) {
	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if cfg.CASTLsVerify {
		// 校验开启：配了 cas_ca_file 用指定 CA；未配则用 OS 默认信任库（RootCAs=nil）。
		if cfg.CASCAFile != "" {
			pem, err := os.ReadFile(cfg.CASCAFile)
			if err != nil {
				return nil, fmt.Errorf("read cas CA: %w", err)
			}
			pool := x509.NewCertPool()
			if !pool.AppendCertsFromPEM(pem) {
				return nil, errors.New("cas_ca_file has no valid PEM certificate")
			}
			tlsCfg.RootCAs = pool
		}
		// RootCAs 保持 nil → Go 使用系统默认信任库
	} else {
		// 不校验：测试期/自签证书环境
		tlsCfg.InsecureSkipVerify = true
	}
	return &http.Client{
		Timeout: 15 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig:     tlsCfg,
			MaxIdleConns:        50,
			IdleConnTimeout:     60 * time.Second,
			TLSHandshakeTimeout: 10 * time.Second,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}, nil
}

func newRequestID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%x", b)
}

// casServiceResponse 对应 CAS serviceValidate 的 XML 响应。
// casAttribute 是 CAS <cas:attributes> 下一个任意名称的属性；XMLName.Local 即字段名。
type casAttribute struct {
	XMLName xml.Name
	Value   string `xml:",chardata"`
}

type casServiceResponse struct {
	Success *struct {
		User       string `xml:"user"`
		Attributes struct {
			Any []casAttribute `xml:",any"`
		} `xml:"attributes"`
	} `xml:"authenticationSuccess"`
	Failure *struct {
		Code string `xml:"code,attr"`
	} `xml:"authenticationFailure"`
}

// emailFromCAS 按配置的属性名候选顺序（逗号分隔），取第一个非空邮箱属性。
// 属性名大小写不敏感，兼容不同客户 CAS 的命名（mail/email/userPrincipalName 等）。
func (a *App) emailFromCAS(attrs []casAttribute) string {
	for _, want := range strings.Split(a.cfg.CASEmailAttributes, ",") {
		want = strings.TrimSpace(want)
		if want == "" {
			continue
		}
		for _, at := range attrs {
			if strings.EqualFold(at.XMLName.Local, want) {
				if v := strings.TrimSpace(at.Value); v != "" {
					return v
				}
			}
		}
	}
	return ""
}

// browserUA 模拟真实浏览器，避免上游因 UA 缺失拒绝或触发风控。
const browserUA = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"

// applyBrowserHeaders 给出站请求补齐浏览器常见头，模拟浏览器用户操作。
func applyBrowserHeaders(req *http.Request, referer string) {
	req.Header.Set("User-Agent", browserUA)
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
}

func (a *App) validateTicket(ticket, service string) (username, email string, err error) {
	if service == "" {
		service = a.cfg.ServiceURL
	}
	u := a.cfg.CASServiceValidateURL + "?ticket=" +
		url.QueryEscape(ticket) + "&service=" + url.QueryEscape(service)
	req, e := http.NewRequest(http.MethodGet, u, nil)
	if e != nil {
		return "", "", fmt.Errorf("CAS request build: %w", e)
	}
	applyBrowserHeaders(req, a.cfg.ServiceURL)
	resp, e := a.httpCLI.Do(req)
	if e != nil {
		return "", "", fmt.Errorf("CAS request: %w", e)
	}
	defer resp.Body.Close()
	body, e := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if e != nil {
		return "", "", fmt.Errorf("CAS read: %w", e)
	}
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("CAS status %d", resp.StatusCode)
	}
	var parsed casServiceResponse
	if e := xml.Unmarshal(normalizeCASBody(body), &parsed); e != nil {
		// 排查用：CAS 返回非 XML（多为跳登录页的 HTML 或错误页）时，DEBUG 级记录响应片段。
		// 只取前 512 字节并清理控制字符，避免敏感信息全量落盘；log_level=DEBUG 才输出。
		a.logger.Debug("event=cas_validate_body content_type=%s body=%s",
			logSafe(resp.Header.Get("Content-Type")), logSafeN(string(body), 1024))
		return "", "", fmt.Errorf("CAS xml: %w", e)
	}
	if parsed.Success == nil || parsed.Success.User == "" {
		code := "UNKNOWN"
		if parsed.Failure != nil {
			code = parsed.Failure.Code
		}
		return "", "", fmt.Errorf("CAS auth failure: %s", code)
	}
	username = strings.TrimSpace(parsed.Success.User)
	email = a.emailForUser(username, a.emailFromCAS(parsed.Success.Attributes.Any))
	return username, email, nil
}

// emailForUser 决定最终邮箱：配了 email_domain 则优先用 username@domain（覆盖 CAS 返回），
// 否则用 CAS 返回的邮箱（可能为空，由调用方兜底 artifactory.local）。
func (a *App) emailForUser(username, casEmail string) string {
	d := strings.TrimPrefix(strings.TrimSpace(a.cfg.EmailDomain), "@")
	if d != "" {
		return username + "@" + d
	}
	return casEmail
}

// signTokenTTL 签发 access_token：
// base64url(username|expireUnix|nonce|emailB64).base64url(HMAC-SHA256)。
// email 用 base64url 编码，避免特殊字符干扰 | 分隔。ttl 单位秒。
func (a *App) signTokenTTL(username, email string, ttl int) (string, error) {
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	expire := time.Now().Add(time.Duration(ttl) * time.Second).Unix()
	emailB64 := base64.RawURLEncoding.EncodeToString([]byte(email))
	payload := username + "|" + strconv.FormatInt(expire, 10) + "|" +
		base64.RawURLEncoding.EncodeToString(nonce) + "|" + emailB64
	mac := hmac.New(sha256.New, a.hmacKey)
	mac.Write([]byte(payload))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return base64.RawURLEncoding.EncodeToString([]byte(payload)) + "." + sig, nil
}

// splitSigned 拆分令牌的 payload 与签名两段。
func splitSigned(token string) (payload, sig string, ok bool) {
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return "", "", false
	}
	return parts[0], parts[1], true
}

// verifySig 校验 HMAC-SHA256 签名。
func (a *App) verifySig(payloadB64, sigB64 string) bool {
	mac := hmac.New(sha256.New, a.hmacKey)
	mac.Write([]byte(decodeB64URL(payloadB64)))
	expected := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(expected), []byte(sigB64))
}

// parseTokenPayload 解出用户名、邮箱与过期时间。兼容旧 3 段格式（无邮箱）。
func parseTokenPayload(payloadB64 string) (username, email string, expire int64, err error) {
	raw := decodeB64URL(payloadB64)
	parts := strings.Split(raw, "|")
	if len(parts) != 3 && len(parts) != 4 {
		return "", "", 0, errors.New("bad payload")
	}
	expire, err = strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return "", "", 0, err
	}
	if len(parts) == 4 && parts[3] != "" {
		if b, e := base64.RawURLEncoding.DecodeString(parts[3]); e == nil {
			email = string(b)
		}
	}
	return parts[0], email, expire, nil
}

// decodeB64URL 解码 base64url，容错标准 base64。
func decodeB64URL(s string) string {
	if b, err := base64.RawURLEncoding.DecodeString(s); err == nil {
		return string(b)
	}
	b, _ := base64.StdEncoding.DecodeString(s)
	return string(b)
}

// writeErrorPage 返回错误页。生产（INFO 及以上）只给可追溯 ID，不回显内部原因；
// DEBUG 模式额外展示诊断信息：最近出站 HTTP 调用详情 + WARN/ERROR 日志 + 调用栈，
// 便于客户现场排查（此时页面含敏感细节，切勿对最终用户开放 DEBUG）。
func (a *App) writeErrorPage(w http.ResponseWriter, rid string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusUnauthorized)
	var b strings.Builder
	b.WriteString(`<!DOCTYPE html><html lang="zh"><head><meta charset="utf-8"><title>登录失败</title>
<style>body{font-family:monospace;font-size:13px;margin:20px;color:#222}pre{background:#f5f5f5;padding:12px;overflow:auto;white-space:pre-wrap;word-break:break-all}h3{color:#b00}</style>
</head><body><h3>登录失败</h3><p>请重新登录或联系管理员。</p><p>Request ID: `+rid+`</p>`)
	b.WriteString("<p>Build: "+htmlEscape(BuildCommit)+" &nbsp;|&nbsp; Log level: "+a.loggerName()+"</p>")
	if a.logger != nil && a.logger.diag != nil {
		req, resp, failure := a.logger.diag.LastFailure()
		if req != "" || resp != "" || failure != "" {
			b.WriteString("<h4>失败环节诊断（DEBUG）</h4>")
			if req != "" {
				b.WriteString("<h5>请求</h5><pre>" + htmlEscape(req) + "</pre>")
			}
			if resp != "" {
				b.WriteString("<h5>响应</h5><pre>" + htmlEscape(resp) + "</pre>")
			}
			if failure != "" {
				b.WriteString("<h5>错误与调用栈</h5><pre>" + htmlEscape(failure) + "</pre>")
			}
		}
	}
	b.WriteString(`</body></html>`)
	_, _ = io.WriteString(w, b.String())
}

// loggerName 返回当前日志级别名称，logger 未初始化时返回 UNKNOWN
func (a *App) loggerName() string {
	if a.logger == nil {
		return "UNKNOWN"
	}
	return a.logger.LevelName()
}

// htmlEscape 转义诊断信息，避免日志内容中的 HTML 破坏页面结构
func htmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\"", "&#34;")
	return r.Replace(s)
}

func clientIP(r *http.Request) string {
	if x := r.Header.Get("X-Forwarded-For"); x != "" {
		return strings.TrimSpace(strings.Split(x, ",")[0])
	}
	return strings.Split(r.RemoteAddr, ":")[0]
}

// startOAuth 发起"全自动跳"的 OAuth 流程。
// 关键：必须让 Artifactory 自己生成 state 并种下 oauth_state Cookie——它的 loginResponse
// 会校验"请求 state"与"oauth_state Cookie 中的 state"是否匹配。若中台自己拼 authorize
// URL（旧做法），浏览器没有该 Cookie，回调必报 "No Cookies were sent" / "OAuth state mismatch"。
// 因此这里服务端调用 Artifactory 的 loginRequestPlatform，拿到它生成的 authorize URL 与
// Set-Cookie，把 Cookie 透传给浏览器，再 302 到该 URL——与用户点按钮走完全相同的原生链路。
func (a *App) startOAuth(w http.ResponseWriter, r *http.Request, rid string) {
	base := strings.TrimRight(a.cfg.PublicBaseURL, "/")
	req, err := http.NewRequest(http.MethodGet, a.cfg.LoginRequestPlatformURL, nil)
	if err != nil {
		a.logger.Error("rid=%s event=oauth_start_request_failed err=%q", rid, err.Error())
		a.writeErrorPage(w, rid)
		return
	}
	applyBrowserHeaders(req, base+"/ui/login/")
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	resp, err := a.httpCLI.Do(req)
	if err != nil {
		a.logger.Error("rid=%s event=oauth_start_failed err=%q", rid, err.Error())
		a.writeErrorPage(w, rid)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		a.logger.Error("rid=%s event=oauth_start_status status=%d", rid, resp.StatusCode)
		a.writeErrorPage(w, rid)
		return
	}
	// 只需 url 字段；name/type 等其他属性由 encoding/json 自动忽略。
	var providers []struct {
		URL string `json:"url"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&providers); err != nil {
		a.logger.Error("rid=%s event=oauth_start_parse_failed err=%q", rid, err.Error())
		a.writeErrorPage(w, rid)
		return
	}
	authURL := ""
	for _, p := range providers {
		if p.URL != "" {
			authURL = p.URL
			break
		}
	}
	if authURL == "" {
		a.logger.Error("rid=%s event=oauth_start_no_provider", rid)
		a.writeErrorPage(w, rid)
		return
	}

	// 透传 Artifactory 种下的 oauth_state Cookie（去 Domain，保留其余属性）。
	// 浏览器带着它访问 authorize / loginResponse，state 校验才能通过。
	for _, c := range resp.Cookies() {
		nc := &http.Cookie{
			Name: c.Name, Value: c.Value, Path: c.Path, HttpOnly: c.HttpOnly,
			Secure: c.Secure, SameSite: c.SameSite, Expires: c.Expires, MaxAge: c.MaxAge,
		}
		if nc.Path == "" {
			nc.Path = "/"
		}
		http.SetCookie(w, nc)
	}
	// 只记 state 指纹，不记完整 authorize URL（state 内含回跳地址）。
	stateFP := ""
	if u, err := url.Parse(authURL); err == nil {
		stateFP = fingerprint(u.Query().Get("state"))
	}
	a.logger.Info("rid=%s event=oauth_start_ok state_fp=%s", rid, stateFP)
	http.Redirect(w, r, authURL, http.StatusFound)
}

// handleSSO 是 CAS 回调与 OAuth 流程的汇合点：
//   - 无 ticket：调用 Artifactory loginRequestPlatform 发起原生 OAuth（全自动跳入口）
//   - 有 ticket + oauth_sid：验票取用户名 → 发授权码 → 302 回 Artifactory loginResponse
func (a *App) handleSSO(w http.ResponseWriter, r *http.Request) {
	rid := newRequestID()
	if !a.limiter.allow(clientIP(r), a.cfg.RatePerMin, time.Minute) {
		a.logger.Warn("rid=%s event=rate_limited ip=%s", rid, clientIP(r))
		a.writeErrorPage(w, rid)
		return
	}

	q := r.URL.Query()
	ticket, sid := q.Get("ticket"), q.Get("oauth_sid")

	if ticket == "" {
		// 未登录 → 让 Artifactory 自己发起 OAuth（种 oauth_state Cookie + 生成 state）。
		// 不能由中台自拼 authorize URL，否则回调时 Artifactory 的 state cookie 校验失败。
		a.logger.Info("rid=%s event=redirect_to_oauth", rid)
		a.startOAuth(w, r, rid)
		return
	}

	svc := strings.TrimRight(a.cfg.PublicBaseURL, "/") + "/sso?oauth_sid=" + sid
	username, email, err := a.validateTicket(ticket, svc)
	if err != nil {
		a.logger.Error("rid=%s event=ticket_failed err=%q", rid, err.Error())
		a.writeErrorPage(w, rid)
		return
	}
	if email == "" {
		email = username + "@artifactory.local" // CAS 未提供邮箱时的兜底占位
	}
	// 放行所有 CAS 用户（当前策略）。如需白名单，在此处按 username 判断。
	if username == "" || strings.EqualFold(username, "anonymous") {
		a.logger.Warn("rid=%s event=reject_user", rid)
		a.writeErrorPage(w, rid)
		return
	}

	// 从自包含 sid 解出 authorize 时的 redirect_uri/state（无内存状态，任意节点可解）。
	fields, err := a.unseal(sid)
	if err != nil || len(fields) != 2 {
		a.logger.Warn("rid=%s event=oauth_session_expired", rid)
		a.writeErrorPage(w, rid)
		return
	}
	redirectURI, state := fields[0], fields[1]

	// 纠正 oauth_state Cookie：浏览器里残留的 Artifactory SPA 可能在 CAS 登录期间
	// 自行调 loginRequestPlatform，把 Cookie 里的 state 覆盖成别的值（states map 是
	// 覆盖式的），导致本次回调的 state 与 Cookie 不符、报 state mismatch。
	// 这里在签发 code 前，用本次 state 重写 Cookie 的 states（保留原 userToken），
	// 保证紧随其后的 loginResponse 校验通过。
	a.fixOAuthStateCookie(w, r, state)

	// 发授权码：自包含签名令牌（60 秒有效，绑用户名+邮箱），无需内存存储。
	code, err := a.seal([]string{username, email}, 60)
	if err != nil {
		a.logger.Error("rid=%s event=oauth_code_sign_failed user=%s err=%q", rid, username, err.Error())
		a.writeErrorPage(w, rid)
		return
	}

	// 302 回 Artifactory loginResponse，带上 code 与原样 state。
	sep := "?"
	if strings.Contains(redirectURI, "?") {
		sep = "&"
	}
	target := redirectURI + sep + "code=" + url.QueryEscape(code) + "&state=" + url.QueryEscape(state)
	a.logger.Info("rid=%s event=oauth_code_issued user=%s", rid, username)
	http.Redirect(w, r, target, http.StatusFound)
}

// fixOAuthStateCookie 把本次登录的 state 写回 oauth_state Cookie，抵御多标签页场景下
// 残留 SPA 重复调用 loginRequestPlatform 造成的 state 覆盖。
// Artifactory 的 oauth_state Cookie 为 base64(JSON{"userToken":..,"states":{id:name}})；
// 校验只比对 states 里是否含回调 state 的 id。这里保留 userToken，把 states 收敛为
// 本次 state 一项。cookie 缺失或格式异常时静默跳过，不干扰主流程。
func (a *App) fixOAuthStateCookie(w http.ResponseWriter, r *http.Request, state string) {
	stateID := state
	if i := strings.Index(state, "~~~~"); i > 0 {
		stateID = state[:i]
	}
	if stateID == "" {
		return
	}
	c, err := r.Cookie("oauth_state")
	if err != nil || c.Value == "" {
		return
	}
	var obj struct {
		UserToken string                 `json:"userToken"`
		States    map[string]interface{} `json:"states"`
	}
	raw, err := base64.StdEncoding.DecodeString(c.Value)
	if err != nil {
		if raw, err = base64.RawURLEncoding.DecodeString(c.Value); err != nil {
			return
		}
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return
	}
	obj.States = map[string]interface{}{stateID: "CAS 统一登录"}
	newRaw, err := json.Marshal(obj)
	if err != nil {
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     "oauth_state",
		Value:    base64.StdEncoding.EncodeToString(newRaw),
		Path:     "/",
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   180,
	})
	a.logger.Debug("rid=%s event=oauth_state_cookie_fixed state_fp=%s", newRequestID(), fingerprint(stateID))
}

// casLogoutURL 构造 CAS 登出地址，清 TGC 后 service 回跳到指定地址。
func (a *App) casLogoutURL(back string) string {
	target := a.cfg.CASLogoutURL
	if target == "" {
		target = strings.TrimSuffix(a.cfg.CASWebBase, "/login") + "/logout"
	}
	return target + "?service=" + url.QueryEscape(back)
}

// handleLogout (/sso/logout) 只做一件事：302 到 CAS logout 清除 TGC。
// 清 Artifactory 本地会话由前端 XHR 调 Artifactory 原生 logout 完成（职责分离）。
// 浏览器主导航到此（sub_filter 注入的 window.location.assign），CAS 清会话后
// service 回跳 post_logout_url（默认根路径，重新触发全自动跳登录）。
func (a *App) handleLogout(w http.ResponseWriter, r *http.Request) {
	rid := newRequestID()
	back := a.cfg.PostLogoutURL
	if back == "" {
		back = strings.TrimRight(a.cfg.PublicBaseURL, "/") + "/ui/login/"
	}
	link := a.casLogoutURL(back)
	a.logger.Info("rid=%s event=logout method=%s", rid, r.Method)
	http.Redirect(w, r, link, http.StatusFound)
}

// ===== OAuth / OIDC Provider（伪装层）=====
// Artifactory 作为 OAuth client 对接本中台，本中台桥接 CAS。
// 实现最小授权码流：authorize / token / userinfo 三端点。

// makeIDToken 生成标准三段式 id_token。Artifactory 的 OpenID provider 从 token
// 响应读 id_token，要求恰好两个点，并把第 2 段 base64 解码后读 sub/email/
// preferred_username；它不验签。这里用标准 base64 确保 Apache Commons 可解码。
func (a *App) makeIDToken(username, email string) string {
	header := base64.StdEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	claims := map[string]interface{}{
		"sub":                username,
		"preferred_username": username,
		"email":              email,
		"iat":                time.Now().Unix(),
		"exp":                time.Now().Add(time.Duration(a.cfg.OAuthAccessTTL) * time.Second).Unix(),
	}
	payload, _ := json.Marshal(claims)
	payloadB64 := base64.StdEncoding.EncodeToString(payload)
	sigInput := header + "." + payloadB64
	mac := hmac.New(sha256.New, a.hmacKey)
	mac.Write([]byte(sigInput))
	sig := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	return sigInput + "." + sig
}

// randHex 生成 n 字节的随机十六进制串。
func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// fingerprint 返回字符串的短 SHA256 指纹（前 8 字节 hex），用于日志中关联
// 同一 state 而不泄露其明文（state 内含回跳地址）。
func fingerprint(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:8])
}

// validRedirectURI 精确校验 redirect_uri：必须与白名单同 scheme+host，path 以
// 白名单 path 为边界前缀，禁止 userinfo/fragment。比裸 HasPrefix 更严，防止配置
// 放宽或路径拼接把授权码导向非预期端点。
func (a *App) validRedirectURI(raw string) bool {
	allow, err := url.Parse(a.cfg.OAuthRedirectAllow)
	if err != nil || allow.Scheme == "" || allow.Host == "" {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	if u.Scheme != allow.Scheme || !strings.EqualFold(u.Host, allow.Host) {
		return false
	}
	if u.User != nil || u.Fragment != "" {
		return false
	}
	// 拒绝路径穿越段（url.Parse 不会规范化 ..，必须显式检查）。
	for _, seg := range strings.Split(u.Path, "/") {
		if seg == ".." || seg == "." {
			return false
		}
	}
	// path 边界：允许与白名单相等，或以 "白名单/" 开头（如 .../loginResponse/cas）。
	if u.Path != allow.Path && !strings.HasPrefix(u.Path, strings.TrimRight(allow.Path, "/")+"/") {
		return false
	}
	return true
}

// handleOAuthAuthorize：Artifactory 跳转的授权端点。
// 校验 client_id/redirect_uri 后生成 sid 记住上下文，302 到 CAS 登录。
// CAS 回调到 /sso?oauth_sid=xxx&ticket=xxx 后发授权码回 redirect_uri。
func (a *App) handleOAuthAuthorize(w http.ResponseWriter, r *http.Request) {
	rid := newRequestID()
	if !a.limiter.allow(clientIP(r), a.cfg.RatePerMin, time.Minute) {
		a.logger.Warn("rid=%s event=rate_limited ip=%s", rid, clientIP(r))
		http.Error(w, "too many requests", http.StatusTooManyRequests)
		return
	}
	q := r.URL.Query()
	clientID := q.Get("client_id")
	redirectURI := q.Get("redirect_uri")
	state := q.Get("state")

	// 缺省参数（"全自动跳"场景：用户直接访问 /sso，未经 Artifactory 发起）
	if clientID == "" {
		clientID = a.cfg.OAuthClientID
	}
	if redirectURI == "" {
		redirectURI = a.cfg.OAuthRedirectAllow // 前缀即默认回跳（loginResponse 根）
	}
	if state == "" {
		state = randHex(8)
	}

	if clientID != a.cfg.OAuthClientID {
		a.logger.Warn("rid=%s event=oauth_bad_client client=%q", rid, clientID)
		http.Error(w, "invalid client", http.StatusUnauthorized)
		return
	}
	if !a.validRedirectURI(redirectURI) {
		a.logger.Warn("rid=%s event=oauth_bad_redirect redirect=%q", rid, redirectURI)
		http.Error(w, "invalid redirect_uri", http.StatusBadRequest)
		return
	}

	// sid 自包含 redirect_uri+state（5 分钟有效），跨节点无需共享内存。
	sid, err := a.seal([]string{redirectURI, state}, 300)
	if err != nil {
		a.logger.Error("rid=%s event=oauth_session_sign_failed err=%q", rid, err.Error())
		http.Error(w, "server error", http.StatusInternalServerError)
		return
	}

	callback := strings.TrimRight(a.cfg.PublicBaseURL, "/") + "/sso?oauth_sid=" + url.QueryEscape(sid)
	target := a.cfg.CASWebBase + "?service=" + url.QueryEscape(callback)
	a.logger.Info("rid=%s event=oauth_authorize state_fp=%s redirect=%s", rid, fingerprint(state), redirectURI)
	http.Redirect(w, r, target, http.StatusFound)
}

// handleOAuthToken：Artifactory 拿授权码换 access_token。
// 支持 client_secret 用 HTTP Basic 或 body 传递（兼容不同 OAuth client 实现）。
func (a *App) handleOAuthToken(w http.ResponseWriter, r *http.Request) {
	rid := newRequestID()
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	_ = r.ParseForm()
	clientID, clientSecret := r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	if user, pass, ok := r.BasicAuth(); ok {
		if clientID == "" {
			clientID = user
		}
		if clientSecret == "" {
			clientSecret = pass
		}
	}
	if clientID != a.cfg.OAuthClientID || clientSecret != a.cfg.OAuthClientSecret {
		a.logger.Warn("rid=%s event=oauth_bad_client", rid)
		writeOAuthError(w, "invalid_client", http.StatusUnauthorized)
		return
	}
	if gt := r.PostForm.Get("grant_type"); gt != "authorization_code" {
		writeOAuthError(w, "unsupported_grant_type", http.StatusBadRequest)
		return
	}
	code := r.PostForm.Get("code")
	// code 为自包含签名令牌（username+email），验签+过期即可，跨节点无需共享内存。
	fields, err := a.unseal(code)
	if err != nil || len(fields) != 2 {
		a.logger.Warn("rid=%s event=oauth_bad_code", rid)
		writeOAuthError(w, "invalid_grant", http.StatusBadRequest)
		return
	}
	username, email := fields[0], fields[1]

	token, err := a.signTokenTTL(username, email, a.cfg.OAuthAccessTTL)
	if err != nil {
		a.logger.Error("rid=%s event=oauth_sign_failed err=%q", rid, err.Error())
		writeOAuthError(w, "server_error", http.StatusInternalServerError)
		return
	}
	a.logger.Info("rid=%s event=oauth_token_ok user=%s", rid, username)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"access_token": token,
		"token_type":   "Bearer",
		"expires_in":   a.cfg.OAuthAccessTTL,
		"id_token":     a.makeIDToken(username, email),
	})
}

// handleOAuthUserInfo：Artifactory 用 access_token 换用户信息。
// token 为无状态 JWT（HMAC），验签取 username 返回标准 OIDC 字段。
func (a *App) handleOAuthUserInfo(w http.ResponseWriter, r *http.Request) {
	rid := newRequestID()
	// 仅接受 Authorization: Bearer（RFC 6750）。不接受 query 参数 access_token，
	// 避免令牌进入 nginx access log / 浏览器历史。
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	payload, sig, ok := splitSigned(token)
	if !ok {
		writeOAuthError(w, "invalid_token", http.StatusUnauthorized)
		return
	}
	if !a.verifySig(payload, sig) {
		a.logger.Warn("rid=%s event=oauth_bad_sig", rid)
		writeOAuthError(w, "invalid_token", http.StatusUnauthorized)
		return
	}
	user, email, expire, err := parseTokenPayload(payload)
	if err != nil || expire <= time.Now().Unix() {
		a.logger.Warn("rid=%s event=oauth_token_expired", rid)
		writeOAuthError(w, "invalid_token", http.StatusUnauthorized)
		return
	}
	if email == "" {
		email = user + "@artifactory.local" // 兼容旧令牌无邮箱
	}
	a.logger.Info("rid=%s event=oauth_userinfo_ok user=%s", rid, user)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"sub":                user,
		"preferred_username": user,
		"name":               user,
		"email":              email,
	})
}

// writeOAuthError 按 OAuth 规范返回错误 JSON。
func writeOAuthError(w http.ResponseWriter, code string, status int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code})
}

func (a *App) handleHealth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, `{"status":"ok"}`)
}

func main() {
	cfgPath := "/etc/sso-middleware/config.json"
	if len(os.Args) > 1 {
		cfgPath = os.Args[1]
	}
	cfg, err := loadConfig(cfgPath)
	if err != nil {
		log.Fatalf("config error: %v", err)
	}
	key, err := os.ReadFile(cfg.HMACKeyPath)
	if err != nil {
		log.Fatalf("read hmac key: %v", err)
	}
	key = []byte(strings.TrimSpace(string(key)))
	if len(key) < 32 {
		log.Fatalf("hmac key too short: %d bytes", len(key))
	}
	cli, err := buildHTTPClient(cfg)
	if err != nil {
		log.Fatalf("http client: %v", err)
	}
	logger := newAppLogger(cfg.LogLevel, cfg.LogFilePath)
	// 所有出站 HTTP 调用统一经 loggingTransport，DEBUG 级记录完整请求/响应。
	cli.Transport = wrapLoggingTransport(cli.Transport, logger)

	app := &App{
		cfg:     cfg,
		hmacKey: key,
		httpCLI: cli,
		limiter: newRateLimiter(),
		logger:  logger,
	}

	// 后台定期清理限流记录，防内存无限增长（OAuth 状态已无状态化）。
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			app.cleanupStale()
		}
	}()

	mux := http.NewServeMux()
	mux.HandleFunc("/sso", app.handleSSO)
	mux.HandleFunc("/sso/oauth/authorize", app.handleOAuthAuthorize)
	mux.HandleFunc("/sso/oauth/token", app.handleOAuthToken)
	mux.HandleFunc("/sso/oauth/userinfo", app.handleOAuthUserInfo)
	mux.HandleFunc("/sso/logout", app.handleLogout)
	mux.HandleFunc("/sso/health", app.handleHealth)

	app.logger.Info("listening on %s (cas_tls_verify=%v log_level=%s build=%s)", cfg.Listen, cfg.CASTLsVerify, cfg.LogLevel, BuildCommit)
	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		WriteTimeout:      20 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("serve: %v", err)
	}
}
