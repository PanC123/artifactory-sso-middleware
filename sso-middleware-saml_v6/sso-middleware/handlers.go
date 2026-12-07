package main

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	dsig "github.com/russellhaering/goxmldsig"
)

// ===== /sso/saml/sso —— SP-initiated 入口（Artifactory 带 AuthnRequest 跳来）=====
// 流程：解析 AuthnRequest → 把上下文封进 seal 令牌 → 302 到 CAS 登录。
func (a *App) handleSAMLLogin(w http.ResponseWriter, r *http.Request) {
	rid := newRequestID()
	if !a.limiter.allow(clientIP(r), a.cfg.RatePerMin, time.Minute) {
		a.logger.Warn("rid=%s event=rate_limited ip=%s", rid, logSafe(clientIP(r)))
		a.writeErrorPage(w, rid)
		return
	}
	q := r.URL.Query()
	// Redirect binding: SAMLRequest 在 query；POST binding: 在 form
	samlReqB64 := q.Get("SAMLRequest")
	if samlReqB64 == "" {
		_ = r.ParseForm()
		samlReqB64 = r.PostForm.Get("SAMLRequest")
	}
	relayState := q.Get("RelayState")
	if relayState == "" {
		relayState = r.PostForm.Get("RelayState")
	}

	req, err := parseAuthnRequest(samlReqB64)
	if err != nil {
		a.logger.Error("rid=%s event=saml_parse_request_failed err=%q", rid, logSafe(err.Error()))
		a.writeErrorPage(w, rid)
		return
	}
	req.RelayState = relayState

	// 校验 SP 来源与目标：Issuer 必须匹配配置，ACS 必须是本域名 HTTPS，
	// 防止攻击者构造 AuthnRequest 把签名断言投到外部服务器。
	if err := a.validateSPRequest(req); err != nil {
		a.logger.Warn("rid=%s event=saml_reject_sp err=%q", rid, logSafe(err.Error()))
		a.writeErrorPage(w, rid)
		return
	}

	// 上下文自包含：requestID / issuer / ACS / relayState 编码进 seal 令牌。
	// CAS service 回调时带回，无需任何内存会话（多节点可解）。
	ctxToken, err := a.seal([]string{req.ID, req.Issuer, req.ACSURL, relayState}, 300)
	if err != nil {
		a.logger.Error("rid=%s event=saml_seal_failed err=%q", rid, logSafe(err.Error()))
		a.writeErrorPage(w, rid)
		return
	}
	callback := strings.TrimRight(a.cfg.PublicBaseURL, "/") + "/sso/saml/acs?ctx=" + url.QueryEscape(ctxToken)
	target := a.cfg.CASWebBase + "?service=" + url.QueryEscape(callback)
	a.logger.Info("rid=%s event=saml_authn_request_ok req_id=%s acs=%s", rid, logSafe(req.ID), logSafe(req.ACSURL))
	http.Redirect(w, r, target, http.StatusFound)
}

// ===== /sso/saml/acs —— CAS 回调（中台侧），签 SAML Response 回投 Artifactory =====
func (a *App) handleSAMLACS(w http.ResponseWriter, r *http.Request) {
	rid := newRequestID()
	q := r.URL.Query()
	ticket, ctxToken := q.Get("ticket"), q.Get("ctx")
	if ticket == "" || ctxToken == "" {
		a.logger.Warn("rid=%s event=saml_acs_missing_params", rid)
		a.writeErrorPage(w, rid)
		return
	}

	fields, err := a.unseal(ctxToken)
	if err != nil || len(fields) != 4 {
		a.logger.Warn("rid=%s event=saml_ctx_expired", rid)
		a.writeErrorPage(w, rid)
		return
	}
	reqID, issuer, acsURL, relayState := fields[0], fields[1], fields[2], fields[3]
	svc := strings.TrimRight(a.cfg.PublicBaseURL, "/") + "/sso/saml/acs?ctx=" + url.QueryEscape(ctxToken)

	username, email, err := a.validateTicket(ticket, svc)
	if err != nil {
		a.logger.Error("rid=%s event=ticket_failed err=%q", rid, logSafe(err.Error()))
		a.writeErrorPage(w, rid)
		return
	}
	if email == "" {
		email = username + "@artifactory.local"
	}
	if username == "" || strings.EqualFold(username, "anonymous") {
		a.logger.Warn("rid=%s event=reject_user", rid)
		a.writeErrorPage(w, rid)
		return
	}

	req := &samlRequest{ID: reqID, Issuer: issuer, ACSURL: acsURL, RelayState: relayState}
	responseB64, err := a.buildSignedResponse(req, username, email)
	if err != nil {
		a.logger.Error("rid=%s event=saml_sign_response_failed user=%s err=%q", rid, logSafe(username), logSafe(err.Error()))
		a.writeErrorPage(w, rid)
		return
	}
	a.logger.Info("rid=%s event=saml_response_issued user=%s in_response_to=%s", rid, logSafe(username), logSafe(reqID))
	writeAutoPostForm(w, acsURL, responseB64, escapeAttr(relayState))
}

