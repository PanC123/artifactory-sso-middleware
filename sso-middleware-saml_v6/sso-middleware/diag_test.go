package main

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWriteErrorPageModes(t *testing.T) {
	// INFO 模式：只显示 Request ID，不泄露诊断
	infoApp := &App{logger: newAppLogger("INFO", "")}
	w1 := httptest.NewRecorder()
	infoApp.writeErrorPage(w1, "rid-info-123")
	body1 := w1.Body.String()
	if !strings.Contains(body1, "rid-info-123") {
		t.Fatal("INFO page missing rid")
	}
	if strings.Contains(body1, "失败环节诊断") || strings.Contains(body1, "调用栈") {
		t.Fatal("INFO page must not leak diagnostics")
	}

	// DEBUG 模式：显示失败环节的请求 / 响应 / 错误栈
	dbgApp := &App{logger: newAppLogger("DEBUG", "")}
	dbgApp.logger.Debug("event=http_out method=GET url=https://cas.example.com/serviceValidate\n--- request headers ---\nAccept: */*")
	dbgApp.logger.Debug("event=http_out_resp status=200 url=https://cas.example.com/serviceValidate\n--- response body ---\n<!DOCTYPE html><html>login page</html>")
	dbgApp.logger.Error("event=ticket_failed err=CAS xml: syntax error")
	w2 := httptest.NewRecorder()
	dbgApp.writeErrorPage(w2, "rid-debug-456")
	body2 := w2.Body.String()
	for _, want := range []string{
		"rid-debug-456", "失败环节诊断（DEBUG）", "<h5>请求</h5>", "<h5>响应</h5>",
		"<h5>错误与调用栈</h5>", "serviceValidate", "login page",
		"ticket_failed", "-- stack at error --", "TestWriteErrorPageModes",
	} {
		if !strings.Contains(body2, want) {
			t.Fatalf("DEBUG page missing %q\n---\n%s", want, body2)
		}
	}
	// 转义检查：响应里的 HTML 没有被原样输出
	if strings.Contains(body2, "<html>login page</html>") {
		t.Fatal("response body not HTML-escaped")
	}
}

func TestLastFailureOnlyPicksFailingCall(t *testing.T) {
	d := newDiagBuffer(30)
	// 第一个环节：成功
	d.Add("event=http_out method=POST url=https://artifactory.com/loginRelatedData")
	d.Add("event=http_out_resp status=200 url=https://artifactory.com/loginRelatedData\n--- response body ---\n{\"ok\":true}")
	// 第二个环节：失败（CAS 验票）
	d.Add("event=http_out method=GET url=https://cas.example.com/serviceValidate")
	d.Add("event=http_out_resp status=200 url=https://cas.example.com/serviceValidate\n--- response body ---\n<html>error page</html>")
	d.Add("[ERROR] event=ticket_failed err=CAS xml: syntax error\n-- stack at error --\nFRAME_TICKET_FAILED")

	req, resp, failure := d.LastFailure()
	if !strings.Contains(req, "serviceValidate") || strings.Contains(req, "loginRelatedData") {
		t.Fatalf("req should be the failing call only, got: %s", req)
	}
	if !strings.Contains(resp, "error page") || strings.Contains(resp, "ok") {
		t.Fatalf("resp should be the failing call only, got: %s", resp)
	}
	if !strings.Contains(failure, "FRAME_TICKET_FAILED") {
		t.Fatalf("failure missing error stack: %s", failure)
	}
}

func TestDiagBufferCap(t *testing.T) {
	d := newDiagBuffer(3)
	for i := 0; i < 10; i++ {
		d.Add("line-%d", i)
	}
	snap := d.Snapshot()
	if strings.Contains(snap, "line-0") || strings.Contains(snap, "line-5") {
		t.Fatalf("buffer should keep only last 3, got: %s", snap)
	}
	for _, want := range []string{"line-7", "line-8", "line-9"} {
		if !strings.Contains(snap, want) {
			t.Fatalf("missing %q in %s", want, snap)
		}
	}
}

func TestErrorPageAlwaysShowsBuildAndLevel(t *testing.T) {
	old := BuildCommit
	BuildCommit = "test-commit-abc123"
	defer func() { BuildCommit = old }()

	// INFO 模式也要显示 build 与 level
	app := &App{logger: newAppLogger("INFO", "")}
	w := httptest.NewRecorder()
	app.writeErrorPage(w, "rid-x")
	body := w.Body.String()
	for _, want := range []string{"Build: test-commit-abc123", "Log level: INFO"} {
		if !strings.Contains(body, want) {
			t.Fatalf("page missing %q\n---\n%s", want, body)
		}
	}

	// DEBUG 模式显示实际生效级别 DEBUG
	app2 := &App{logger: newAppLogger("DEBUG", "")}
	w2 := httptest.NewRecorder()
	app2.writeErrorPage(w2, "rid-y")
	body2 := w2.Body.String()
	if !strings.Contains(body2, "Log level: DEBUG") {
		t.Fatalf("DEBUG level not shown: %s", body2)
	}
}

