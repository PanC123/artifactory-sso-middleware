package main

import (
	"fmt"
	"runtime/debug"
	"strings"
	"sync"
)

// diagEntry 是一条结构化诊断记录。kind 用于错误页只挑出"失败环节"的那一组调用。
type diagEntry struct {
	kind string // req / resp / err / other
	url  string // 出站请求 URL，用于把 req 与 resp 配成一对
	text string // 完整日志文本（多行）
}

// diagBuffer 是 DEBUG 模式下的内存诊断缓冲区，记录最近的出站 HTTP 调用与错误日志。
// 仅在 log_level=DEBUG 时启用；日志文件仍保留完整全链路，错误页只展示失败环节那一组。
type diagBuffer struct {
	mu      sync.Mutex
	entries []diagEntry
	max     int
}

func newDiagBuffer(max int) *diagBuffer {
	if max <= 0 {
		max = 30
	}
	return &diagBuffer{max: max}
}

// Add 追加一条诊断记录，并按日志内容自动分类、提取 URL
func (d *diagBuffer) Add(format string, args ...interface{}) {
	if d == nil {
		return
	}
	line := fmt.Sprintf(format, args...)
	e := diagEntry{text: line, kind: "other"}
	switch {
	case strings.Contains(line, "event=http_out_resp"):
		e.kind = "resp"
		e.url = extractURL(line)
	case strings.Contains(line, "event=http_out "):
		e.kind = "req"
		e.url = extractURL(line)
	case strings.Contains(line, "[ERROR]") || strings.Contains(line, "[WARN]"):
		e.kind = "err"
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.entries = append(d.entries, e)
	if len(d.entries) > d.max {
		d.entries = append([]diagEntry(nil), d.entries[len(d.entries)-d.max:]...)
	}
}

// extractURL 从 "url=xxx" 后取到空白或换行为止
func extractURL(line string) string {
	i := strings.Index(line, "url=")
	if i < 0 {
		return ""
	}
	s := line[i+4:]
	if j := strings.IndexAny(s, " \t\r\n"); j >= 0 {
		s = s[:j]
	}
	return s
}

// LastFailure 返回最近一次失败环节的相关记录：对应的 HTTP 请求、响应、错误（含栈）。
// 只取一组，避免错误页堆满整个登录链条的调用。
func (d *diagBuffer) LastFailure() (req, resp, failure string) {
	if d == nil {
		return "", "", ""
	}
	d.mu.Lock()
	defer d.mu.Unlock()

	// 1. 从后往前找最后一条错误
	errIdx := -1
	for i := len(d.entries) - 1; i >= 0; i-- {
		if d.entries[i].kind == "err" {
			errIdx = i
			failure = d.entries[i].text
			break
		}
	}
	if errIdx < 0 {
		return "", "", ""
	}

	// 2. 从错误往前找最近的一条响应，作为失败环节
	respIdx := -1
	for i := errIdx - 1; i >= 0; i-- {
		if d.entries[i].kind == "resp" {
			respIdx = i
			resp = d.entries[i].text
			break
		}
	}
	if respIdx < 0 {
		return "", "", failure
	}

	// 3. 用同一 URL 往前找对应的请求（找不到则取最近的一条请求）
	wantURL := d.entries[respIdx].url
	for i := respIdx - 1; i >= 0; i-- {
		e := d.entries[i]
		if e.kind != "req" {
			continue
		}
		if req == "" {
			req = e.text // 兜底：最近的一条请求
		}
		if wantURL != "" && e.url == wantURL {
			req = e.text
			break
		}
	}
	return req, resp, failure
}

// Snapshot 返回全部诊断记录的快照（顺序：旧→新），供完整日志/其他用途
func (d *diagBuffer) Snapshot() string {
	if d == nil {
		return ""
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	parts := make([]string, 0, len(d.entries))
	for _, e := range d.entries {
		parts = append(parts, e.text)
	}
	return strings.Join(parts, "\n")
}

// Stack 返回当前 goroutine 的调用栈文本
func Stack() string {
	return string(debug.Stack())
}
