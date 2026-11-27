package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadConfigServiceValidateURL(t *testing.T) {
	base := `{"public_base_url":"https://artifactory.example.com","cas_web_base":"https://cas.example.com:8443/cas/login","cas_api_base":"https://cas.example.com:8443/cas","cas_logout_url":"https://cas.example.com:8443/cas/logout","hmac_key_path":"/etc/sso-middleware/hmac.key"`

	cases := []struct {
		name, extra, want string
	}{
		{"老配置未配字段，从 cas_api_base 派生", "}", "https://cas.example.com:8443/cas/serviceValidate"},
		{"新配置显式指定完整端点", `,"cas_service_validate_url":"https://cas.example.com:8443/custom/p3/serviceValidate"}`, "https://cas.example.com:8443/custom/p3/serviceValidate"},
		{"cas_api_base 带尾斜杠派生不重复", `,"cas_api_base":"https://cas.example.com:8443/cas/"}`, "https://cas.example.com:8443/cas/serviceValidate"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "config.json")
			if err := os.WriteFile(p, []byte(base+tc.extra), 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := loadConfig(p)
			if err != nil {
				t.Fatalf("loadConfig: %v", err)
			}
			if cfg.CASServiceValidateURL != tc.want {
				t.Fatalf("got %q, want %q", cfg.CASServiceValidateURL, tc.want)
			}
		})
	}
}
