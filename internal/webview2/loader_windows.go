//go:build windows

package webview2

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"thinkbook-tools/internal/winreg"
)

const (
	// WebView2 Evergreen Runtime 注册表客户端 GUID。
	webview2ClientGUID = `{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}`
	edgeClientsSubKey  = `SOFTWARE\Microsoft\EdgeUpdate\Clients\` + webview2ClientGUID
	edgeClientsWOWKey  = `SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\Clients\` + webview2ClientGUID
)

// ErrRuntimeNotFound 表示当前系统未检测到 Microsoft Edge WebView2 Runtime。
var ErrRuntimeNotFound = errors.New("未检测到 Microsoft Edge WebView2 Runtime（Windows 11 默认内置，Windows 10 请前往微软官网安装 Evergreen WebView2 Runtime）")

var (
	loaderMu   sync.Mutex
	loadedDLL  *syscall.DLL
	createProc *syscall.Proc
	loadedPath string
)

// FindRuntimeDLL 查找系统已安装的 EmbeddedBrowserWebView.dll 路径。
func FindRuntimeDLL() (string, error) {
	candidates := make([]string, 0, 8)

	// 1. 优先通过 EdgeUpdate 官方注册表项定位版本与安装目录。
	for _, spec := range []struct {
		root uintptr
		path string
	}{
		{winreg.CurrentUser, edgeClientsSubKey},
		{winreg.LocalMachine, edgeClientsWOWKey},
		{winreg.LocalMachine, edgeClientsSubKey},
	} {
		if dllPath := findDLLFromRegistry(spec.root, spec.path); dllPath != "" {
			candidates = append(candidates, dllPath)
		}
	}

	// 2. 兜底扫描标准 Evergreen WebView2 安装目录（按版本号降序）。
	scanRoots := []string{}
	if pf86 := os.Getenv("ProgramFiles(x86)"); pf86 != "" {
		scanRoots = append(scanRoots, filepath.Join(pf86, "Microsoft", "EdgeWebView", "Application"))
	}
	if pf := os.Getenv("ProgramFiles"); pf != "" {
		scanRoots = append(scanRoots, filepath.Join(pf, "Microsoft", "EdgeWebView", "Application"))
	}
	if local := os.Getenv("LOCALAPPDATA"); local != "" {
		scanRoots = append(scanRoots, filepath.Join(local, "Microsoft", "EdgeWebView", "Application"))
	}
	for _, root := range scanRoots {
		if dllPath := findNewestDLLInAppDir(root); dllPath != "" {
			candidates = append(candidates, dllPath)
		}
	}

	for _, p := range candidates {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, nil
		}
	}
	return "", ErrRuntimeNotFound
}

func findDLLFromRegistry(root uintptr, subKey string) string {
	key, err := winreg.Open(root, subKey, false)
	if err != nil {
		return ""
	}
	defer key.Close()

	pv, _ := key.GetStringValue("pv")
	loc, _ := key.GetStringValue("location")
	eb, _ := key.GetStringValue("ebwebview")

	if eb != "" {
		p := filepath.Join(eb, "EBWebView", "x64", "EmbeddedBrowserWebView.dll")
		if fileExists(p) {
			return p
		}
	}
	if loc != "" && pv != "" {
		p := filepath.Join(loc, pv, "EBWebView", "x64", "EmbeddedBrowserWebView.dll")
		if fileExists(p) {
			return p
		}
	}
	if loc != "" {
		if p := findNewestDLLInAppDir(loc); p != "" {
			return p
		}
	}
	return ""
}

func findNewestDLLInAppDir(appDir string) string {
	entries, err := os.ReadDir(appDir)
	if err != nil {
		return ""
	}
	var vers []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		if len(name) > 0 && name[0] >= '0' && name[0] <= '9' {
			vers = append(vers, name)
		}
	}
	sort.Slice(vers, func(i, j int) bool {
		return compareDottedVersion(vers[i], vers[j]) > 0
	})
	for _, v := range vers {
		p := filepath.Join(appDir, v, "EBWebView", "x64", "EmbeddedBrowserWebView.dll")
		if fileExists(p) {
			return p
		}
	}
	return ""
}

func compareDottedVersion(a, b string) int {
	pa := strings.Split(a, ".")
	pb := strings.Split(b, ".")
	n := len(pa)
	if len(pb) > n {
		n = len(pb)
	}
	for i := 0; i < n; i++ {
		var va, vb int
		if i < len(pa) {
			va, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			vb, _ = strconv.Atoi(pb[i])
		}
		if va != vb {
			if va > vb {
				return 1
			}
			return -1
		}
	}
	return 0
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func ensureCreateEnvProc() (*syscall.Proc, error) {
	loaderMu.Lock()
	defer loaderMu.Unlock()

	if createProc != nil {
		return createProc, nil
	}
	dllPath, err := FindRuntimeDLL()
	if err != nil {
		return nil, err
	}
	dll, err := syscall.LoadDLL(dllPath)
	if err != nil {
		return nil, fmt.Errorf("加载 EmbeddedBrowserWebView.dll 失败 (%s): %w", dllPath, err)
	}
	proc, err := dll.FindProc("CreateWebViewEnvironmentWithOptionsInternal")
	if err != nil {
		_ = dll.Release()
		return nil, fmt.Errorf("未找到 CreateWebViewEnvironmentWithOptionsInternal 导出函数: %w", err)
	}
	loadedDLL = dll
	createProc = proc
	loadedPath = dllPath
	return createProc, nil
}

// RuntimeDLLPath 返回已加载的 EmbeddedBrowserWebView.dll 路径（未加载时返回空）。
func RuntimeDLLPath() string {
	loaderMu.Lock()
	defer loaderMu.Unlock()
	return loadedPath
}

func createCoreWebView2Environment(userDataFolder string, handler uintptr) error {
	proc, err := ensureCreateEnvProc()
	if err != nil {
		return err
	}
	var udfPtr uintptr
	if userDataFolder != "" {
		u16, err := syscall.UTF16PtrFromString(userDataFolder)
		if err != nil {
			return err
		}
		udfPtr = uintptr(unsafe.Pointer(u16))
		defer runtimeKeepAlivePtr(u16)
	}
	// CreateWebViewEnvironmentWithOptionsInternal(
	//   bool checkRunningInstance = true (1),
	//   int runtimeType = 0 (Installed Evergreen),
	//   PCWSTR userDataFolder,
	//   IUnknown* environmentOptions = NULL (0),
	//   ICoreWebView2CreateCoreWebView2EnvironmentCompletedHandler* handler
	// ) -> HRESULT
	hr, _, _ := proc.Call(1, 0, udfPtr, 0, handler)
	if int32(hr) < 0 {
		return fmt.Errorf("CreateWebViewEnvironmentWithOptionsInternal 失败: HRESULT=0x%08X", uint32(hr))
	}
	return nil
}

// runtimeKeepAlivePtr 确保传入 syscall 的字符串在调用返回前不被 GC 回收。
func runtimeKeepAlivePtr(p *uint16) {
	if p == nil {
		return
	}
	_ = *p
}
