package main

import (
	"bytes"
	"compress/flate"
	"encoding/base64"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/beevik/etree"
)

// SAML 2.0 常量
const (
	samlProtocolNS = "urn:oasis:names:tc:SAML:2.0:protocol"
	samlAssertionNS = "urn:oasis:names:tc:SAML:2.0:assertion"
	samlMetadataNS  = "urn:oasis:names:tc:SAML:2.0:metadata"
	dsigNS          = "http://www.w3.org/2000/09/xmldsig#"
	nameIDUnspecified = "urn:oasis:names:tc:SAML:1.1:nameid-format:unspecified"
	cmBearer        = "urn:oasis:names:tc:SAML:2.0:cm:bearer"
	statusSuccess   = "urn:oasis:names:tc:SAML:2.0:status:Success"
	authnClass      = "urn:oasis:names:tc:SAML:2.0:ac:classes:PasswordProtectedTransport"
)

// samlRequest 是从 AuthnRequest 里提取的关键字段。
type samlRequest struct {
	ID       string // AuthnRequest 的 ID，回写为 Response 的 InResponseTo
	Issuer   string // SP entityID，回写为 Audience
	ACSURL   string // AssertionConsumerServiceURL，Response 的 Destination/Recipient
	RelayState string // 原样回传
}

// validateSPRequest 校验 AuthnRequest 的来源与目标，防止攻击者构造请求
// 把签名断言投到外部 ACS（签名外带），或伪造 Issuer。
// 注意：Artifactory 6.x 的 ACS 路径是 /artifactory/webapp/saml/loginResponse（带 :443），
// 与配置的 saml_acs_url 路径可能不同，因此只校验 scheme+hostname，不校验端口和路径。
func (a *App) validateSPRequest(req *samlRequest) error {
	if req == nil {
		return fmt.Errorf("nil request")
	}
	// Artifactory 6.x 的 AuthnRequest 里 <saml:Issuer/> 是空的（不像 7.x 带 display name），
	// 因此 v6 允许空 Issuer；非空时仍必须与配置的 SP entity id 一致，防止伪造。
	if req.Issuer != "" && req.Issuer != a.cfg.SPEntityID {
		return fmt.Errorf("unexpected SP issuer %q", req.Issuer)
	}
	// ACS 必须是 https 且 host 与 public_base_url 一致
	acsRaw := req.ACSURL
	if acsRaw == "" {
		return nil // 空 ACS 由 buildSignedResponse 用配置兜底
	}
	acs, err := url.Parse(acsRaw)
	if err != nil {
		return fmt.Errorf("bad ACS URL: %w", err)
	}
	base, err := url.Parse(a.cfg.PublicBaseURL)
	if err != nil {
		return fmt.Errorf("bad base URL: %w", err)
	}
	if !strings.EqualFold(acs.Scheme, "https") || !strings.EqualFold(acs.Hostname(), base.Hostname()) {
		return fmt.Errorf("ACS host not allowed: %q", acs.Host)
	}
	return nil
}

// findChildByLocal 按 local tag 名找直接子元素（忽略命名空间前缀）。
func findChildByLocal(parent *etree.Element, local string) *etree.Element {
	for _, c := range parent.ChildElements() {
		if c.Tag == local {
			return c
		}
	}
	return nil
}

// findDescByLocal 递归按 local tag 名找后代元素。
func findDescByLocal(parent *etree.Element, local string) *etree.Element {
	for _, c := range parent.ChildElements() {
		if c.Tag == local {
			return c
		}
		if found := findDescByLocal(c, local); found != nil {
			return found
		}
	}
	return nil
}

