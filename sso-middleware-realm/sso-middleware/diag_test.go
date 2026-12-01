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
	if strings.Contains(body1, "DEBUG 诊断信息") || strings.Contains(body1, "调用栈") {
		t.Fatal("INFO page must not leak diagnostics")
	}

	// DEBUG 模式：显示诊断信息 + 调用栈
	dbgApp := &App{logger: newAppLogger("DEBUG", "")}
	dbgApp.logger.Debug("event=http_out method=GET url=https://cas.example.com/serviceValidate")
	dbgApp.logger.Error("event=ticket_failed err=CAS xml: syntax error")
	w2 := httptest.NewRecorder()
	dbgApp.writeErrorPage(w2, "rid-debug-456")
	body2 := w2.Body.String()
	for _, want := range []string{
		"rid-debug-456", "DEBUG 诊断信息", "serviceValidate",
		"ticket_failed", "-- stack at error --", "TestWriteErrorPageModes",
	} {
		if !strings.Contains(body2, want) {
			t.Fatalf("DEBUG page missing %q\n---\n%s", want, body2)
		}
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
