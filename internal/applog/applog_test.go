//go:build windows

package applog

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestParseLevelAndString(t *testing.T) {
	cases := []struct {
		in   string
		want Level
		ok   bool
	}{
		{"debug", LevelDebug, true},
		{"INFO", LevelInfo, true},
		{"warn", LevelWarn, true},
		{"warning", LevelWarn, true},
		{"Error", LevelError, true},
		{"unknown", LevelInfo, false},
	}
	for _, tc := range cases {
		got, ok := ParseLevel(tc.in)
		if ok != tc.ok || got != tc.want {
			t.Errorf("ParseLevel(%q) = (%v, %v), want (%v, %v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestLoggerLevelFilteringAndFatal(t *testing.T) {
	dir := t.TempDir()
	lg := New(dir, LevelInfo, DefaultMaxBytes, DefaultMaxFiles)
	defer lg.Close()

	lg.Log(LevelDebug, "test", "should-not-appear")
	lg.Log(LevelInfo, "tray", "startup ok version=%s", "v1.8.6")
	lg.Log(LevelWarn, "hw", "transient warn")
	lg.WriteFatal("worker", "boom", []byte("goroutine 1 [running]:\nmain.go:10"))

	data, err := os.ReadFile(lg.Path())
	if err != nil {
		t.Fatalf("read log file failed: %v", err)
	}
	text := string(data)
	if strings.Contains(text, "should-not-appear") {
		t.Fatalf("DEBUG message should be filtered at INFO level:\n%s", text)
	}
	for _, want := range []string{"[INFO ] [tray] startup ok version=v1.8.6", "[WARN ] [hw] transient warn", "[FATAL] [panic] source=worker panic=boom"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing expected log line %q in:\n%s", want, text)
		}
	}
}

func TestLoggerRotationMaxFiles(t *testing.T) {
	dir := t.TempDir()
	// 极小单文件阈值触发多次轮转，验证最多保留 3 份（app.log / app.log.1 / app.log.2）
	lg := New(dir, LevelInfo, 180, 3)
	defer lg.Close()

	for i := 0; i < 30; i++ {
		lg.Log(LevelInfo, "rot", "event-index=%02d payload=abcdefghijklmnopqrstuvwxyz", i)
	}

	for _, name := range []string{"app.log", "app.log.1", "app.log.2"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("expected rotated file %s to exist: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "app.log.3")); !os.IsNotExist(err) {
		t.Fatalf("app.log.3 should not exist when maxFiles=3")
	}

	// Clear 应删除活动与全部轮转文件
	if err := lg.Clear(); err != nil {
		t.Fatalf("Clear failed: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir failed: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected empty dir after Clear, got %d files", len(entries))
	}
}

func TestLoggerThrottleAndConcurrentWrite(t *testing.T) {
	dir := t.TempDir()
	lg := New(dir, LevelInfo, DefaultMaxBytes, DefaultMaxFiles)
	defer lg.Close()

	for i := 0; i < 5; i++ {
		lg.LogThrottled("hw-read", 10*time.Millisecond, LevelWarn, "hw", "read failed")
	}
	time.Sleep(15 * time.Millisecond)
	lg.LogThrottled("hw-read", 10*time.Millisecond, LevelWarn, "hw", "read failed")

	lines, err := ReadTail(lg.Path(), 20)
	if err != nil {
		t.Fatalf("ReadTail failed: %v", err)
	}
	if len(lines) != 2 {
		t.Fatalf("expected 2 throttled lines, got %d: %v", len(lines), lines)
	}
	if !strings.Contains(lines[1], "suppressed 4 similar events") {
		t.Fatalf("expected suppressed count in second line, got %q", lines[1])
	}

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				lg.Log(LevelInfo, "conc", "g=%d i=%d", id, i)
			}
		}(g)
	}
	wg.Wait()

	tail, err := ReadTail(lg.Path(), 5)
	if err != nil || len(tail) != 5 {
		t.Fatalf("ReadTail(5) got len=%d err=%v", len(tail), err)
	}
}
