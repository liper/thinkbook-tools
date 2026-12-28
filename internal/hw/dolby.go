//go:build windows

package hw

import (
	"fmt"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

// 通过 Windows 原生 rpcrt4.dll (ncalrpc:[DaxRpcEndpoint]) 直连杜比官方 DAX3API.exe 服务，
// 零外部依赖、免管理员权限、不依赖 Lenovo Vantage。

var (
	procRpcStringBindingComposeW  = modRpcrt4.NewProc("RpcStringBindingComposeW")
	procRpcBindingFromStringBindW = modRpcrt4.NewProc("RpcBindingFromStringBindingW")
	procRpcStringFreeW            = modRpcrt4.NewProc("RpcStringFreeW")
	procRpcBindingFree            = modRpcrt4.NewProc("RpcBindingFree")
	procNdrClientCall2            = modRpcrt4.NewProc("NdrClientCall2")
	procLocalAlloc                = modKernel32.NewProc("LocalAlloc")
)

const lmemFixed = 0x0000

// DolbyProfileID 表示 Dolby DAX3 音效预设档位。
type DolbyProfileID int32

const (
	DolbyProfileDynamic DolbyProfileID = 0
	DolbyProfileMovie   DolbyProfileID = 1
	DolbyProfileMusic   DolbyProfileID = 2
	DolbyProfileGame    DolbyProfileID = 3
	DolbyProfileVoice   DolbyProfileID = 4
	DolbyProfileCustom  DolbyProfileID = 5
)

func (p DolbyProfileID) Key() string {
	switch p {
	case DolbyProfileDynamic:
		return "dynamic"
	case DolbyProfileMovie:
		return "movie"
	case DolbyProfileMusic:
		return "music"
	case DolbyProfileGame:
		return "game"
	case DolbyProfileVoice:
		return "voice"
	case DolbyProfileCustom:
		return "custom"
	default:
		return fmt.Sprintf("profile_%d", int(p))
	}
}

func (p DolbyProfileID) Label() string {
	switch p {
	case DolbyProfileDynamic:
		return "动态（智能自适应）"
	case DolbyProfileMovie:
		return "电影"
	case DolbyProfileMusic:
		return "音乐"
	case DolbyProfileGame:
		return "游戏"
	case DolbyProfileVoice:
		return "语音"
	case DolbyProfileCustom:
		return "自定义"
	default:
		return fmt.Sprintf("模式 %d", int(p))
	}
}

func ParseDolbyProfile(s string) (DolbyProfileID, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "0", "dynamic", "auto":
		return DolbyProfileDynamic, true
	case "1", "movie", "cinema":
		return DolbyProfileMovie, true
	case "2", "music":
		return DolbyProfileMusic, true
	case "3", "game":
		return DolbyProfileGame, true
	case "4", "voice":
		return DolbyProfileVoice, true
	case "5", "custom", "personalize":
		return DolbyProfileCustom, true
	default:
		return -1, false
	}
}

// DolbyStatusInfo 描述杜比音效当前开关、模式与服务版本。
type DolbyStatusInfo struct {
	Available    bool
	Enabled      bool
	Profile      DolbyProfileID
	ProfileKey   string
	ProfileLabel string
	Version      string
}

// --- MIDL / NDR 客户端元数据（对应 DAX3API.exe UUID 11c6212d-d5f3-4500-ab16-634dc63037be v1.0）---

type rpcSyntaxID struct {
	SyntaxGUID GUID
	MajorVer   uint16
	MinorVer   uint16
}

type rpcClientInterface struct {
	Length           uint32
	InterfaceID      rpcSyntaxID
	TransferSyntax   rpcSyntaxID
	DispatchTable    uintptr
	RpcProtseqCount  uint32
	RpcProtseqEndpt  uintptr
	Reserved         uintptr
	InterpreterInfo  uintptr
	Flags            uint32
}

