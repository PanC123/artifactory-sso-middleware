package main

import (
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// 模拟两个独立节点（不同 App 实例），用同一把 hmac key。
// 验证 A 节点 seal 的 sid/code 能被 B 节点 unseal —— 证明 OAuth 状态无状态、
// 可跨节点，无需共享内存。
func TestStatelessCrossNode(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	nodeA := &App{hmacKey: key}
	nodeB := &App{hmacKey: key}

	// 节点 A 在 authorize 时 seal 出 sid（redirect_uri + state）
	redirectURI := "https://artifactory.example.com/artifactory/api/oauth2/loginResponse"
	state := "123456789~~~~https://artifactory.example.com"
	sid, err := nodeA.seal([]string{redirectURI, state}, 300)
	if err != nil {
		t.Fatalf("A seal sid: %v", err)
	}

	// 节点 B 在 CAS 回调时 unseal —— 应还原出相同字段
	fields, err := nodeB.unseal(sid)
	if err != nil {
		t.Fatalf("B unseal sid: %v", err)
	}
	if len(fields) != 2 || fields[0] != redirectURI || fields[1] != state {
		t.Fatalf("B got wrong fields: %#v", fields)
	}

	// 节点 B 发授权码（seal username+email），节点 A 在 token 端点 unseal
	code, err := nodeB.seal([]string{"user1", "user@example.com"}, 60)
	if err != nil {
		t.Fatalf("B seal code: %v", err)
	}
	cf, err := nodeA.unseal(code)
	if err != nil {
		t.Fatalf("A unseal code: %v", err)
	}
	if len(cf) != 2 || cf[0] != "user1" || cf[1] != "user@example.com" {
		t.Fatalf("A got wrong code fields: %#v", cf)
	}
}

// access_token 携带 email：签发后跨节点解析应还原 username + email + 过期时间。
func TestTokenCarriesEmail(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	nodeA := &App{hmacKey: key}
	nodeB := &App{hmacKey: key}
	tok, err := nodeA.signTokenTTL("user1", "user@example.com", 3600)
	if err != nil {
		t.Fatalf("sign token: %v", err)
	}
	payload, sig, ok := splitSigned(tok)
	if !ok || !nodeB.verifySig(payload, sig) {
		t.Fatal("token signature failed on other node")
	}
	user, email, expire, err := parseTokenPayload(payload)
	if err != nil || user != "user1" || email != "user@example.com" || expire <= 0 {
		t.Fatalf("token payload wrong: user=%q email=%q exp=%d err=%v", user, email, expire, err)
	}
}

// CAS 邮箱属性名可配置：按候选顺序取第一个非空，大小写不敏感。
func TestEmailFromCASConfigurable(t *testing.T) {
	// 模拟客户 CAS 返回 <cas:mail>
	var parsed casServiceResponse
	xmlData := `<cas:serviceResponse xmlns:cas="http://www.yale.edu/tp/cas"><cas:authenticationSuccess>` +
		`<cas:user>zhangsan</cas:user><cas:attributes>` +
		`<cas:Mail>zhangsan@corp.example.com</cas:Mail>` +
		`<cas:displayName>Zhang</cas:displayName>` +
		`</cas:attributes></cas:authenticationSuccess></cas:serviceResponse>`
	if err := xml.Unmarshal([]byte(xmlData), &parsed); err != nil {
		t.Fatalf("xml unmarshal: %v", err)
	}
	if parsed.Success == nil || len(parsed.Success.Attributes.Any) == 0 {
		t.Fatal("attributes not parsed")
	}

	// 默认候选含 mail → 应取到（大小写不敏感匹配 Mail）
	app := &App{cfg: Config{CASEmailAttributes: "mail,email"}}
	if got := app.emailFromCAS(parsed.Success.Attributes.Any); got != "zhangsan@corp.example.com" {
		t.Fatalf("default mail attr: got %q", got)
	}
	// 客户字段名特殊 → 配置该名字可取到
	app2 := &App{cfg: Config{CASEmailAttributes: "displayName"}}
	if got := app2.emailFromCAS(parsed.Success.Attributes.Any); got != "Zhang" {
		t.Fatalf("custom attr: got %q", got)
	}
	// 候选都不匹配 → 空（由调用方兜底占位邮箱）
	app3 := &App{cfg: Config{CASEmailAttributes: "userPrincipalName"}}
	if got := app3.emailFromCAS(parsed.Success.Attributes.Any); got != "" {
		t.Fatalf("no match should be empty: got %q", got)
	}
}

func TestUnsealRejectsTamperAndExpiry(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	app := &App{hmacKey: key}
	code, _ := app.seal([]string{"user1", "user@example.com"}, 60)

	// 篡改签名
	bad := code[:len(code)-2] + "xx"
	if _, err := app.unseal(bad); err == nil {
		t.Fatal("tampered token should fail")
	}

	// 过期令牌（ttl=-1）
	expired, _ := app.seal([]string{"user1"}, -1)
	if _, err := app.unseal(expired); err == nil {
		t.Fatal("expired token should fail")
	}

	// 不同密钥的节点无法解开（多节点必须共享 hmac.key）
	other := &App{hmacKey: []byte("ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff")}
	if _, err := other.unseal(code); err == nil {
		t.Fatal("different key should fail")
	}
}

// 多标签页污染场景：残留 SPA 覆盖 oauth_state Cookie 后，回调时中台应把
// Cookie 的 states 纠正回本次 state（保留 userToken），使 loginResponse 校验通过。
func TestFixOAuthStateCookie(t *testing.T) {
	app := &App{cfg: Config{}, logger: newAppLogger("INFO", "")}
	// 模拟被污染的 cookie：states 里是别的 state
	polluted := map[string]interface{}{
		"userToken": "jwt-token-xyz",
		"states":    map[string]interface{}{"999": "CAS 统一登录"},
	}
	raw, _ := json.Marshal(polluted)
	cookieVal := base64.StdEncoding.EncodeToString(raw)

	req := httptest.NewRequest("GET", "/sso?oauth_sid=x&ticket=y", nil)
	req.AddCookie(&http.Cookie{Name: "oauth_state", Value: cookieVal})
	w := httptest.NewRecorder()

	stateID := "-2653113329308745530"
	app.fixOAuthStateCookie(w, req, stateID+"~~~~https://artifactory.example.com")

	// 取响应里的 Set-Cookie: oauth_state
	var fixed string
	for _, c := range w.Result().Cookies() {
		if c.Name == "oauth_state" {
			fixed = c.Value
		}
	}
	if fixed == "" {
		t.Fatal("fixOAuthStateCookie did not set oauth_state cookie")
	}
	decoded, err := base64.StdEncoding.DecodeString(fixed)
	if err != nil {
		t.Fatalf("decode fixed cookie: %v", err)
	}
	var obj struct {
		UserToken string                 `json:"userToken"`
		States    map[string]interface{} `json:"states"`
	}
	if err := json.Unmarshal(decoded, &obj); err != nil {
		t.Fatalf("unmarshal fixed cookie: %v", err)
	}
	if obj.UserToken != "jwt-token-xyz" {
		t.Fatalf("userToken lost: %q", obj.UserToken)
	}
	if _, ok := obj.States[stateID]; !ok {
		t.Fatalf("states missing current state %s: %#v", stateID, obj.States)
	}
	if len(obj.States) != 1 {
		t.Fatalf("states should contain only current state, got %#v", obj.States)
	}
}

func TestLoadConfigServiceValidateURL(t *testing.T) {
	base := `{"public_base_url":"https://artifactory.example.com","cas_web_base":"https://cas.example.com:8443/cas/login","cas_logout_url":"https://cas.example.com:8443/cas/logout","hmac_key_path":"/etc/sso-middleware/hmac.key","oauth_client_id":"artifactory-sso","oauth_client_secret":"test-secret-12345678901234567890"`

	p := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(p, []byte(base+`}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadConfig(p); err == nil {
		t.Fatal("expected error when cas_service_validate_url missing")
	}

	for _, want := range []string{
		"https://cas.example.com:8443/cas/serviceValidate",
		"https://cas.example.com:8443/custom/p3/serviceValidate",
	} {
		cfgJSON := base + `,"cas_service_validate_url":"` + want + `"}`
		if err := os.WriteFile(p, []byte(cfgJSON), 0600); err != nil {
			t.Fatal(err)
		}
		cfg, err := loadConfig(p)
		if err != nil {
			t.Fatalf("loadConfig: %v", err)
		}
		if cfg.CASServiceValidateURL != want {
			t.Fatalf("got %q, want %q", cfg.CASServiceValidateURL, want)
		}
	}
}

func TestEmailForUser(t *testing.T) {
	cases := []struct {
		name, domain, casEmail, want string
	}{
		{"未配 email_domain 用 CAS 邮箱", "", "user1@cas.example.com", "user1@cas.example.com"},
		{"未配且 CAS 无邮箱返回空（由调用方兜底）", "", "", ""},
		{"配了 email_domain 覆盖 CAS 邮箱", "example.org", "user1@cas.example.com", "user1@example.org"},
		{"配了 email_domain 且 CAS 无邮箱也能组装", "example.org", "", "user1@example.org"},
		{"domain 带 @ 前缀自动去除", "@example.org", "x@y.com", "user1@example.org"},
		{"domain 带空白自动去除", "  example.org  ", "x@y.com", "user1@example.org"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app := &App{cfg: Config{EmailDomain: tc.domain}}
			if got := app.emailForUser("user1", tc.casEmail); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}