// ===== /sso/saml/metadata —— IdP metadata =====
func (a *App) handleMetadata(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/samlmetadata+xml")
	_, _ = w.Write(a.buildMetadata())
}

// ===== /sso/saml/spinitiated —— 全自动跳入口（模拟点击 SAML 按钮）=====
// SAML 的 AuthnRequest 只能由 SP 生成，中台不能自造。做法与 V2 的
// loginRequestPlatform 对称：服务端 POST loginRelatedData，拿 Artifactory
// 原生生成的 ssoProviderLink（里面就是带 SAMLRequest 的按钮 URL），302 过去。
// 这样等价用户点击 SAML 按钮，AuthnRequest 的 ID/ACS/Issuer 全部由 SP 生成，天然正确。
func (a *App) handleSPInitiated(w http.ResponseWriter, r *http.Request) {
	rid := newRequestID()
	link := a.cfg.SPInitURL // 手动覆盖优先
	if link == "" {
		var err error
		link, err = a.samlButtonLink()
		if err != nil {
			a.logger.Error("rid=%s event=saml_sp_init_failed err=%q", rid, logSafe(err.Error()))
			a.writeErrorPage(w, rid)
			return
		}
	}
	// 纵深防御：302 目标必须是本域，避免配置错误或异常响应导致外跳。
	if !a.isLocalURL(link) {
		a.logger.Warn("rid=%s event=saml_sp_init_reject_external", rid)
		a.writeErrorPage(w, rid)
		return
	}
	a.logger.Info("rid=%s event=saml_sp_initiated -> %s", rid, logSafe(link[:min(len(link), 80)]))
	http.Redirect(w, r, link, http.StatusFound)
}

// isLocalURL 判断 URL 是否指向 public_base_url 的 host（防开放重定向）。
func (a *App) isLocalURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	base, err := url.Parse(a.cfg.PublicBaseURL)
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Scheme, "https") && strings.EqualFold(u.Hostname(), base.Hostname())
}

