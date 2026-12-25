//go:build windows

package update

import (
	"bytes"
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

const (
	winhttpAccessTypeDefaultProxy   = 0
	winhttpAccessTypeAutomaticProxy = 4

	winhttpFlagSecure = 0x00800000

	winhttpAddReqFlagAdd     = 0x20000000
	winhttpAddReqFlagReplace = 0x80000000

	winhttpQueryStatusCode = 19
	winhttpQueryFlagNumber = 0x20000000

	defaultHTTPTimeout = 10 * time.Second
)

var (
	modWinHTTP = syscall.NewLazyDLL("winhttp.dll")

	procWinHttpOpen               = modWinHTTP.NewProc("WinHttpOpen")
	procWinHttpSetTimeouts        = modWinHTTP.NewProc("WinHttpSetTimeouts")
	procWinHttpConnect            = modWinHTTP.NewProc("WinHttpConnect")
	procWinHttpOpenRequest        = modWinHTTP.NewProc("WinHttpOpenRequest")
	procWinHttpAddRequestHeaders  = modWinHTTP.NewProc("WinHttpAddRequestHeaders")
	procWinHttpSendRequest        = modWinHTTP.NewProc("WinHttpSendRequest")
	procWinHttpReceiveResponse    = modWinHTTP.NewProc("WinHttpReceiveResponse")
	procWinHttpQueryHeaders       = modWinHTTP.NewProc("WinHttpQueryHeaders")
	procWinHttpQueryDataAvailable = modWinHTTP.NewProc("WinHttpQueryDataAvailable")
	procWinHttpReadData           = modWinHTTP.NewProc("WinHttpReadData")
	procWinHttpCloseHandle        = modWinHTTP.NewProc("WinHttpCloseHandle")
)

// winHTTPGet 通过 Windows 原生 winhttp.dll 发起 GET 请求：
// 零 Go net/http 与 crypto/tls 静态体积，并原生复用系统代理与 SChannel TLS。
func winHTTPGet(ctx context.Context, rawURL string, headers map[string]string, maxBytes int64) (int, []byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return 0, nil, err
	}

	u, err := url.Parse(rawURL)
	if err != nil {
		return 0, nil, err
	}
	host := u.Hostname()
	if host == "" {
		return 0, nil, fmt.Errorf("无效 URL: %q", rawURL)
	}
	isHTTPS := strings.EqualFold(u.Scheme, "https")
	var port uint16 = 80
	if isHTTPS {
		port = 443
	}
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n <= 0 || n > 65535 {
			return 0, nil, fmt.Errorf("无效端口: %q", p)
		}
		port = uint16(n)
	}

	timeoutMs := int32(defaultHTTPTimeout / time.Millisecond)
	if deadline, ok := ctx.Deadline(); ok {
		rem := time.Until(deadline)
		if rem <= 0 {
			return 0, nil, context.DeadlineExceeded
		}
		ms := int32(rem / time.Millisecond)
		if ms < 1 {
			ms = 1
		}
		timeoutMs = ms
	}

	ua, _ := syscall.UTF16PtrFromString("ThinkBookTools")
	hSession, _, err := procWinHttpOpen.Call(
		uintptr(unsafe.Pointer(ua)),
		winhttpAccessTypeAutomaticProxy,
		0, 0, 0,
	)
	if hSession == 0 {
		// 兼容旧版系统不支持 AUTOMATIC_PROXY 的情况
		hSession, _, err = procWinHttpOpen.Call(
			uintptr(unsafe.Pointer(ua)),
			winhttpAccessTypeDefaultProxy,
			0, 0, 0,
		)
	}
	if hSession == 0 {
		return 0, nil, fmt.Errorf("WinHttpOpen 失败: %w", err)
	}
	defer procWinHttpCloseHandle.Call(hSession)

	procWinHttpSetTimeouts.Call(
		hSession,
		uintptr(timeoutMs),
		uintptr(timeoutMs),
		uintptr(timeoutMs),
		uintptr(timeoutMs),
	)

	hostPtr, _ := syscall.UTF16PtrFromString(host)
	hConnect, _, err := procWinHttpConnect.Call(hSession, uintptr(unsafe.Pointer(hostPtr)), uintptr(port), 0)
	if hConnect == 0 {
		return 0, nil, fmt.Errorf("WinHttpConnect 失败: %w", err)
	}
	defer procWinHttpCloseHandle.Call(hConnect)

	verbPtr, _ := syscall.UTF16PtrFromString("GET")
	objPath := u.RequestURI()
	if objPath == "" {
		objPath = "/"
	}
	objPtr, _ := syscall.UTF16PtrFromString(objPath)
	var reqFlags uintptr
	if isHTTPS {
		reqFlags = winhttpFlagSecure
	}
	hRequest, _, err := procWinHttpOpenRequest.Call(
		hConnect,
		uintptr(unsafe.Pointer(verbPtr)),
		uintptr(unsafe.Pointer(objPtr)),
		0, 0, 0,
		reqFlags,
	)
	if hRequest == 0 {
		return 0, nil, fmt.Errorf("WinHttpOpenRequest 失败: %w", err)
	}

	var reqClosed atomic.Bool
	closeReq := func() {
		if reqClosed.CompareAndSwap(false, true) {
			procWinHttpCloseHandle.Call(hRequest)
		}
	}
	defer closeReq()

	// 支持 context 取消/超时主动打断阻塞中的 WinHTTP 请求
	doneCh := make(chan struct{})
	defer close(doneCh)
	if ctx.Done() != nil {
		go func() {
			select {
			case <-ctx.Done():
				closeReq()
			case <-doneCh:
			}
		}()
	}

	if len(headers) > 0 {
		var hb strings.Builder
		for k, v := range headers {
			hb.WriteString(k)
			hb.WriteString(": ")
			hb.WriteString(v)
			hb.WriteString("\r\n")
		}
		hdrPtr, _ := syscall.UTF16PtrFromString(hb.String())
		procWinHttpAddRequestHeaders.Call(
			hRequest,
			uintptr(unsafe.Pointer(hdrPtr)),
			^uintptr(0),
			winhttpAddReqFlagAdd|winhttpAddReqFlagReplace,
		)
	}

	if ret, _, err := procWinHttpSendRequest.Call(hRequest, 0, 0, 0, 0, 0, 0); ret == 0 {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return 0, nil, ctxErr
		}
		return 0, nil, fmt.Errorf("WinHttpSendRequest 失败: %w", err)
	}
	if ret, _, err := procWinHttpReceiveResponse.Call(hRequest, 0); ret == 0 {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return 0, nil, ctxErr
		}
		return 0, nil, fmt.Errorf("WinHttpReceiveResponse 失败: %w", err)
	}

	var statusCode uint32
	statusSize := uint32(unsafe.Sizeof(statusCode))
	if ret, _, err := procWinHttpQueryHeaders.Call(
		hRequest,
		winhttpQueryStatusCode|winhttpQueryFlagNumber,
		0,
		uintptr(unsafe.Pointer(&statusCode)),
		uintptr(unsafe.Pointer(&statusSize)),
		0,
	); ret == 0 {
		return 0, nil, fmt.Errorf("读取 HTTP 状态码失败: %w", err)
	}

	var out bytes.Buffer
	for {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return int(statusCode), nil, ctxErr
		}
		var avail uint32
		if ret, _, err := procWinHttpQueryDataAvailable.Call(hRequest, uintptr(unsafe.Pointer(&avail))); ret == 0 {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return int(statusCode), nil, ctxErr
			}
			return int(statusCode), nil, fmt.Errorf("WinHttpQueryDataAvailable 失败: %w", err)
		}
		if avail == 0 {
			break
		}
		toRead := int64(avail)
		if maxBytes > 0 {
			rem := maxBytes - int64(out.Len())
			if rem <= 0 {
				break
			}
			if toRead > rem {
				toRead = rem
			}
		}
		if toRead > 64*1024 {
			toRead = 64 * 1024
		}
		chunk := make([]byte, toRead)
		var n uint32
		if ret, _, err := procWinHttpReadData.Call(
			hRequest,
			uintptr(unsafe.Pointer(&chunk[0])),
			uintptr(len(chunk)),
			uintptr(unsafe.Pointer(&n)),
		); ret == 0 {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return int(statusCode), nil, ctxErr
			}
			return int(statusCode), nil, fmt.Errorf("WinHttpReadData 失败: %w", err)
		}
		if n == 0 {
			break
		}
		out.Write(chunk[:n])
	}
	return int(statusCode), out.Bytes(), nil
}
