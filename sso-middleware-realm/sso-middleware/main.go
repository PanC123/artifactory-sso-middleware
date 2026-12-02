// sso-middleware 是一个微型 SSO 中台：接收 CAS ticket，验票后签发一次性令牌，
// 调用 Artifactory UI 登录接口建立会话，并把会话 Cookie 透传给浏览器。
// 设计目标：所有静态秘密离开前端与源码，外部只看到 artifactory.example.com 一个域名。
package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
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
	SsoButtonURL     string `json:"sso_button_url"`     // 登录页 SSO 按钮跳转地址
	ArtifactoryLogin string `json:"artifactory_login"`  // UI 登录接口
	ArtifactoryLogout string `json:"artifactory_logout"` // UI 登出接口
	HMACKeyPath      string `json:"hmac_key_path"`      // 共享密钥文件
	TokenTTL         int    `json:"token_ttl_seconds"`  // 令牌有效期（秒）
	RatePerMin       int    `json:"rate_per_min"`       // 单 IP 每分钟请求上限
	CASTLsVerify     bool   `json:"cas_tls_verify"`     // 中台调 CAS 是否校验证书
	CASCAFile        string `json:"cas_ca_file"`        // 可选：CAS CA 证书路径，未配用 OS 信任库
	LogLevel         string `json:"log_level"`          // 可选：DEBUG/INFO/WARN/ERROR，默认 INFO
	LogFilePath      string `json:"log_file_path"`       // 可选：日志文件路径，配了则写文件，否则写 stdout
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

// appLogger 提供按级别过滤的日志输出，底层交给标准库 log（写 stdout → systemd journal）。
// 切割与保留由 journald 负责，应用只负责分级与前缀。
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