type midlStubDesc struct {
	RpcInterfaceInformation   uintptr
	PfnAllocate               uintptr
	PfnFree                   uintptr
	ImplicitHandleInfo        uintptr
	ApfnNdrRundownRoutines    uintptr
	AGenericBindingPairs      uintptr
	ApfnExprEval              uintptr
	AXmitQuintuple            uintptr
	PFormatTypes              uintptr
	FCheckBounds              int32
	Version                   uint32
	PMallocFreeStruct         uintptr
	MIDLVersion               int32
	CommFaultOffsets          uintptr
	AUserMarshalQuadruple     uintptr
	NotifyRoutineTable        uintptr
	MFlags                    uintptr
	CsRoutineTables           uintptr
	ProxyServerInfo           uintptr
	PExprInfo                 uintptr
}

var (
	dolbyRPCOnce     sync.Once
	dolbyRPCMu       sync.Mutex
	dolbyClientIf    rpcClientInterface
	dolbyStubDesc    midlStubDesc
	dolbyAllocCb     uintptr
	dolbyFreeCb      uintptr

	// 来自 DAX3API.exe / DolbyHSASupport.dll 的精简 NDR TypeFormat（覆盖 Op 0/1/2/5/6/7/8）
	dolbyTypeFormat = [24]byte{
		0x00, 0x00,
		0x11, 0x04, 0x02, 0x00, // [2]  FC_RP -> [6]
		0x30, 0xA4, 0x00, 0x00, // [6]  FC_BIND_CONTEXT [out]
		0x11, 0x04, 0x02, 0x00, // [10] FC_RP -> [14]
		0x30, 0xE5, 0x00, 0x00, // [14] FC_BIND_CONTEXT [in, out]
		0x30, 0x45, 0x00, 0x00, // [18] FC_BIND_CONTEXT [in]
		0x00, 0x00,
	}

	// Op[0]: OpenContext(handle_t hBind, [out] HCONTEXT* pCtx)
	dolbyOpOpen = [...]byte{
		0x00, 0x48, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x10, 0x00, 0x32, 0x00, 0x00, 0x00, 0x00, 0x00,
		0x38, 0x00, 0x40, 0x01, 0x0A, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		0x10, 0x01, 0x08, 0x00, 0x06, 0x00,
	}
	// Op[1]: CloseContext([in, out] HCONTEXT* pCtx)
	dolbyOpClose = [...]byte{
		0x00, 0x48, 0x00, 0x00, 0x00, 0x00, 0x01, 0x00, 0x08, 0x00, 0x30, 0xE4, 0x00, 0x00, 0x00, 0x00,
		0x38, 0x00, 0x38, 0x00, 0x40, 0x01, 0x0A, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		0x18, 0x01, 0x00, 0x00, 0x0E, 0x00,
	}
	// Op[2]: GetVersion(HCONTEXT ctx, [out] int32* v1, *v2, *v3, *v4)
	dolbyOpGetVersion = [...]byte{
		0x00, 0x48, 0x00, 0x00, 0x00, 0x00, 0x02, 0x00, 0x28, 0x00, 0x30, 0x44, 0x00, 0x00, 0x00, 0x00,
		0x24, 0x00, 0x70, 0x00, 0x40, 0x05, 0x0A, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		0x08, 0x00, 0x00, 0x00, 0x12, 0x00,
		0x50, 0x21, 0x08, 0x00, 0x08, 0x00,
		0x50, 0x21, 0x10, 0x00, 0x08, 0x00,
		0x50, 0x21, 0x18, 0x00, 0x08, 0x00,
		0x50, 0x21, 0x20, 0x00, 0x08, 0x00,
	}
	// Op[5]: GetDolbyEnabled(HCONTEXT ctx, [out] int16* enabled)
	dolbyOpGetEnabled = [...]byte{
		0x00, 0x48, 0x00, 0x00, 0x00, 0x00, 0x05, 0x00, 0x10, 0x00, 0x30, 0x44, 0x00, 0x00, 0x00, 0x00,
		0x24, 0x00, 0x1A, 0x00, 0x40, 0x02, 0x0A, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		0x08, 0x00, 0x00, 0x00, 0x12, 0x00,
		0x50, 0x21, 0x08, 0x00, 0x06, 0x00,
	}
	// Op[6]: SetDolbyEnabled(HCONTEXT ctx, [in] int16 enabled)
	dolbyOpSetEnabled = [...]byte{
		0x00, 0x48, 0x00, 0x00, 0x00, 0x00, 0x06, 0x00, 0x10, 0x00, 0x30, 0x44, 0x00, 0x00, 0x00, 0x00,
		0x2A, 0x00, 0x00, 0x00, 0x40, 0x02, 0x0A, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		0x08, 0x00, 0x00, 0x00, 0x12, 0x00,
		0x48, 0x00, 0x08, 0x00, 0x06, 0x00,
	}
	// Op[7]: GetActiveProfile(HCONTEXT ctx, [out] int32* profile)
	dolbyOpGetProfile = [...]byte{
		0x00, 0x48, 0x00, 0x00, 0x00, 0x00, 0x07, 0x00, 0x10, 0x00, 0x30, 0x44, 0x00, 0x00, 0x00, 0x00,
		0x24, 0x00, 0x1C, 0x00, 0x40, 0x02, 0x0A, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		0x08, 0x00, 0x00, 0x00, 0x12, 0x00,
		0x50, 0x21, 0x08, 0x00, 0x08, 0x00,
	}
	// Op[8]: SetActiveProfile(HCONTEXT ctx, [in] int32 profile)
	dolbyOpSetProfile = [...]byte{
		0x00, 0x48, 0x00, 0x00, 0x00, 0x00, 0x08, 0x00, 0x10, 0x00, 0x30, 0x44, 0x00, 0x00, 0x00, 0x00,
		0x2C, 0x00, 0x00, 0x00, 0x40, 0x02, 0x0A, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		0x08, 0x00, 0x00, 0x00, 0x12, 0x00,
		0x48, 0x00, 0x08, 0x00, 0x08, 0x00,
	}
)