// samlButtonLink 调 Artifactory 的 loginRelatedData，取出原生 SAML 按钮链接。
func (a *App) samlButtonLink() (string, error) {
	u := strings.TrimRight(a.cfg.PublicBaseURL, "/") + "/artifactory/ui/auth/loginRelatedData"
	req, err := http.NewRequest(http.MethodPost, u, strings.NewReader("{}"))
	if err != nil {
		return "", err
	}
	applyBrowserHeaders(req, a.cfg.PublicBaseURL+"/ui/login/")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	resp, err := a.httpCLI.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("loginRelatedData status %d", resp.StatusCode)
	}
	var data struct {
		SSOProviderLink string `json:"ssoProviderLink"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&data); err != nil {
		return "", err
	}
	if data.SSOProviderLink == "" {
		return "", errors.New("empty ssoProviderLink (SAML not configured?)")
	}
	return data.SSOProviderLink, nil
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// ===== /sso/saml/slo —— SAML 单点登出（中台侧）=====
// 官方文档：Artifactory 不支持签名 Logout；SAML Logout URL 配成此端点，
// 用户点登出后 XHR 清 Artifactory 会话、主导航到这里清 CAS TGC。
func (a *App) handleSAML_SLO(w http.ResponseWriter, r *http.Request) {
	rid := newRequestID()
	a.logger.Info("rid=%s event=saml_slo", rid)
	// 清 CAS TGC 后回到根路径（nginx 判无 session → 触发全自动跳）
	back := strings.TrimRight(a.cfg.PublicBaseURL, "/") + "/sso/saml/spinitiated"
	target := a.cfg.CASLogoutURL + "?service=" + url.QueryEscape(back)
	http.Redirect(w, r, target, http.StatusFound)
}

// ===== /sso/logout —— 兼容 V2 的登出（前端 sub_filter 仍注入此路径）=====
func (a *App) handleLogout(w http.ResponseWriter, r *http.Request) {
	rid := newRequestID()
	back := strings.TrimRight(a.cfg.PublicBaseURL, "/") + "/sso/saml/spinitiated"
	target := a.cfg.CASLogoutURL + "?service=" + url.QueryEscape(back)
	a.logger.Info("rid=%s event=logout", rid)
	http.Redirect(w, r, target, http.StatusFound)
}

// ===== /sso/health =====
func (a *App) handleHealth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, `{"status":"ok"}`)
}

// ===== 路由注册 =====
func (a *App) routes() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/sso/saml/sso", a.handleSAMLLogin)
	mux.HandleFunc("/sso/saml/acs", a.handleSAMLACS)
	mux.HandleFunc("/sso/saml/metadata", a.handleMetadata)
	mux.HandleFunc("/sso/saml/spinitiated", a.handleSPInitiated)
	mux.HandleFunc("/sso/saml/slo", a.handleSAML_SLO)
	mux.HandleFunc("/sso/logout", a.handleLogout)
	mux.HandleFunc("/sso/health", a.handleHealth)
	return mux
}

// ===== main =====
func main() {
	cfgPath := "/etc/sso-middleware-v3/config.json"
	if len(os.Args) > 1 {
		cfgPath = os.Args[1]
	}
	cfg, err := loadConfig(cfgPath)
	if err != nil {
		log.Fatalf("config error: %v", err)
	}
	hmacKey, err := os.ReadFile(cfg.HMACKeyPath)
	if err != nil {
		log.Fatalf("read hmac key: %v", err)
	}
	hmacKey = []byte(strings.TrimSpace(string(hmacKey)))
	if len(hmacKey) < 32 {
		log.Fatalf("hmac key too short: %d", len(hmacKey))
	}
	signKey, signCert, err := loadSigningMaterial(cfg.SAMLKeyPath, cfg.SAMLCertPath)
	if err != nil {
		log.Fatalf("load signing material: %v", err)
	}
	// 构建 XMLDSig 签名上下文
	// SAML/OpenSAML 互操作必须用 exclusive c14n（xml-exc-c14n#）。默认的
	// inclusive c14n11 会把继承的命名空间纳入规范化，签名时（etree 内存树）
	// 与 Artifactory 解析后的上下文不同，导致验签 digest 不一致。
	signCtx := dsig.NewDefaultSigningContext(&fileKeyStore{key: signKey, cert: signCert})
	signCtx.Canonicalizer = dsig.MakeC14N10ExclusiveCanonicalizerWithPrefixList("")

	httpCLI := &http.Client{Timeout: 20 * time.Second}
	if !cfg.CASTLsVerify {
		// 仅测试环境：跳过 CAS 证书校验。生产必须设为 true 并配 CASCAFile。
		log.Printf("[WARN] cas_tls_verify=false: CAS 证书不校验，生产环境必须开启")
		httpCLI.Transport = &http.Transport{TLSClientConfig: &tls.Config{
			InsecureSkipVerify: true, // #nosec G402 -- 显式配置，仅测试环境
			MinVersion:         tls.VersionTLS12,
		}}
	} else if cfg.CASCAFile != "" {
		roots, e := loadCARoots(cfg.CASCAFile)
		if e != nil {
			log.Fatalf("load CA file: %v", e)
		}
		httpCLI.Transport = &http.Transport{TLSClientConfig: &tls.Config{
			RootCAs:    roots,
			MinVersion: tls.VersionTLS12,
		}}
	}

	logger := newAppLogger(cfg.LogLevel, cfg.LogFilePath)
	// 所有出站 HTTP 调用统一经 loggingTransport，DEBUG 级记录完整请求/响应。
	httpCLI.Transport = wrapLoggingTransport(httpCLI.Transport, logger)

	app := &App{
		cfg:      cfg,
		hmacKey:  hmacKey,
		signCert: signCert,
		signCtx:  signCtx,
		httpCLI:  httpCLI,
		limiter:  newRateLimiter(),
		logger:   logger,
	}
	app.logger.Info("listening on %s (saml entity_id=%s acs=%s build=%s log_level=%s)", cfg.Listen, cfg.SAMLEntityID, cfg.SAMLACSURL, BuildCommit, cfg.LogLevel)
	go func() {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for range t.C {
			app.limiter.sweep(time.Minute)
		}
	}()
	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           app.routes(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	log.Fatal(srv.ListenAndServe())
}

// loadCARoots 从 PEM CA 文件构建信任库。
func loadCARoots(path string) (*x509.CertPool, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(b) {
		return nil, fmt.Errorf("no certificates in %s", path)
	}
	return pool, nil
}