// App 持有运行时状态。
type App struct {
	cfg       Config
	hmacKey   []byte
	httpCLI   *http.Client
	limiter   *rateLimiter
	logger    *appLogger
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

func loadConfig(path string) (Config, error) {
	var cfg Config
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg, fmt.Errorf("read config %s: %w", path, err)
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return cfg, fmt.Errorf("parse config: %w", err)
	}
	// 必填：Artifactory 域名 + CAS 全套 + 密钥路径。Artifactory 相关 URL 自动派生。
	if cfg.PublicBaseURL == "" || cfg.CASWebBase == "" || cfg.CASServiceValidateURL == "" ||
		cfg.CASLogoutURL == "" || cfg.HMACKeyPath == "" {
		return cfg, errors.New("config missing required field (public_base_url / cas_* / hmac_key_path)")
	}
	base := strings.TrimRight(cfg.PublicBaseURL, "/")
	// 派生字段：用户显式配置了则保留（如 post_logout_url 可覆盖），否则自动填充。
	if cfg.ServiceURL == "" {
		cfg.ServiceURL = base + "/sso"
	}
	if cfg.PostLogoutURL == "" {
		cfg.PostLogoutURL = base // 登出回根路径，重新触发登录判断
	}
	if cfg.SsoButtonURL == "" {
		cfg.SsoButtonURL = strings.TrimRight(cfg.CASWebBase, "/") + "?service=" + url.QueryEscape(cfg.ServiceURL)
	}
	if cfg.ArtifactoryLogin == "" {
		cfg.ArtifactoryLogin = base + "/ui/api/v1/ui/auth/login?_spring_security_remember_me=true"
	}
	if cfg.ArtifactoryLogout == "" {
		cfg.ArtifactoryLogout = base + "/ui/auth/logout"
	}
	if cfg.Listen == "" {
		cfg.Listen = "127.0.0.1:9000"
	}
	if cfg.TokenTTL <= 0 {
		cfg.TokenTTL = 60
	}
	if cfg.RatePerMin <= 0 {
		cfg.RatePerMin = 60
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
type casServiceResponse struct {
	Success *struct {
		User string `xml:"user"`
	} `xml:"authenticationSuccess"`
	Failure *struct {
		Code string `xml:"code,attr"`
	} `xml:"authenticationFailure"`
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

func (a *App) validateTicket(ticket string) (string, error) {
	u := a.cfg.CASServiceValidateURL + "?ticket=" +
		url.QueryEscape(ticket) + "&service=" + url.QueryEscape(a.cfg.ServiceURL)
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		return "", fmt.Errorf("CAS request build: %w", err)
	}
	applyBrowserHeaders(req, a.cfg.ServiceURL)
	resp, err := a.httpCLI.Do(req)
	if err != nil {
		return "", fmt.Errorf("CAS request: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", fmt.Errorf("CAS read: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("CAS status %d", resp.StatusCode)
	}
	var parsed casServiceResponse
	if err := xml.Unmarshal(normalizeCASBody(body), &parsed); err != nil {
		a.logger.Debug("event=cas_validate_body content_type=%s body=%s",
			logSafe(resp.Header.Get("Content-Type")), logSafeN(string(body), 1024))
		return "", fmt.Errorf("CAS xml: %w", err)
	}
	if parsed.Success == nil || parsed.Success.User == "" {
		code := "UNKNOWN"
		if parsed.Failure != nil {
			code = parsed.Failure.Code
		}
		return "", fmt.Errorf("CAS auth failure: %s", code)
	}
	return strings.TrimSpace(parsed.Success.User), nil
}

// signToken 生成 username|expire|nonce 的 HMAC-SHA256 令牌，供 realm 验签。
func (a *App) signToken(username string) (string, error) {
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	expire := time.Now().Add(time.Duration(a.cfg.TokenTTL) * time.Second).Unix()
	payload := username + "|" + strconv.FormatInt(expire, 10) + "|" +
		base64.RawURLEncoding.EncodeToString(nonce)
	mac := hmac.New(sha256.New, a.hmacKey)
	mac.Write([]byte(payload))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return base64.RawURLEncoding.EncodeToString([]byte(payload)) + "." + sig, nil
}

// artifactoryLogin 用一次性令牌调用 UI 登录接口，返回上游响应。
func (a *App) artifactoryLogin(username, token string) (*http.Response, error) {
	body, err := json.Marshal(map[string]string{
		"user":     username,
		"password": token,
		"type":     "login",
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodPost, a.cfg.ArtifactoryLogin, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	req.Header.Set("Request-Agent", "artifactoryUI")
	applyBrowserHeaders(req, strings.TrimRight(a.cfg.PublicBaseURL, "/")+"/ui/")
	req.Header.Set("Origin", strings.TrimRight(a.cfg.PublicBaseURL, "/"))
	return a.httpCLI.Do(req)
}

// artifactoryLogout 模拟浏览器登出：带会话 Cookie 调 UI 登出接口，透传其 Set-Cookie。
func (a *App) artifactoryLogout(r *http.Request) (*http.Response, error) {
	req, err := http.NewRequest(http.MethodPost, a.cfg.ArtifactoryLogout, nil)
	if err != nil {
		return nil, err
	}
	// 透传浏览器的会话 Cookie，让上游能定位并清除服务端会话。
	if cookie := r.Header.Get("Cookie"); cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	applyBrowserHeaders(req, strings.TrimRight(a.cfg.PublicBaseURL, "/")+"/ui/")
	req.Header.Set("Origin", strings.TrimRight(a.cfg.PublicBaseURL, "/"))
	return a.httpCLI.Do(req)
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

func clientIP(r *http.Request) string {
	if x := r.Header.Get("X-Forwarded-For"); x != "" {
		return strings.TrimSpace(strings.Split(x, ",")[0])
	}
	return strings.Split(r.RemoteAddr, ":")[0]
}

// sessionInfo 判断请求是否携带有效会话，返回 (是否登录, 用户名)。
// 依据与浏览器一致：会话 Cookie 存在且未过期。ACCESSTOKEN 是 JWT，
// 解析其 exp 判断有效期；REMEMBER_ME Cookie 是加密串，只看存在性。
func sessionInfo(r *http.Request) (bool, string) {
	for _, name := range []string{"ACCESSTOKEN", "SPRING_SECURITY_REMEMBER_ME_COOKIE"} {
		c, err := r.Cookie(name)
		if err != nil || c.Value == "" {
			continue
		}
		if name == "ACCESSTOKEN" {
			if exp, user, ok := parseJWT(c.Value); ok {
				if exp <= time.Now().Unix() {
					continue // 已过期
				}
				return true, user
			}
			// 解析失败视为不可信，继续看下一个 Cookie
			continue
		}
		return true, "" // remember-me 加密串无法本地解析，存在即视为登录
	}
	return false, ""
}

// parseJWT 仅解析 payload（不校验签名，签名由 Artifactory 后端负责），取 exp 与 sub。
func parseJWT(token string) (int64, string, bool) {
	parts := strings.Split(token, ".")
	if len(parts) < 2 {
		return 0, "", false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return 0, "", false
	}
	var claims struct {
		Exp int64  `json:"exp"`
		Sub string `json:"sub"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return 0, "", false
	}
	return claims.Exp, claims.Sub, true
}

// handleSSO 是核心入口：无 ticket 送 CAS 登录；有 ticket 验票、签发令牌、建会话。
func (a *App) handleSSO(w http.ResponseWriter, r *http.Request) {
	rid := newRequestID()
	if !a.limiter.allow(clientIP(r), a.cfg.RatePerMin, time.Minute) {
		a.logger.Warn("rid=%s event=rate_limited ip=%s", rid, clientIP(r))
		a.writeErrorPage(w, rid)
		return
	}

	ticket := r.URL.Query().Get("ticket")
	if ticket == "" {
		// 已带有效会话则直接放行，避免把已登录用户再次送去 CAS。
		if ok, user := sessionInfo(r); ok {
			a.logger.Info("rid=%s event=sso_already_logged_in user=%s", rid, user)
			http.Redirect(w, r, strings.TrimRight(a.cfg.PublicBaseURL, "/")+"/ui/", http.StatusFound)
			return
		}
		target := a.cfg.CASWebBase + "?service=" + url.QueryEscape(a.cfg.ServiceURL)
		a.logger.Info("rid=%s event=redirect_to_cas", rid)
		http.Redirect(w, r, target, http.StatusFound)
		return
	}

	username, err := a.validateTicket(ticket)
	if err != nil {
		// 错误细节只进日志，页面不回显。
		a.logger.Error("rid=%s event=ticket_failed err=%q", rid, err.Error())
		a.writeErrorPage(w, rid)
		return
	}

	// 放行所有 CAS 用户（当前策略）。如需白名单，在此处按 username 判断。
	if username == "" || strings.EqualFold(username, "anonymous") {
		a.logger.Warn("rid=%s event=reject_user", rid)
		a.writeErrorPage(w, rid)
		return
	}

	token, err := a.signToken(username)
	if err != nil {
		a.logger.Error("rid=%s event=sign_failed user=%s err=%q", rid, username, err.Error())
		a.writeErrorPage(w, rid)
		return
	}

	resp, err := a.artifactoryLogin(username, token)
	if err != nil {
		a.logger.Error("rid=%s event=artifactory_login_failed user=%s err=%q", rid, username, err.Error())
		a.writeErrorPage(w, rid)
		return
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))

	if resp.StatusCode < 200 || resp.StatusCode >= 400 {
		a.logger.Debug("rid=%s event=artifactory_login_status user=%s status=%d", rid, username, resp.StatusCode)
		a.writeErrorPage(w, rid)
		return
	}

	// 透传上游会话 Cookie：去掉 Domain 让浏览器按当前 host 存储，保留其余属性。
	for _, c := range resp.Cookies() {
		nc := &http.Cookie{
			Name:     c.Name,
			Value:    c.Value,
			Path:     c.Path,
			HttpOnly: c.HttpOnly,
			Secure:   c.Secure,
			SameSite: c.SameSite,
			Expires:  c.Expires,
			MaxAge:   c.MaxAge,
		}
		if nc.Path == "" {
			nc.Path = "/"
		}
		http.SetCookie(w, nc)
	}

	a.logger.Info("rid=%s event=login_ok user=%s", rid, username)
	http.Redirect(w, r, strings.TrimRight(a.cfg.PublicBaseURL, "/")+"/ui/", http.StatusFound)
}

// casLogoutURL 构造 CAS 登出地址，清 TGC 后 service 回跳到指定地址。
func (a *App) casLogoutURL(back string) string {
	target := a.cfg.CASLogoutURL
	if target == "" {
		target = strings.TrimSuffix(a.cfg.CASWebBase, "/login") + "/logout"
	}
	return target + "?service=" + url.QueryEscape(back)
}

// ssoButtonURL 返回登录页 SSO 按钮的跳转地址（CAS 登录入口）。
func (a *App) ssoButtonURL() string {
	if a.cfg.SsoButtonURL != "" {
		return a.cfg.SsoButtonURL
	}
	return a.cfg.CASWebBase + "?service=" + url.QueryEscape(a.cfg.ServiceURL)
}

// clearSessionCookies 清除所有 Artifactory 会话 Cookie。
func clearSessionCookies(w http.ResponseWriter) {
	for _, name := range []string{"ACCESSTOKEN", "REFRESHTOKEN", "SPRING_SECURITY_REMEMBER_ME_COOKIE", "JSESSIONID"} {
		http.SetCookie(w, &http.Cookie{Name: name, Value: "", Path: "/", MaxAge: -1, Expires: time.Unix(0, 0)})
	}
}

// handleLogout (/sso/logout) 只做一件事：302 到 CAS logout 清除 TGC。
// 清 Artifactory 本地会话由前端 XHR 调 Artifactory 原生 logout 完成（职责分离）。
// 浏览器主导航到此（sub_filter 注入的 window.location.assign），CAS 清会话后
// service 回跳 post_logout_url（/ui/login/ 备选页）。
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

// handleLoginRelated (/sso/login-related) 模拟 Artifactory 的 loginRelatedData 接口。
// ssoProviderLink 指向 CAS login，供备选登录页的 SSO 按钮使用（登出已不依赖此字段）。
func (a *App) handleLoginRelated(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"canRememberMe":   true,
		"ssoProviderLink": a.ssoButtonURL(),
		"ssoLoginLink":    a.ssoButtonURL(), // 兼容字段
	})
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

	mux := http.NewServeMux()
	mux.HandleFunc("/sso", app.handleSSO)
	mux.HandleFunc("/sso/logout", app.handleLogout)
	mux.HandleFunc("/sso/login-related", app.handleLoginRelated)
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