func initDolbyRPCStub() {
	dolbyRPCOnce.Do(func() {
		dolbyAllocCb = syscall.NewCallback(func(size uintptr) uintptr {
			if size == 0 {
				size = 1
			}
			ptr, _, _ := procLocalAlloc.Call(lmemFixed, size)
			return ptr
		})
		dolbyFreeCb = syscall.NewCallback(func(ptr uintptr) uintptr {
			if ptr != 0 {
				procLocalFree.Call(ptr)
			}
			return 0
		})
		dolbyClientIf = rpcClientInterface{
			Length: uint32(unsafe.Sizeof(rpcClientInterface{})),
			InterfaceID: rpcSyntaxID{
				// {11c6212d-d5f3-4500-ab16-634dc63037be} v1.0
				SyntaxGUID: GUID{0x11c6212d, 0xd5f3, 0x4500, [8]byte{0xab, 0x16, 0x63, 0x4d, 0xc6, 0x30, 0x37, 0xbe}},
				MajorVer:   1,
				MinorVer:   0,
			},
			TransferSyntax: rpcSyntaxID{
				// NDR 2.0: {8a885d04-1ceb-11c9-9fe8-08002b104860} v2.0
				SyntaxGUID: GUID{0x8a885d04, 0x1ceb, 0x11c9, [8]byte{0x9f, 0xe8, 0x08, 0x00, 0x2b, 0x10, 0x48, 0x60}},
				MajorVer:   2,
				MinorVer:   0,
			},
		}
		dolbyStubDesc = midlStubDesc{
			RpcInterfaceInformation: uintptr(unsafe.Pointer(&dolbyClientIf)),
			PfnAllocate:             dolbyAllocCb,
			PfnFree:                 dolbyFreeCb,
			PFormatTypes:            uintptr(unsafe.Pointer(&dolbyTypeFormat[0])),
			FCheckBounds:            1,
			Version:                 0x60001,
			MIDLVersion:             0x8010274,
			MFlags:                  1,
		}
	})
}

