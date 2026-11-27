package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadConfigServiceValidateURL(t *testing.T) {
	base := `{"public_base_url":"https://artifactory.example.com","cas_web_base":"https://cas.example.com:8443/cas/login","cas_logout_url":"https://cas.example.com:8443/cas/logout","hmac_key_path":"/etc/sso-middleware/hmac.key"`

	// 缺 cas_service_validate_url 应被必填校验拒绝
	p := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(p, []byte(base+`}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadConfig(p); err == nil {
		t.Fatal("expected error when cas_service_validate_url missing")
	}

	// 显式配置完整端点应生效（含非标准路径）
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
