package main

import (
	"bytes"
	"io"
	"log"
	"net/http"
	"strings"
	"testing"
)

// 记录 DEBUG 日志到内存，验证 loggingTransport 记录了完整请求/响应
func TestLoggingTransportDumpsAndRestoresBody(t *testing.T) {
	var logs []string
	logger := &appLogger{l: newTestLogger(&logs), level: levelDebug}

	// 模拟底层 Transport 返回固定响应
	base := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/xml"}, "Set-Cookie": {"SECRET=abc"}},
			Body:       io.NopCloser(strings.NewReader("<cas:ok>data</cas:ok>")),
		}, nil
	})

	transport := wrapLoggingTransport(base, logger)
	reqBody := `{"grant_type":"authorization_code","client_secret":"topsecret"}`
	req, _ := http.NewRequest(http.MethodPost, "https://cas.example.com/serviceValidate", strings.NewReader(reqBody))
	req.Header.Set("Authorization", "Bearer SECRET_TOKEN")
	req.Header.Set("X-Trace", "trace-123")

	resp, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	// 关键：body 读完仍能拿到完整内容（回填生效）
	got, _ := io.ReadAll(resp.Body)
	if string(got) != "<cas:ok>data</cas:ok>" {
		t.Fatalf("response body not restored: %q", got)
	}

	joined := strings.Join(logs, "\n")
	for _, want := range []string{
		"event=http_out", "event=http_out_resp",
		"POST", "https://cas.example.com/serviceValidate",
		"client_secret", "topsecret",     // 请求 body 完整
		"<cas:ok>data</cas:ok>",          // 响应 body 完整
		"X-Trace: trace-123",             // 普通头完整
		"Authorization: <redacted>",      // 敏感头脱敏
		"Set-Cookie: <redacted>",         // 敏感响应头脱敏
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("log missing %q\n--- logs ---\n%s", want, joined)
		}
	}
}

// 验证 INFO 级别不输出 DEBUG dump（避免生产默认级别下的日志量）
func TestLoggingTransportSilentAtInfoLevel(t *testing.T) {
	var logs []string
	logger := &appLogger{l: newTestLogger(&logs), level: levelInfo}
	base := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("ok"))}, nil
	})
	transport := wrapLoggingTransport(base, logger)
	req, _ := http.NewRequest(http.MethodGet, "https://cas.example.com/check", nil)
	resp, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(resp.Body)
	if string(got) != "ok" || len(logs) != 0 {
		t.Fatalf("INFO level should not dump: body=%q logs=%v", got, logs)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// 把日志写到内存（log.Logger 支持 io.Writer）
func newTestLogger(buf *[]string) *log.Logger {
	return log.New(testWriter{buf}, "", 0)
}

type testWriter struct{ buf *[]string }

func (w testWriter) Write(p []byte) (int, error) {
	*w.buf = append(*w.buf, string(bytes.TrimRight(p, "\n")))
	return len(p), nil
}

// 关闭 DEBUG（INFO 及以上）时不应安装包装层——保证零性能开销
func TestWrapLoggingTransportSkippedAtInfoLevel(t *testing.T) {
	base := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("ok"))}, nil
	})
	got := wrapLoggingTransport(base, &appLogger{level: levelInfo})
	if _, ok := got.(*loggingTransport); ok {
		t.Fatal("INFO level must not install loggingTransport")
	}
	if _, ok := got.(roundTripFunc); !ok {
		t.Fatal("INFO level should return the original transport unchanged")
	}

	// DEBUG 模式应安装包装层
	gotDbg := wrapLoggingTransport(base, &appLogger{level: levelDebug})
	if _, ok := gotDbg.(*loggingTransport); !ok {
		t.Fatal("DEBUG level must install loggingTransport")
	}
}