func withDolbySession(fn func(ctx uintptr) error) (retErr error) {
	dolbyRPCMu.Lock()
	defer dolbyRPCMu.Unlock()

	if procRpcStringBindingComposeW.Find() != nil || procNdrClientCall2.Find() != nil {
		return fmt.Errorf("系统不支持 Windows RPC 运行时")
	}
	initDolbyRPCStub()

	protSeq, _ := syscall.UTF16PtrFromString("ncalrpc")
	endpoint, _ := syscall.UTF16PtrFromString("DaxRpcEndpoint")

	var strBinding uintptr
	st, _, _ := procRpcStringBindingComposeW.Call(
		0,
		uintptr(unsafe.Pointer(protSeq)),
		0,
		uintptr(unsafe.Pointer(endpoint)),
		0,
		uintptr(unsafe.Pointer(&strBinding)),
	)
	if st != 0 || strBinding == 0 {
		return fmt.Errorf("构建杜比 RPC 绑定字符串失败 (code=%d)", st)
	}
	defer procRpcStringFreeW.Call(uintptr(unsafe.Pointer(&strBinding)))

	var hBind uintptr
	st, _, _ = procRpcBindingFromStringBindW.Call(strBinding, uintptr(unsafe.Pointer(&hBind)))
	if st != 0 || hBind == 0 {
		return fmt.Errorf("连接杜比 DAX3 服务失败 (code=%d)", st)
	}
	defer procRpcBindingFree.Call(uintptr(unsafe.Pointer(&hBind)))

	// 注意：NdrClientCall2 在服务未运行时可能触发 RPC SEH 异常，Go 运行时无法直接 recover SEH，
	// 因此先通过 OpenSCManager/QueryServiceStatus 校验 DolbyDAXAPI 服务正在运行再发起 RPC 调用。
	if !isServiceRunning("DolbyDAXAPI") {
		return fmt.Errorf("DolbyDAXAPI 服务未运行，请确认已安装杜比音频驱动")
	}

	var ctxHandle uintptr
	procNdrClientCall2.Call(
		uintptr(unsafe.Pointer(&dolbyStubDesc)),
		uintptr(unsafe.Pointer(&dolbyOpOpen[0])),
		hBind,
		uintptr(unsafe.Pointer(&ctxHandle)),
	)
	if ctxHandle == 0 {
		return fmt.Errorf("打开杜比 DAX3 RPC 会话失败")
	}
	defer func() {
		if ctxHandle != 0 {
			procNdrClientCall2.Call(
				uintptr(unsafe.Pointer(&dolbyStubDesc)),
				uintptr(unsafe.Pointer(&dolbyOpClose[0])),
				uintptr(unsafe.Pointer(&ctxHandle)),
			)
		}
	}()

	return fn(ctxHandle)
}

var (
	procOpenSCManagerW     = modAdvapi32.NewProc("OpenSCManagerW")
	procOpenServiceW       = modAdvapi32.NewProc("OpenServiceW")
	procQueryServiceStatus = modAdvapi32.NewProc("QueryServiceStatus")
	procCloseServiceHandle = modAdvapi32.NewProc("CloseServiceHandle")
)

type serviceStatus struct {
	ServiceType             uint32
	CurrentState            uint32
	ControlsAccepted        uint32
	Win32ExitCode           uint32
	ServiceSpecificExitCode uint32
	CheckPoint              uint32
	WaitHint                uint32
}

const (
	scManagerConnect    = 0x0001
	serviceQueryStatus  = 0x0004
	serviceStateRunning = 0x0004
)

