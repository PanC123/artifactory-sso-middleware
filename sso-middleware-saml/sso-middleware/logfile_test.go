package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNewAppLoggerFileAndFallback(t *testing.T) {
	dir := t.TempDir()

	// 1. 配了路径：写文件，自动建目录
	logPath := filepath.Join(dir, "nested", "sso.log")
	logger := newAppLogger("DEBUG", logPath)
	if logger.file == nil {
		t.Fatal("expected file handle when log_file_path set")
	}
	logger.Info("event=test_write file_ok")
	if err := logger.file.Sync(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read log file: %v", err)
	}
	if !strings.Contains(string(data), "event=test_write file_ok") {
		t.Fatalf("log file missing content: %q", data)
	}
	_ = logger.file.Close()

	// 2. 没配路径：写 stdout（file 为 nil）
	logger2 := newAppLogger("INFO", "")
	if logger2.file != nil {
		t.Fatal("expected stdout when log_file_path empty")
	}

	// 3. 路径不可写：回退 stdout，不 panic，file 为 nil
	badPath := filepath.Join(dir, "not-a-dir-file", "sso.log")
	if err := os.WriteFile(filepath.Join(dir, "not-a-dir-file"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	logger3 := newAppLogger("INFO", badPath)
	if logger3.file != nil {
		t.Fatal("expected stdout fallback when path unwritable")
	}
	logger3.Info("event=fallback_still_works")

	// 4. 级别过滤在文件模式下仍生效
	logPath2 := filepath.Join(dir, "level.log")
	logger4 := newAppLogger("INFO", logPath2)
	logger4.Debug("event=should_not_appear")
	logger4.Info("event=should_appear")
	_ = logger4.file.Sync()
	data2, _ := os.ReadFile(logPath2)
	if strings.Contains(string(data2), "should_not_appear") || !strings.Contains(string(data2), "should_appear") {
		t.Fatalf("level filter failed in file mode: %q", data2)
	}
	_ = logger4.file.Close()

	_ = io.Discard
}
