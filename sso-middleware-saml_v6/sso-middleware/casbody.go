package main

import (
	"bytes"
	"encoding/json"
	"strings"
)

// normalizeCASBody 兼容两种 CAS serviceValidate 响应格式：
//   1. 标准裸 XML：<cas:serviceResponse ...>...</cas:serviceResponse>
//   2. JSON 字符串包裹的 XML："<cas:serviceResponse ...>...</cas:serviceResponse>"
//      （客户现场 CAS 前有网关/改造时会出现，body 整体是 JSON string，内部引号被 \" 转义）
//
// 只做安全解包：仅当 body 首尾是双引号、且能解成 JSON 字符串、且内容确实含
// <cas:serviceResponse 时才返回内层 XML；其他情况原样返回，交给 xml.Unmarshal 报错。
func normalizeCASBody(body []byte) []byte {
	b := bytes.TrimSpace(body)
	if len(b) < 2 || b[0] != '"' || b[len(b)-1] != '"' {
		return body
	}
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return body
	}
	inner := strings.TrimSpace(s)
	if !strings.Contains(inner, "<cas:serviceResponse") {
		return body
	}
	return []byte(inner)
}