func isServiceRunning(name string) bool {
	if procOpenSCManagerW.Find() != nil {
		return false
	}
	scm, _, _ := procOpenSCManagerW.Call(0, 0, scManagerConnect)
	if scm == 0 {
		return false
	}
	defer procCloseServiceHandle.Call(scm)

	svcName, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return false
	}
	svc, _, _ := procOpenServiceW.Call(scm, uintptr(unsafe.Pointer(svcName)), serviceQueryStatus)
	if svc == 0 {
		return false
	}
	defer procCloseServiceHandle.Call(svc)

	var st serviceStatus
	ok, _, _ := procQueryServiceStatus.Call(svc, uintptr(unsafe.Pointer(&st)))
	return ok != 0 && st.CurrentState == serviceStateRunning
}

// GetDolbyStatus 读取杜比音效开关状态、当前音效模式与驱动版本（免管理员权限）。
func GetDolbyStatus() (DolbyStatusInfo, error) {
	var info DolbyStatusInfo
	err := withDolbySession(func(ctx uintptr) error {
		var enabled int16
		procNdrClientCall2.Call(
			uintptr(unsafe.Pointer(&dolbyStubDesc)),
			uintptr(unsafe.Pointer(&dolbyOpGetEnabled[0])),
			ctx,
			uintptr(unsafe.Pointer(&enabled)),
		)
		var profile int32
		procNdrClientCall2.Call(
			uintptr(unsafe.Pointer(&dolbyStubDesc)),
			uintptr(unsafe.Pointer(&dolbyOpGetProfile[0])),
			ctx,
			uintptr(unsafe.Pointer(&profile)),
		)
		var v1, v2, v3, v4 int32
		procNdrClientCall2.Call(
			uintptr(unsafe.Pointer(&dolbyStubDesc)),
			uintptr(unsafe.Pointer(&dolbyOpGetVersion[0])),
			ctx,
			uintptr(unsafe.Pointer(&v1)),
			uintptr(unsafe.Pointer(&v2)),
			uintptr(unsafe.Pointer(&v3)),
			uintptr(unsafe.Pointer(&v4)),
		)
		info.Available = true
		info.Enabled = enabled != 0
		info.Profile = DolbyProfileID(profile)
		info.ProfileKey = info.Profile.Key()
		info.ProfileLabel = info.Profile.Label()
		if v1 > 0 {
			info.Version = fmt.Sprintf("%d.%d.%d.%d", v1, v2, v3, v4)
		}
		return nil
	})
	return info, err
}

// SetDolbyEnabled 一键开启或关闭杜比音效（免管理员权限）。
func SetDolbyEnabled(enable bool) (DolbyStatusInfo, error) {
	err := withDolbySession(func(ctx uintptr) error {
		// VARIANT_BOOL: -1 (0xFFFF) = True, 0 = False
		var val uintptr
		if enable {
			val = 0xFFFF
		}
		procNdrClientCall2.Call(
			uintptr(unsafe.Pointer(&dolbyStubDesc)),
			uintptr(unsafe.Pointer(&dolbyOpSetEnabled[0])),
			ctx,
			val,
		)
		return nil
	})
	if err != nil {
		return DolbyStatusInfo{}, err
	}
	return GetDolbyStatus()
}

// SetDolbyProfile 切换杜比音效模式（动态/电影/音乐/游戏/语音/自定义，免管理员权限）。
func SetDolbyProfile(profile DolbyProfileID) (DolbyStatusInfo, error) {
	if profile < DolbyProfileDynamic || profile > DolbyProfileCustom {
		return DolbyStatusInfo{}, fmt.Errorf("不支持的杜比模式编号: %d", int(profile))
	}
	err := withDolbySession(func(ctx uintptr) error {
		procNdrClientCall2.Call(
			uintptr(unsafe.Pointer(&dolbyStubDesc)),
			uintptr(unsafe.Pointer(&dolbyOpSetProfile[0])),
			ctx,
			uintptr(uint32(profile)),
		)
		return nil
	})
	if err != nil {
		return DolbyStatusInfo{}, err
	}
	return GetDolbyStatus()
}
