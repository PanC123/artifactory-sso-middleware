// sso-middleware-v3：SAML 中转中台。
// 伪装成标准 SAML 2.0 IdP，让 Artifactory 用原生 SAML SSO 对接；后端桥接 CAS。
// Artifactory 作为 SP 发 AuthnRequest（Redirect binding），中台验 CAS 后签发
// 带签名的 SAML Response（POST binding）回投到 Artifactory 的 ACS。
// 无插件、不改前端磁盘文件、状态自包含（seal 令牌）支持多节点横向扩展。
package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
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
	"strings"
	"sync"
	"time"

	dsig "github.com/russellhaering/goxmldsig"
)

// BuildCommit 由构建脚本通过 -ldflags -X 注入（git commit）；未注入时为 dev。
var BuildCommit = "dev"

// ============ 配置 ============

type Config struct {
	Listen          string `json:"listen"`            // 监听地址，仅回环
	PublicBaseURL   string `json:"public_base_url"`   // artifactory.example.com
	CASWebBase      string `json:"cas_web_base"`      // CAS 登录页
	CASServiceValidateURL string `json:"cas_service_validate_url"` // CAS serviceValidate 完整端点（必填）
	CASLogoutURL    string `json:"cas_logout_url"`    // CAS 登出
	HMACKeyPath     string `json:"hmac_key_path"`     // 自包含令牌签名密钥（复用 V2 的）
	SAMLKeyPath     string `json:"saml_key_path"`     // SAML 签名私钥 PEM（RSA）
	SAMLCertPath    string `json:"saml_cert_path"`    // SAML 签名证书 PEM（与私钥配对）
	SAMLEntityID    string `json:"saml_entity_id"`    // IdP Entity ID（Issuer）
	SAMLACSURL      string `json:"saml_acs_url"`      // Artifactory ACS（默认 base + /ui/api/v1/auth/saml/loginResponse/cas）
	SPEntityID      string `json:"sp_entity_id"`      // SP 的 Issuer（Artifactory SAML Display Name，默认 cas）
	SPInitURL       string `json:"sp_init_url"`       // 模拟点击 SAML 按钮的触发 URL（从 loginRelatedData 抓取）
	CASEmailAttributes string `json:"cas_email_attributes"`
	EmailDomain        string `json:"email_domain"`        // 可选：配置后邮箱优先用 username@email_domain，覆盖 CAS 返回的邮箱
	CASTLsVerify    bool   `json:"cas_tls_verify"`
	CASCAFile       string `json:"cas_ca_file"`
	RatePerMin      int    `json:"rate_per_min"`
	LogLevel        string `json:"log_level"`
	LogFilePath      string `json:"log_file_path"`       // 可选：日志文件路径，配了则写文件，否则写 stdout
	ResponseTTL     int    `json:"response_ttl"` // Assertion 有效秒，默认 300
}

// loadConfig 读取配置并派生默认值。
func loadConfig(path string) (Config, error) {
	var c Config
	b, err := os.ReadFile(path)
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, err
	}
	base := strings.TrimRight(c.PublicBaseURL, "/")
	if c.SAMLACSURL == "" {
		c.SAMLACSURL = base + "/ui/api/v1/auth/saml/loginResponse/cas"
	}
	if c.SPEntityID == "" {
		c.SPEntityID = "cas" // 与 Artifactory SAML Display Name 一致
	}
	if c.SAMLEntityID == "" {
		c.SAMLEntityID = base + "/sso/saml/metadata" // IdP entityID 用 metadata URL
	}
	if c.CASEmailAttributes == "" {
		c.CASEmailAttributes = "mail,email,userPrincipalName,user_email"
	}
	if c.ResponseTTL <= 0 {
		c.ResponseTTL = 300
	}
	if c.RatePerMin <= 0 {
		c.RatePerMin = 60
	}
	return c, nil
}

// ============ 日志 ============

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

