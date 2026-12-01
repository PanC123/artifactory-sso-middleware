package main

import (
	"fmt"
	"runtime/debug"
	"strings"
	"sync"
)

// diagBuffer 是 DEBUG 模式下的内存诊断缓冲区，记录最近的出站 HTTP 调用与错误日志。
// 仅在 log_level=DEBUG 时启用；错误页会把它渲染出来，避免现场只看到无用的 Request ID。
// 容量有限且线程安全，不会因长期运行而无限增长。
type diagBuffer struct {
	mu      sync.Mutex
	entries []string
	max     int
}

func newDiagBuffer(max int) *diagBuffer {
	if max <= 0 {
		max = 20
	}
	return &diagBuffer{max: max}
}

// Add 追加一条诊断记录（已格式化的日志行）
func (d *diagBuffer) Add(format string, args ...interface{}) {
	if d == nil {
		return
	}
	line := fmt.Sprintf(format, args...)
	d.mu.Lock()
	defer d.mu.Unlock()
	d.entries = append(d.entries, line)
	if len(d.entries) > d.max {
		// 保留最近的 max 条，丢弃最旧的
		d.entries = append([]string(nil), d.entries[len(d.entries)-d.max:]...)
	}
}

// Snapshot 返回当前所有诊断记录的快照（顺序：旧→新）
func (d *diagBuffer) Snapshot() string {
	if d == nil {
		return ""
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return strings.Join(d.entries, "\n")
}

// Stack 返回当前 goroutine 的调用栈文本
func Stack() string {
	return string(debug.Stack())
}
