package main

import (
	"bytes"
	"compress/flate"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/beevik/etree"
	dsig "github.com/russellhaering/goxmldsig"
)

// 生成测试用 RSA 密钥与自签证书 PEM。
func testSigningMaterial(t *testing.T) (*rsa.PrivateKey, []byte) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "test-idp"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	return key, certPEM
}

// 构造一个标准 AuthnRequest 的 Redirect binding 编码值。
func encodeAuthnRequest(t *testing.T, id, issuer, acs string) string {
	t.Helper()
	doc := etree.NewDocument()
	root := doc.CreateElement("samlp:AuthnRequest")
	root.CreateAttr("xmlns:samlp", samlProtocolNS)
	root.CreateAttr("xmlns:saml", samlAssertionNS)
	root.CreateAttr("ID", id)
	root.CreateAttr("Version", "2.0")
	root.CreateAttr("IssueInstant", time.Now().UTC().Format(time.RFC3339))
	root.CreateAttr("AssertionConsumerServiceURL", acs)
	iss := root.CreateElement("saml:Issuer")
	iss.SetText(issuer)
	raw, _ := doc.WriteToBytes()
	var buf bytes.Buffer
	zw, _ := flate.NewWriter(&buf, flate.DefaultCompression)
	_, _ = zw.Write(raw)
	_ = zw.Close()
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

func TestParseAuthnRequest(t *testing.T) {
	enc := encodeAuthnRequest(t, "_req123", "https://artifactory.example.com", "https://artifactory.example.com/ui/api/v1/auth/saml/loginResponse/cas")
	req, err := parseAuthnRequest(enc)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if req.ID != "_req123" {
		t.Fatalf("ID = %q", req.ID)
	}
	if req.Issuer != "https://artifactory.example.com" {
		t.Fatalf("Issuer = %q", req.Issuer)
	}
	if !strings.HasSuffix(req.ACSURL, "/loginResponse/cas") {
		t.Fatalf("ACSURL = %q", req.ACSURL)
	}
}

func TestBuildSignedResponse(t *testing.T) {
	key, certPEM := testSigningMaterial(t)
	app := &App{
		cfg: Config{
			SAMLEntityID: "https://artifactory.example.com/sso/saml/metadata",
			SAMLACSURL:   "https://artifactory.example.com/ui/api/v1/auth/saml/loginResponse/cas",
			PublicBaseURL: "https://artifactory.example.com",
			ResponseTTL:  300,
		},
		signKey:  key,
		signCert: certPEM,
		signCtx:  newTestSignCtx(key, certPEM),
	}
	req := &samlRequest{
		ID:      "_req123",
		Issuer:  "https://artifactory.example.com",
		ACSURL:  "https://artifactory.example.com/ui/api/v1/auth/saml/loginResponse/cas",
		RelayState: "",
	}
	respB64, err := app.buildSignedResponse(req, "user1", "user@example.com")
	if err != nil {
		t.Fatalf("build response: %v", err)
	}
	raw, err := base64.StdEncoding.DecodeString(respB64)
	if err != nil {
		t.Fatalf("decode response: %v", err)
	}

	// 验证 response XML 结构关键字段
	doc := etree.NewDocument()
	if err := doc.ReadFromBytes(raw); err != nil {
		t.Fatalf("parse response xml: %v", err)
	}
	root := doc.Root()
	if root.Tag != "Response" {
		t.Fatalf("root = %q", root.Tag)
	}
	if root.SelectAttrValue("InResponseTo", "") != "_req123" {
		t.Fatal("InResponseTo missing")
	}
	if root.SelectAttrValue("Destination", "") != req.ACSURL {
		t.Fatal("Destination mismatch")
	}
	// 找 Assertion 里的 Signature（按 local name，避开 etree 路径语法）
	assertion := findDescByLocal(root, "Assertion")
	if assertion == nil {
		t.Fatal("no Assertion")
	}
	sig := findChildByLocal(assertion, "Signature")
	if sig == nil {
		t.Fatal("Assertion not signed")
	}
	// 验证用户名和邮箱
	nameID := findDescByLocal(assertion, "NameID")
	if nameID == nil || nameID.Text() != "user1" {
		t.Fatalf("NameID = %v", nameID)
	}
	t.Logf("signed response OK, size=%d bytes", len(raw))

	// 用 exclusive c14n 验证签名（与 Artifactory/OpenSAML 一致）。
	// 关键：从重新解析的完整 XML 里提取 Assertion 验签，复现 Artifactory 的行为。
	certBlock, _ := pem.Decode(certPEM)
	cert, err := x509.ParseCertificate(certBlock.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	valCtx := dsig.NewDefaultValidationContext(&dsig.MemoryX509CertificateStore{Roots: []*x509.Certificate{cert}})
	valCtx.IdAttribute = "ID"
	if _, err := valCtx.Validate(assertion); err != nil {
		t.Fatalf("assertion signature verification failed: %v", err)
	}
	t.Log("assertion signature verified with exclusive c14n")
}

func newTestSignCtx(key *rsa.PrivateKey, certPEM []byte) *dsig.SigningContext {
	ctx := dsig.NewDefaultSigningContext(&fileKeyStore{key: key, cert: certPEM})
	ctx.Canonicalizer = dsig.MakeC14N10ExclusiveCanonicalizerWithPrefixList("")
	return ctx
}

func TestSealUnsealContext(t *testing.T) {
	app := &App{hmacKey: []byte("0123456789abcdef0123456789abcdef")}
	token, err := app.seal([]string{"_req", "https://sp", "https://acs", "relay"}, 300)
	if err != nil {
		t.Fatal(err)
	}
	fields, err := app.unseal(token)
	if err != nil {
		t.Fatal(err)
	}
	if len(fields) != 4 || fields[0] != "_req" || fields[3] != "relay" {
		t.Fatalf("fields = %#v", fields)
	}
	// 篡改
	bad := token[:len(token)-2] + "xx"
	if _, err := app.unseal(bad); err == nil {
		t.Fatal("tampered token should fail")
	}
}

func TestValidateSPRequest(t *testing.T) {
	app := &App{cfg: Config{
		PublicBaseURL: "https://artifactory.example.com",
		SPEntityID:    "cas",
	}}
	// 合法：实测 Artifactory 7.x 的 ACS（含 :443）+ Issuer=cas
	good := &samlRequest{
		Issuer: "cas",
		ACSURL: "https://artifactory.example.com:443/artifactory/webapp/saml/loginResponse",
	}
	if err := app.validateSPRequest(good); err != nil {
		t.Fatalf("valid request rejected: %v", err)
	}
	// 非法 Issuer
	bad := &samlRequest{Issuer: "evil", ACSURL: good.ACSURL}
	if err := app.validateSPRequest(bad); err == nil {
		t.Fatal("bad issuer should be rejected")
	}
	// 外部 ACS（签名外带攻击）
	bad = &samlRequest{Issuer: "cas", ACSURL: "https://evil.com/steal"}
	if err := app.validateSPRequest(bad); err == nil {
		t.Fatal("external ACS should be rejected")
	}
	// http ACS（降级）
	bad = &samlRequest{Issuer: "cas", ACSURL: "http://artifactory.example.com/acs"}
	if err := app.validateSPRequest(bad); err == nil {
		t.Fatal("http ACS should be rejected")
	}
	// 空 ACS 走配置兜底，允许
	empty := &samlRequest{Issuer: "cas", ACSURL: ""}
	if err := app.validateSPRequest(empty); err != nil {
		t.Fatalf("empty ACS should be allowed: %v", err)
	}
}

func TestIsLocalURL(t *testing.T) {
	app := &App{cfg: Config{PublicBaseURL: "https://artifactory.example.com"}}
	if !app.isLocalURL("https://artifactory.example.com/sso/saml/sso?SAMLRequest=x") {
		t.Fatal("local url rejected")
	}
	if !app.isLocalURL("https://artifactory.example.com:443/sso/saml/sso") {
		t.Fatal("local url with :443 rejected")
	}
	if app.isLocalURL("https://evil.com/sso") {
		t.Fatal("external url accepted")
	}
	if app.isLocalURL("http://artifactory.example.com/sso") {
		t.Fatal("http url accepted")
	}
}

func TestLoadConfigServiceValidateURL(t *testing.T) {
	base := `{"public_base_url":"https://artifactory.example.com"`

	p := filepath.Join(t.TempDir(), "config.json")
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