// parseAuthnRequest 解析 Redirect binding 的 SAMLRequest：
// base64 decode → raw DEFLATE 解压 → XML 提取属性。
func parseAuthnRequest(samlRequestB64 string) (*samlRequest, error) {
	if samlRequestB64 == "" {
		return nil, fmt.Errorf("empty SAMLRequest")
	}
	compressed, err := base64.StdEncoding.DecodeString(samlRequestB64)
	if err != nil {
		return nil, fmt.Errorf("SAMLRequest base64: %w", err)
	}
	zr := flate.NewReader(bytes.NewReader(compressed))
	defer zr.Close()
	raw, err := io.ReadAll(io.LimitReader(zr, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("SAMLRequest inflate: %w", err)
	}
	doc := etree.NewDocument()
	if err := doc.ReadFromBytes(raw); err != nil {
		return nil, fmt.Errorf("SAMLRequest xml: %w", err)
	}
	root := doc.Root()
	if root == nil || root.Tag != "AuthnRequest" {
		return nil, fmt.Errorf("not an AuthnRequest, got %q", func() string {
			if root == nil {
				return "<nil>"
			}
			return root.Tag
		}())
	}
	req := &samlRequest{
		ID:     root.SelectAttrValue("ID", ""),
		ACSURL: root.SelectAttrValue("AssertionConsumerServiceURL", ""),
	}
	// Issuer 是 <saml:Issuer> 子元素（按 local name 找，避开 etree 命名空间路径语法）
	if issuer := findChildByLocal(root, "Issuer"); issuer != nil {
		req.Issuer = issuer.Text()
	}
	if req.ID == "" {
		return nil, fmt.Errorf("AuthnRequest missing ID")
	}
	return req, nil
}

// buildSignedResponse 构造并签名 SAML Response，返回 base64(XML)。
// Assertion 签名（WantAssertionsSigned=true）；Response 本身也签名更稳妥。
func (a *App) buildSignedResponse(req *samlRequest, username, email string) (string, error) {
	now := time.Now().UTC()
	issueInstant := now.Format(time.RFC3339)
	notBefore := now.Add(-2 * time.Minute).Format(time.RFC3339)
	notOnOrAfter := now.Add(time.Duration(a.cfg.ResponseTTL) * time.Second).Format(time.RFC3339)
	responseID := "_" + randHex(16)
	assertionID := "_" + randHex(16)

	// Destination 优先用 AuthnRequest 里的 ACS，否则用配置
	destination := req.ACSURL
	if destination == "" {
		destination = a.cfg.SAMLACSURL
	}
	audience := req.Issuer
	if audience == "" {
		audience = a.cfg.PublicBaseURL
	}

	doc := etree.NewDocument()
	resp := doc.CreateElement("samlp:Response")
	resp.CreateAttr("xmlns:samlp", samlProtocolNS)
	// 注意：不在 Response 上声明 xmlns:saml，让 Assertion 完全自带命名空间，
	// 保证签名时（在 Response 内）与验签时（单独提取）的 c14n 上下文一致。
	resp.CreateAttr("ID", responseID)
	resp.CreateAttr("Version", "2.0")
	resp.CreateAttr("IssueInstant", issueInstant)
	resp.CreateAttr("Destination", destination)
	if req.ID != "" {
		resp.CreateAttr("InResponseTo", req.ID)
	}
	resp.CreateAttr("Consent", "urn:oasis:names:tc:SAML:2.0:consent:unspecified")

	issuer := resp.CreateElement("saml:Issuer")
	issuer.CreateAttr("xmlns:saml", samlAssertionNS) // 独立声明，避免从 Response 继承
	issuer.SetText(a.cfg.SAMLEntityID)

	status := resp.CreateElement("samlp:Status")
	statusCode := status.CreateElement("samlp:StatusCode")
	statusCode.CreateAttr("Value", statusSuccess)

	// Assertion 作为 Response 的子元素构造，并直接在完整文档上下文里签名。
	// Artifactory(OpenSAML) 验签时从完整 Response 里提取 Assertion 做 c14n，
	// 因此签名时的上下文必须与之一致——不能脱离 Response 单独签。
	assertion := resp.CreateElement("saml:Assertion")
	assertion.CreateAttr("xmlns:saml", samlAssertionNS)
	assertion.CreateAttr("xmlns:ds", dsigNS)
	assertion.CreateAttr("ID", assertionID)
	assertion.CreateAttr("Version", "2.0")
	assertion.CreateAttr("IssueInstant", issueInstant)
	aIssuer := assertion.CreateElement("saml:Issuer")
	aIssuer.SetText(a.cfg.SAMLEntityID)

	subject := assertion.CreateElement("saml:Subject")
	nameID := subject.CreateElement("saml:NameID")
	nameID.CreateAttr("Format", nameIDUnspecified)
	nameID.SetText(username)
	confirmation := subject.CreateElement("saml:SubjectConfirmation")
	confirmation.CreateAttr("Method", cmBearer)
	scd := confirmation.CreateElement("saml:SubjectConfirmationData")
	if req.ID != "" {
		scd.CreateAttr("InResponseTo", req.ID)
	}
	scd.CreateAttr("NotOnOrAfter", notOnOrAfter)
	scd.CreateAttr("Recipient", destination)

	conditions := assertion.CreateElement("saml:Conditions")
	conditions.CreateAttr("NotBefore", notBefore)
	conditions.CreateAttr("NotOnOrAfter", notOnOrAfter)
	audRestr := conditions.CreateElement("saml:AudienceRestriction")
	aud := audRestr.CreateElement("saml:Audience")
	aud.SetText(audience)

	authnStmt := assertion.CreateElement("saml:AuthnStatement")
	authnStmt.CreateAttr("AuthnInstant", issueInstant)
	authnStmt.CreateAttr("SessionIndex", "_"+randHex(12))
	authnCtx := authnStmt.CreateElement("saml:AuthnContext")
	authnCtxClass := authnCtx.CreateElement("saml:AuthnContextClassRef")
	authnCtxClass.SetText(authnClass)

	attrStmt := assertion.CreateElement("saml:AttributeStatement")
	emailAttr := attrStmt.CreateElement("saml:Attribute")
	emailAttr.CreateAttr("Name", "email")
	emailAttr.CreateAttr("NameFormat", "urn:oasis:names:tc:SAML:2.0:attrname-format:basic")
	emailVal := emailAttr.CreateElement("saml:AttributeValue")
	emailVal.SetText(email)

	// 在完整 Response 文档上下文里对 Assertion 签名（enveloped）。
	// SignEnveloped 返回带签名的副本，用它替换 resp 中的原 Assertion。
	signedAssertion, err := a.signCtx.SignEnveloped(assertion)
	if err != nil {
		return "", fmt.Errorf("sign assertion: %w", err)
	}
	for i, child := range resp.Child {
		if el, ok := child.(*etree.Element); ok && el == assertion {
			resp.Child[i] = signedAssertion
			break
		}
	}

	xmlBytes, err := doc.WriteToBytes()
	if err != nil {
		return "", fmt.Errorf("serialize response: %w", err)
	}
	return base64.StdEncoding.EncodeToString(xmlBytes), nil
}

// autoPostTmpl 用 html/template 自动转义所有字段，杜绝 RelayState/ACS 注入。
var autoPostTmpl = template.Must(template.New("autopost").Parse(
	`<!DOCTYPE html><html><head><meta charset="utf-8"><title>正在登录...</title></head><body>
<form id="samlPost" method="post" action="{{.Action}}">
<input type="hidden" name="SAMLResponse" value="{{.SAMLResponse}}" />
<input type="hidden" name="RelayState" value="{{.RelayState}}" />
</form>
<script>document.getElementById('samlPost').submit();</script>
</body></html>`))

// writeAutoPostForm 输出一个自动提交的表单，把 SAMLResponse POST 到目标 ACS。
func writeAutoPostForm(w http.ResponseWriter, action, samlResponseB64, relayState string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = autoPostTmpl.Execute(w, struct {
		Action, SAMLResponse, RelayState string
	}{action, samlResponseB64, relayState})
}

// buildMetadata 生成 IdP metadata XML。
func (a *App) buildMetadata() []byte {
	doc := etree.NewDocument()
	doc.CreateProcInst("xml", `version="1.0" encoding="UTF-8"`)
	root := doc.CreateElement("md:EntityDescriptor")
	root.CreateAttr("xmlns:md", samlMetadataNS)
	root.CreateAttr("xmlns:ds", dsigNS)
	root.CreateAttr("entityID", a.cfg.SAMLEntityID)
	idp := root.CreateElement("md:IDPSSODescriptor")
	idp.CreateAttr("protocolSupportEnumeration", samlProtocolNS)
	// 签名证书
	keyDescriptor := idp.CreateElement("md:KeyDescriptor")
	keyDescriptor.CreateAttr("use", "signing")
	keyInfo := keyDescriptor.CreateElement("ds:KeyInfo")
	x509Data := keyInfo.CreateElement("ds:X509Data")
	x509Cert := x509Data.CreateElement("ds:X509Certificate")
	// 取证书 DER 的 base64（去掉 PEM 头尾）
	certB64 := certPEMToBase64(a.signCert)
	x509Cert.SetText(certB64)
	// SSO 端点（Redirect + POST）
	sso := idp.CreateElement("md:SingleSignOnService")
	sso.CreateAttr("Binding", "urn:oasis:names:tc:SAML:2.0:bindings:HTTP-Redirect")
	sso.CreateAttr("Location", a.cfg.PublicBaseURL+"/sso/saml/sso")
	sso2 := idp.CreateElement("md:SingleSignOnService")
	sso2.CreateAttr("Binding", "urn:oasis:names:tc:SAML:2.0:bindings:HTTP-POST")
	sso2.CreateAttr("Location", a.cfg.PublicBaseURL+"/sso/saml/sso")
	// SLO 端点
	slo := idp.CreateElement("md:SingleLogoutService")
	slo.CreateAttr("Binding", "urn:oasis:names:tc:SAML:2.0:bindings:HTTP-Redirect")
	slo.CreateAttr("Location", a.cfg.PublicBaseURL+"/sso/saml/slo")
	out, _ := doc.WriteToBytes()
	return out
}

// certPEMToBase64 把 PEM 证书转成单行 base64（DER）。
func certPEMToBase64(pemBytes []byte) string {
	der := pemBlock(pemBytes, "CERTIFICATE")
	if der == nil {
		return ""
	}
	return base64.StdEncoding.EncodeToString(der)
}

// escapeAttr 供表单字段做基础 HTML 转义（base64 与受控 relay 值一般无需，但防御性处理）。
func escapeAttr(s string) string {
	r := strings.NewReplacer("&", "&amp;", `"`, "&quot;", "<", "&lt;", ">", "&gt;")
	return r.Replace(s)
}
