package main

import (
	"encoding/xml"
	"strings"
	"testing"
)

func TestNormalizeCASBody(t *testing.T) {
	rawXML := `<cas:serviceResponse xmlns:cas="http://www.yale.edu/tp/cas"><cas:authenticationSuccess><cas:user>testuser</cas:user></cas:authenticationSuccess></cas:serviceResponse>`
	// 客户现场格式：JSON 字符串包裹 XML（Go 字符串字面量里用 \" 表示内部的引号）
	jsonWrapped := "\"<cas:serviceResponse xmlns:cas=\\\"http://www.yale.edu/tp/cas\\\"><cas:authenticationSuccess><cas:user>testuser</cas:user></cas:authenticationSuccess></cas:serviceResponse>\""

	cases := []struct {
		name, input, want string
	}{
		{"裸 XML 原样返回", rawXML, rawXML},
		{"JSON 字符串包裹解出内层 XML", jsonWrapped, rawXML},
		{"首尾引号但不是 JSON 字符串", `"not json \q broken"`, `"not json \q broken"`},
		{"JSON 字符串但内容不是 CAS 响应", `"\"hello\""`, `"\"hello\""`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := string(normalizeCASBody([]byte(tc.input)))
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestNormalizeCASBodyThenUnmarshal(t *testing.T) {
	jsonWrapped := "\"<cas:serviceResponse xmlns:cas=\\\"http://www.yale.edu/tp/cas\\\"><cas:authenticationSuccess><cas:user>testuser</cas:user></cas:authenticationSuccess></cas:serviceResponse>\""
	var parsed casServiceResponse
	if err := xml.Unmarshal(normalizeCASBody([]byte(jsonWrapped)), &parsed); err != nil {
		t.Fatalf("JSON 包裹的 CAS 响应解包后应能解析: %v", err)
	}
	if parsed.Success == nil || parsed.Success.User != "testuser" {
		t.Fatalf("user 解析错误: %+v", parsed.Success)
	}
	if !strings.Contains(string(normalizeCASBody([]byte(jsonWrapped))), "<cas:user>testuser</cas:user>") {
		t.Fatal("解包后应包含用户节点")
	}
}
