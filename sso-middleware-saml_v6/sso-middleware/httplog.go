package main

import (
	"bytes"
	"io"
	"net/http"
	"sort"
	"strings"
)

// loggingTransport 包装 http.RoundTripper，在 DEBUG 级记录所有出站 HTTP 调用的
// 完整请求与完整响应（方法/URL/头/body、状态/头/body），消除排查黑盒。
// 敏感头脱敏；body 设 64KB 上限仅防异常超大响应；读过的 body 回填不影响业务逻辑。
type loggingTransport struct {
	base   http.RoundTripper
	logger *appLogger
}

const httpDumpLimit = 64 << 10 // 64KB：正常响应完整记录，仅防御异常超大 body

// 脱敏的请求/响应头（值不打印）
var sensitiveHTTPHeaders = map[string]bool{
	"authorization":       true,
	"proxy-authorization": true,
	"cookie":              true,
	"set-cookie":          true,
	"x-jfrog-api-key":     true,
	"x-jfrog-access-token": true,
	"x-auth-token":        true,
}

// dumpHTTPHeaders 输出排序后的头，敏感值替换为 <redacted>
func dumpHTTPHeaders(h http.Header) string {
	keys := make([]string, 0, len(h))
	for k := range h {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		if sensitiveHTTPHeaders[strings.ToLower(k)] {
			b.WriteString(k + ": <redacted>\n")
			continue
		}
		for _, v := range h.Values(k) {
			b.WriteString(k + ": " + v + "\n")
		}
	}
	return b.String()
}

// sanitizeHTTPDump 清理控制字符但保留换行/制表以便阅读，按 max 限长
func sanitizeHTTPDump(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if r < 0x20 || r == 0x7f {
			return '_'
		}
		return r
	}, s)
	if len(s) > max {
		s = s[:max] + "...(truncated)"
	}
	return s
}

func (t *loggingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	// 请求：记录完整方法/URL/头/body，body 读完回填
	if t.logger != nil && t.logger.level <= levelDebug {
		var reqBody []byte
		if req.Body != nil {
			reqBody, _ = io.ReadAll(io.LimitReader(req.Body, httpDumpLimit))
			req.Body = io.NopCloser(bytes.NewReader(reqBody))
		}
		t.logger.Debug("event=http_out method=%s url=%s\n--- request headers ---\n%s--- request body ---\n%s",
			req.Method, req.URL.String(),
			sanitizeHTTPDump(dumpHTTPHeaders(req.Header), httpDumpLimit),
			sanitizeHTTPDump(string(reqBody), httpDumpLimit))
	}

	resp, err := t.base.RoundTrip(req)
	if err != nil {
		if t.logger != nil && t.logger.level <= levelDebug {
			t.logger.Debug("event=http_out_error method=%s url=%s err=%q", req.Method, req.URL.String(), err.Error())
		}
		return resp, err
	}

	// 响应：记录完整状态/头/body，body 读完回填（用 MultiReader 保留剩余部分）
	if t.logger != nil && t.logger.level <= levelDebug && resp.Body != nil {
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, httpDumpLimit))
		resp.Body = io.NopCloser(io.MultiReader(bytes.NewReader(respBody), resp.Body))
		t.logger.Debug("event=http_out_resp status=%d url=%s\n--- response headers ---\n%s--- response body ---\n%s",
			resp.StatusCode, req.URL.String(),
			sanitizeHTTPDump(dumpHTTPHeaders(resp.Header), httpDumpLimit),
			sanitizeHTTPDump(string(respBody), httpDumpLimit))
	}
	return resp, nil
}

// wrapLoggingTransport 用 loggingTransport 包装底层 Transport。
// 非 DEBUG 模式直接返回原 Transport——完全不安装包装层，零运行时开销。
func wrapLoggingTransport(base http.RoundTripper, logger *appLogger) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	if logger == nil || logger.level > levelDebug {
		return base
	}
	return &loggingTransport{base: base, logger: logger}
}
