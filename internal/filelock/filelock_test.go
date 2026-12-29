//go:build windows

package filelock

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

var procCreateFileW = modKernel32.NewProc("CreateFileW")

func writeTempFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "lock-target.txt")
	if err := os.WriteFile(path, []byte("thinkbook-tools filelock test"), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func containsPID(lockers []Locker, pid uint32) bool {
	for _, l := range lockers {
		if l.PID == pid {
			return true
		}
	}
	return false
}

func TestFindLockersExclusive(t *testing.T) {
	path := writeTempFile(t)
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	// GENERIC_READ + dwShareMode=0：独占打开，Restart Manager 应能查到本进程。
	h, _, e := procCreateFileW.Call(uintptr(unsafe.Pointer(p)), 0x80000000, 0, 0, 3, 0x80, 0)
	if h == uintptr(syscall.InvalidHandle) {
		t.Fatalf("CreateFileW failed: %v", e)
	}

	lockers, err := FindLockers(path)
	if err != nil {
		t.Fatalf("FindLockers: %v", err)
	}
	self := uint32(os.Getpid())
	if !containsPID(lockers, self) {
		t.Fatalf("expected own pid %d in lockers, got %+v", self, lockers)
	}
	for _, l := range lockers {
		if l.PID == self && !l.Critical {
			t.Fatalf("own process should be marked critical")
		}
	}

	procCloseHandle.Call(h)
	deadline := time.Now().Add(3 * time.Second)
	for {
		lockers, err = FindLockers(path)
		if err != nil {
			t.Fatalf("FindLockers after close: %v", err)
		}
		if !containsPID(lockers, self) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("own pid still reported after handle closed: %+v", lockers)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func TestFindLockersMissingFile(t *testing.T) {
	if _, err := FindLockers(filepath.Join(t.TempDir(), "no-such-file.txt")); err == nil {
		t.Fatal("expected error for missing file")
	}
}

// TestHelperLockProcess 是辅助子进程入口：独占打开目标文件并常驻，供 Terminate 测试使用。
func TestHelperLockProcess(t *testing.T) {
	path := os.Getenv("FL_HELPER_LOCK")
	if path == "" {
		return
	}
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		os.Exit(2)
	}
	h, _, _ := procCreateFileW.Call(uintptr(unsafe.Pointer(p)), 0x80000000, 0, 0, 3, 0x80, 0)
	if h == uintptr(syscall.InvalidHandle) {
		os.Exit(2)
	}
	time.Sleep(60 * time.Second)
	os.Exit(0)
}

func TestTerminateHelper(t *testing.T) {
	path := writeTempFile(t)
	cmd := exec.Command(os.Args[0], "-test.run=TestHelperLockProcess")
	cmd.Env = append(os.Environ(), "FL_HELPER_LOCK="+path)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	}()
	target := uint32(cmd.Process.Pid)

	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		lockers, err := FindLockers(path)
		if err == nil && containsPID(lockers, target) {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	lockers, err := FindLockers(path)
	if err != nil || !containsPID(lockers, target) {
		t.Fatalf("helper pid %d not reported as locker: %v %+v", target, err, lockers)
	}

	// 辅助进程无窗口，WM_CLOSE 无效，应在 grace 后走 TerminateProcess 强杀。
	if err := Terminate(target, 1*time.Second); err != nil {
		t.Fatalf("Terminate(%d): %v", target, err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("helper process %d still alive after Terminate", target)
	}
	lockers, err = FindLockers(path)
	if err != nil {
		t.Fatalf("FindLockers after terminate: %v", err)
	}
	if containsPID(lockers, target) {
		t.Fatalf("helper pid %d still locking after Terminate", target)
	}
}