type appLogger struct {
	l     *log.Logger
	level logLevel
	file  *os.File    // 非 nil 时持有日志文件句柄
	diag  *diagBuffer // 非 nil 时记录诊断信息供错误页展示（仅 DEBUG）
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

// ============ 运行时状态 ============

// App 无内存会话：SAML 请求上下文全部编码进 seal 令牌，随 CAS 回调往返。
type App struct {
	cfg       Config
	hmacKey   []byte
	signKey   *rsa.PrivateKey
	signCert  []byte
	signCtx   *dsig.SigningContext
	httpCLI   *http.Client
	limiter   *rateLimiter
	logger    *appLogger
}

func newRateLimiter() *rateLimiter { return &rateLimiter{visits: map[string][]time.Time{}} }

type rateLimiter struct {
	mu     sync.Mutex
	visits map[string][]time.Time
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

// ============ 自包含令牌（复用 V2 seal/unseal）============

type sealedFields struct {
	V   []string `json:"v"`
	Exp int64    `json:"exp"`
}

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

func (a *App) unseal(token string) ([]string, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return nil, errors.New("bad token format")
	}
	payloadB64, sig := parts[0], parts[1]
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

// ============ 通用工具 ============

var browserUA = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"

func applyBrowserHeaders(req *http.Request, referer string) {
	req.Header.Set("User-Agent", browserUA)
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
}

// logSafe 清理日志中的控制字符并限长，防止不可信输入（用户名/CAS 属性/错误串）注入日志。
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

func newRequestID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// clientIP 取客户端 IP 用于限流。本服务只监听 127.0.0.1，唯一调用方是本机 nginx，
// 因此信任 nginx 覆盖设置的 X-Real-IP（$remote_addr），不信任客户端可控的 XFF。
func clientIP(r *http.Request) string {
	if x := strings.TrimSpace(r.Header.Get("X-Real-IP")); x != "" {
		return strings.TrimSpace(strings.Split(x, ",")[0])
	}
	return strings.Split(r.RemoteAddr, ":")[0]
}

// writeErrorPage 返回错误页。生产（INFO 及以上）只给可追溯 ID，不回显内部原因；
// DEBUG 模式额外展示诊断信息：最近出站 HTTP 调用详情 + WARN/ERROR 日志 + 调用栈。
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

// ============ CAS 桥接（复用 V2）============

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

// validateTicket 调 CAS serviceValidate，返回用户名与邮箱。
func (a *App) validateTicket(ticket, service string) (username, email string, err error) {
	u := a.cfg.CASServiceValidateURL + "?ticket=" +
		url.QueryEscape(ticket) + "&service=" + url.QueryEscape(service)
	req, e := http.NewRequest(http.MethodGet, u, nil)
	if e != nil {
		return "", "", fmt.Errorf("CAS request build: %w", e)
	}
	applyBrowserHeaders(req, a.cfg.PublicBaseURL+"/sso")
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
		// 取前 1024 字节并清理控制字符，避免敏感信息全量落盘；log_level=DEBUG 才输出。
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

// ============ SAML 签名 KeyStore ============

type fileKeyStore struct {
	key  *rsa.PrivateKey
	cert []byte // DER 格式（XMLDSig 要求 X509Certificate 里放 DER 的 base64）
}

func (s *fileKeyStore) GetKeyPair() (*rsa.PrivateKey, []byte, error) {
	// s.cert 是 PEM；XMLDSig 的 X509Certificate 元素要放 DER 的 base64，
	// 故这里返回 DER（若传入已是 DER 则原样）。
	der := pemBlock(s.cert, "CERTIFICATE")
	if der == nil {
		der = s.cert
	}
	return s.key, der, nil
}

func loadSigningMaterial(keyPath, certPath string) (*rsa.PrivateKey, []byte, error) {
	keyPEM, err := os.ReadFile(keyPath)
	if err != nil {
		return nil, nil, fmt.Errorf("read saml key: %w", err)
	}
	certPEM, err := os.ReadFile(certPath)
	if err != nil {
		return nil, nil, fmt.Errorf("read saml cert: %w", err)
	}
	// 用 x509 解析私钥（支持 PKCS1/PKCS8）
	var key *rsa.PrivateKey
	if block := pemBlock(keyPEM, "RSA PRIVATE KEY"); block != nil {
		key, err = x509.ParsePKCS1PrivateKey(block)
	} else if block := pemBlock(keyPEM, "PRIVATE KEY"); block != nil {
		var iface interface{}
		iface, err = x509.ParsePKCS8PrivateKey(block)
		if err == nil {
			var ok bool
			key, ok = iface.(*rsa.PrivateKey)
			if !ok {
				return nil, nil, errors.New("saml key is not RSA")
			}
		}
	} else {
		return nil, nil, errors.New("unsupported saml key format")
	}
	if err != nil {
		return nil, nil, fmt.Errorf("parse saml key: %w", err)
	}
	return key, certPEM, nil
}

// pemBlock 从 PEM 文本里取指定类型的 DER。
func pemBlock(pemBytes []byte, typ string) []byte {
	marker := "-----BEGIN " + typ + "-----"
	s := string(pemBytes)
	i := strings.Index(s, marker)
	if i < 0 {
		return nil
	}
	rest := s[i+len(marker):]
	end := strings.Index(rest, "-----END")
	if end < 0 {
		return nil
	}
	body := strings.ReplaceAll(strings.ReplaceAll(rest[:end], "\r", ""), "\n", "")
	body = strings.TrimSpace(body)
	b, err := base64.StdEncoding.DecodeString(body)
	if err != nil {
		return nil
	}
	return b
}

// ============ SAML 消息处理 ============
// 后续文件 saml.go 继续
