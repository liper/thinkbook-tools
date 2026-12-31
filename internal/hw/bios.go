//go:build windows

package hw

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"thinkbook-tools/internal/winreg"
)

// 通过纯 Go COM (IWbemLocator / IWbemServices) 直连 root\WMI 访问 Lenovo BIOS WMI 接口：
//   - Lenovo_BiosSetting（查询全部设置项，当前系统免管理员可读；遇 0x80041003 返回 ErrNeedAdminPrivilege）
//   - Lenovo_SetBiosSetting / Lenovo_SaveBiosSettings / Lenovo_DiscardBiosSettings（需管理员权限）

const (
	coinitMultithreaded      = 0x0
	clsctxInprocServer       = 0x1
	rpcEChangedMode          = 0x80010106
	wbemEAccessDenied        = 0x80041003
	wbemFlagForwardOnly      = 0x20
	wbemFlagReturnImmed      = 0x10
	wbemInfinite             = 0xFFFFFFFF
	rpcCAuthnWinNT           = 10
	rpcCAuthzNone            = 0
	rpcCAuthnLevelPktPrivacy = 6
	rpcCImpLevelImperson     = 3
	eoacNone                 = 0
	vtBSTR                   = 8
)

var (
	procCoInitializeEx    = modOle32.NewProc("CoInitializeEx")
	procCoUninitialize    = modOle32.NewProc("CoUninitialize")
	procCoCreateInstance  = modOle32.NewProc("CoCreateInstance")
	procCoSetProxyBlanket = modOle32.NewProc("CoSetProxyBlanket")
	procSysAllocString    = modOleAut32.NewProc("SysAllocString")
	procSysFreeString     = modOleAut32.NewProc("SysFreeString")
	procVariantClear      = modOleAut32.NewProc("VariantClear")

	// CLSID_WbemLocator = {4590F811-1D3A-11D0-891F-00AA004B2E24}
	clsidWbemLocator = GUID{0x4590f811, 0x1d3a, 0x11d0, [8]byte{0x89, 0x1f, 0x00, 0xaa, 0x00, 0x4b, 0x2e, 0x24}}
	// IID_IWbemLocator  = {DC12A687-737F-11CF-884D-00AA004B2E24}
	iidIWbemLocator = GUID{0xdc12a687, 0x737f, 0x11cf, [8]byte{0x88, 0x4d, 0x00, 0xaa, 0x00, 0x4b, 0x2e, 0x24}}
)

type comObject struct {
	vtbl *comVtbl
}

type comVtbl struct {
	methods [32]uintptr
}

type oleVariant struct {
	VT        uint16
	Reserved1 uint16
	Reserved2 uint16
	Reserved3 uint16
	Val       uintptr
	Pad       uintptr
}

type oleVariantOut struct {
	VT        uint16
	Reserved1 uint16
	Reserved2 uint16
	Reserved3 uint16
	Val       *uint16
	Pad       uintptr
}

func comRelease(obj *comObject) {
	if obj == nil {
		return
	}
	syscall.SyscallN(obj.vtbl.methods[2], uintptr(unsafe.Pointer(obj)))
}

func allocBSTR(s string) uintptr {
	p, err := syscall.UTF16PtrFromString(s)
	if err != nil {
		return 0
	}
	b, _, _ := procSysAllocString.Call(uintptr(unsafe.Pointer(p)))
	return b
}

func freeBSTR(b uintptr) {
	if b != 0 {
		procSysFreeString.Call(b)
	}
}

func variantToString(v *oleVariantOut) string {
	if v == nil || v.VT != vtBSTR || v.Val == nil {
		return ""
	}
	return utf16PtrToString(v.Val)
}

func runCOMThread[T any](fn func() (T, error)) (T, error) {
	type res struct {
		v   T
		err error
	}
	ch := make(chan res, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		hr, _, _ := procCoInitializeEx.Call(0, coinitMultithreaded)
		needUninit := hr == 0 || hr == 1
		if hr != 0 && hr != 1 && uint32(hr) != rpcEChangedMode {
			var zero T
			ch <- res{v: zero, err: fmt.Errorf("CoInitializeEx 失败 (hr=0x%08X)", uint32(hr))}
			return
		}
		if needUninit {
			defer procCoUninitialize.Call()
		}
		v, err := fn()
		ch <- res{v: v, err: err}
	}()
	r := <-ch
	return r.v, r.err
}

func setWMIProxyBlanket(proxy *comObject) {
	if proxy == nil {
		return
	}
	procCoSetProxyBlanket.Call(
		uintptr(unsafe.Pointer(proxy)),
		rpcCAuthnWinNT,
		rpcCAuthzNone,
		0,
		rpcCAuthnLevelPktPrivacy,
		rpcCImpLevelImperson,
		0,
		eoacNone,
	)
}

func connectRootWMI() (*comObject, error) {
	var locator *comObject
	hr, _, _ := procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidWbemLocator)),
		0,
		clsctxInprocServer,
		uintptr(unsafe.Pointer(&iidIWbemLocator)),
		uintptr(unsafe.Pointer(&locator)),
	)
	if int32(hr) < 0 || locator == nil {
		return nil, fmt.Errorf("创建 IWbemLocator 失败 (hr=0x%08X)", uint32(hr))
	}
	defer comRelease(locator)

	ns := allocBSTR(`ROOT\WMI`)
	defer freeBSTR(ns)

	var services *comObject
	// IWbemLocator::ConnectServer (vtable slot 3)
	hr, _, _ = syscall.SyscallN(
		locator.vtbl.methods[3],
		uintptr(unsafe.Pointer(locator)),
		ns,
		0, 0, 0, 0, 0, 0,
		uintptr(unsafe.Pointer(&services)),
	)
	if int32(hr) < 0 || services == nil {
		if uint32(hr) == wbemEAccessDenied {
			return nil, ErrNeedAdminPrivilege
		}
		return nil, fmt.Errorf("连接 ROOT\\WMI 失败 (hr=0x%08X)", uint32(hr))
	}

	setWMIProxyBlanket(services)
	return services, nil
}

// BiosSettingMeta 定义已知 BIOS 项的中文标签、分组、是否允许安全开关与可选值。
type BiosSettingMeta struct {
	Label       string
	Description string
	Category    string // "keyboard" | "power" | "privacy" | "ports" | "security"
	Editable    bool
	OnValue     string
	OffValue    string
	Order       int
}

var knownBiosMeta = map[string]BiosSettingMeta{
	// 键盘与快捷键
	"FnAndCtrlKeySwap": {
		Label: "Fn 与 Ctrl 键互换", Description: "交换左下角 Fn 与 Ctrl 键位（适合习惯 ThinkPad 键位的用户）",
		Category: "keyboard", Editable: true, OnValue: "Enable", OffValue: "Disable", Order: 10,
	},
	"FoolProofFnCtrl": {
		Label: "Fn/Ctrl 组合键防误触", Description: "单按或错按 Fn/Ctrl 时提供防误触容错保护",
		Category: "keyboard", Editable: true, OnValue: "Enable", OffValue: "Disable", Order: 20,
	},
	"F1-F12AsPrimaryFunction": {
		Label: "F1–F12 作为默认功能键", Description: "直接触发 F1–F12，无需按住 Fn",
		Category: "keyboard", Editable: true, OnValue: "Enable", OffValue: "Disable", Order: 30,
	},
	"HotkeyMode": {
		Label: "顶行热键优先", Description: "顶行按键默认直接调节亮度、音量等快捷功能",
		Category: "keyboard", Editable: true, OnValue: "Enable", OffValue: "Disable", Order: 40,
	},

	// 电源与唤醒
	"PowerOnWithACAttach": {
		Label: "通电自动开机", Description: "接入电源适配器或扩展坞供电时自动开机（适合合盖外接显示器）",
		Category: "power", Editable: true, OnValue: "Enable", OffValue: "Disable", Order: 100,
	},
	"WakeOnLan": {
		Label: "有线网络唤醒", Description: "允许通过有线网络远程唤醒电脑",
		Category: "power", Editable: true, OnValue: "AC Only", OffValue: "Disabled", Order: 110,
	},
	"WakeOnLanFromDock": {
		Label: "扩展坞网络唤醒", Description: "允许通过扩展坞网口远程唤醒电脑",
		Category: "power", Editable: true, OnValue: "Enable", OffValue: "Disable", Order: 120,
	},
	"FlipToStart": {
		Label: "开盖自动开机", Description: "与电源页「开盖开机」联动，建议优先在电源页操作",
		Category: "power", Editable: false, Order: 130,
	},
	"AlwaysOnUSB": {
		Label: "关机 USB 供电", Description: "与电源页「关机 USB 供电」联动，建议优先在电源页操作",
		Category: "power", Editable: false, Order: 140,
	},

	// 硬件隐私开关（固件级物理屏蔽）
	"IntegratedCamera": {
		Label: "内置摄像头", Description: "从硬件底层禁用或启用内置摄像头，重启生效",
		Category: "privacy", Editable: true, OnValue: "Enable", OffValue: "Disable", Order: 200,
	},
	"Microphone": {
		Label: "内置麦克风", Description: "从硬件底层禁用或启用内置麦克风，重启生效",
		Category: "privacy", Editable: true, OnValue: "Enable", OffValue: "Disable", Order: 210,
	},
	"FingerprintReader": {
		Label: "指纹识别", Description: "禁用或启用电源键指纹识别模块，重启生效",
		Category: "privacy", Editable: true, OnValue: "Enable", OffValue: "Disable", Order: 220,
	},

	// 端口与无线模块
	"Bluetooth": {
		Label: "内置蓝牙", Description: "禁用或启用内置蓝牙模块",
		Category: "ports", Editable: true, OnValue: "Enable", OffValue: "Disable", Order: 300,
	},
	"WirelessLAN": {
		Label: "无线网卡（Wi-Fi）", Description: "禁用或启用内置 Wi-Fi 模块",
		Category: "ports", Editable: true, OnValue: "Enable", OffValue: "Disable", Order: 310,
	},
	"EthernetLAN": {
		Label: "有线网口", Description: "禁用或启用板载有线网口",
		Category: "ports", Editable: true, OnValue: "Enable", OffValue: "Disable", Order: 320,
	},
	"MemoryCardSlot": {
		Label: "SD 读卡器", Description: "禁用或启用内置读卡器",
		Category: "ports", Editable: true, OnValue: "Enable", OffValue: "Disable", Order: 330,
	},
	"Thunderbolt(TM)": {
		Label: "雷电 / USB4 支持", Description: "关闭后仅停用雷电协议，普通 USB-C 功能保留",
		Category: "ports", Editable: true, OnValue: "Enable", OffValue: "Disable", Order: 340,
	},

	// 虚拟化与安全（默认只读锁定，防止误操作导致无法进系统或锁机）
	"Intel(R)VirtualizationTechnology": {
		Label: "Intel VT-x 硬件虚拟化", Description: "WSL2 / Docker / 虚拟机必需，默认只读体检",
		Category: "security", Editable: false, Order: 400,
	},
	"Intel(R)VT-dFeature": {
		Label: "Intel VT-d I/O 虚拟化", Description: "DMA 保护与设备直通支持，默认只读体检",
		Category: "security", Editable: false, Order: 410,
	},
	"SecureBoot": {
		Label: "安全启动（Secure Boot）", Description: "核心安全启动开关，已锁定只读防止误改导致 BitLocker 恢复",
		Category: "security", Editable: false, Order: 420,
	},
	"IntelPlatformTrustTechnology": {
		Label: "Intel PTT（TPM 2.0）", Description: "Windows 11 与 BitLocker 核心信任模块，锁定只读",
		Category: "security", Editable: false, Order: 430,
	},
	"BiosSelfHealing": {
		Label: "BIOS 自我修复", Description: "固件损坏时自动从备份区恢复，锁定只读",
		Category: "security", Editable: false, Order: 440,
	},
	"EnhancedWindowsBiometricSecurity": {
		Label: "增强 Windows 生物识别安全", Description: "基于虚拟化的生物特征隔离保护，锁定只读",
		Category: "security", Editable: false, Order: 450,
	},
	"SecureRollbackPrevention": {
		Label: "BIOS 防降级保护", Description: "防止刷入存在漏洞的旧版 BIOS，锁定只读",
		Category: "security", Editable: false, Order: 460,
	},
	"USBPort": {
		Label: "所有 USB 端口", Description: "高危项（误关将导致外接键鼠失效），锁定只读",
		Category: "security", Editable: false, Order: 470,
	},
}

// BiosSettingItem 描述单条 Lenovo BIOS WMI 设置项。
type BiosSettingItem struct {
	Name          string `json:"name"`
	Value         string `json:"value"`
	Label         string `json:"label"`
	Description   string `json:"description"`
	Category      string `json:"category"`
	Editable      bool   `json:"editable"`
	Enabled       bool   `json:"enabled"`
	OnValue       string `json:"onValue,omitempty"`
	OffValue      string `json:"offValue,omitempty"`
	PendingReboot bool   `json:"pendingReboot,omitempty"`
}

func isBiosValueEnabled(val string) bool {
	v := strings.ToLower(strings.TrimSpace(val))
	if v == "" || v == "disable" || v == "disabled" || v == "off" || v == "false" || v == "0" || v == "none" {
		return false
	}
	return true
}

func parseBiosSettingLine(line string) (BiosSettingItem, bool) {
	line = strings.TrimSpace(line)
	if line == "" {
		return BiosSettingItem{}, false
	}
	idx := strings.IndexByte(line, ',')
	if idx <= 0 {
		return BiosSettingItem{}, false
	}
	name := strings.TrimSpace(line[:idx])
	val := strings.TrimSpace(line[idx+1:])
	if name == "" {
		return BiosSettingItem{}, false
	}
	// 部分机型末尾可能附带可选值注释或分号，保留首段主值
	if semi := strings.IndexByte(val, ';'); semi >= 0 {
		val = strings.TrimSpace(val[:semi])
	}
	item := BiosSettingItem{
		Name:     name,
		Value:    val,
		Label:    name,
		Category: "other",
		Editable: false,
		Enabled:  isBiosValueEnabled(val),
	}
	if meta, ok := knownBiosMeta[name]; ok {
		item.Label = meta.Label
		item.Description = meta.Description
		item.Category = meta.Category
		item.Editable = meta.Editable
		item.OnValue = meta.OnValue
		item.OffValue = meta.OffValue
	}
	return item, true
}

// ListBiosSettings 读取全部有效 Lenovo_BiosSetting 配置项（优先免管理员直读）。
func ListBiosSettings() ([]BiosSettingItem, error) {
	return runCOMThread(func() ([]BiosSettingItem, error) {
		services, err := connectRootWMI()
		if err != nil {
			return nil, err
		}
		defer comRelease(services)

		lang := allocBSTR("WQL")
		defer freeBSTR(lang)
		query := allocBSTR("SELECT CurrentSetting FROM Lenovo_BiosSetting")
		defer freeBSTR(query)

		var enumerator *comObject
		// IWbemServices::ExecQuery (vtable slot 20)
		hr, _, _ := syscall.SyscallN(
			services.vtbl.methods[20],
			uintptr(unsafe.Pointer(services)),
			lang,
			query,
			wbemFlagForwardOnly|wbemFlagReturnImmed,
			0,
			uintptr(unsafe.Pointer(&enumerator)),
		)
		if int32(hr) < 0 || enumerator == nil {
			if uint32(hr) == wbemEAccessDenied {
				return nil, ErrNeedAdminPrivilege
			}
			return nil, fmt.Errorf("查询 Lenovo_BiosSetting 失败 (hr=0x%08X)", uint32(hr))
		}
		defer comRelease(enumerator)
		setWMIProxyBlanket(enumerator)

		propName, _ := syscall.UTF16PtrFromString("CurrentSetting")

		var items []BiosSettingItem
		for {
			var obj *comObject
			var returned uint32
			// IEnumWbemClassObject::Next (vtable slot 4)
			hrNext, _, _ := syscall.SyscallN(
				enumerator.vtbl.methods[4],
				uintptr(unsafe.Pointer(enumerator)),
				wbemInfinite,
				1,
				uintptr(unsafe.Pointer(&obj)),
				uintptr(unsafe.Pointer(&returned)),
			)
			if uint32(hrNext) == wbemEAccessDenied {
				return nil, ErrNeedAdminPrivilege
			}
			if int32(hrNext) < 0 || returned == 0 || obj == nil {
				break
			}
			var val oleVariantOut
			// IWbemClassObject::Get (vtable slot 4)
			hrGet, _, _ := syscall.SyscallN(
				obj.vtbl.methods[4],
				uintptr(unsafe.Pointer(obj)),
				uintptr(unsafe.Pointer(propName)),
				0,
				uintptr(unsafe.Pointer(&val)),
				0,
				0,
			)
			if int32(hrGet) >= 0 {
				if item, ok := parseBiosSettingLine(variantToString(&val)); ok {
					items = append(items, item)
				}
				procVariantClear.Call(uintptr(unsafe.Pointer(&val)))
			}
			comRelease(obj)
		}

		sort.SliceStable(items, func(i, j int) bool {
			oi, oki := 900, false
			oj, okj := 900, false
			if m, ok := knownBiosMeta[items[i].Name]; ok {
				oi, oki = m.Order, true
			}
			if m, ok := knownBiosMeta[items[j].Name]; ok {
				oj, okj = m.Order, true
			}
			if oi != oj {
				return oi < oj
			}
			if oki != okj {
				return oki
			}
			return items[i].Name < items[j].Name
		})
		return items, nil
	})
}

func execWMIStringMethod(services *comObject, className, methodName, paramName, paramValue string) (string, error) {
	return execWMIStringMethodOut(services, className, methodName, paramName, paramValue, "return")
}

func execWMIStringMethodOut(services *comObject, className, methodName, paramName, paramValue, outPropName string) (string, error) {
	// 1. 先找到实例路径（如 ACPI\PNP0C14\...）
	lang := allocBSTR("WQL")
	defer freeBSTR(lang)
	q := allocBSTR("SELECT __PATH FROM " + className)
	defer freeBSTR(q)

	var enumerator *comObject
	hr, _, _ := syscall.SyscallN(
		services.vtbl.methods[20],
		uintptr(unsafe.Pointer(services)),
		lang,
		q,
		wbemFlagForwardOnly|wbemFlagReturnImmed,
		0,
		uintptr(unsafe.Pointer(&enumerator)),
	)
	if int32(hr) < 0 || enumerator == nil {
		if uint32(hr) == wbemEAccessDenied {
			return "", ErrNeedAdminPrivilege
		}
		return "", fmt.Errorf("枚举 %s 实例失败 (hr=0x%08X)", className, uint32(hr))
	}
	defer comRelease(enumerator)
	setWMIProxyBlanket(enumerator)

	var instObj *comObject
	var returned uint32
	hr, _, _ = syscall.SyscallN(
		enumerator.vtbl.methods[4],
		uintptr(unsafe.Pointer(enumerator)),
		wbemInfinite,
		1,
		uintptr(unsafe.Pointer(&instObj)),
		uintptr(unsafe.Pointer(&returned)),
	)
	if uint32(hr) == wbemEAccessDenied {
		return "", ErrNeedAdminPrivilege
	}
	if int32(hr) < 0 || returned == 0 || instObj == nil {
		return "", fmt.Errorf("未找到 %s 活动实例 (hr=0x%08X)", className, uint32(hr))
	}
	defer comRelease(instObj)

	pathProp, _ := syscall.UTF16PtrFromString("__PATH")
	var pathVar oleVariantOut
	hr, _, _ = syscall.SyscallN(instObj.vtbl.methods[4], uintptr(unsafe.Pointer(instObj)), uintptr(unsafe.Pointer(pathProp)), 0, uintptr(unsafe.Pointer(&pathVar)), 0, 0)
	if int32(hr) < 0 {
		return "", fmt.Errorf("读取 %s 实例路径失败 (hr=0x%08X)", className, uint32(hr))
	}
	instPath := variantToString(&pathVar)
	procVariantClear.Call(uintptr(unsafe.Pointer(&pathVar)))
	if instPath == "" {
		return "", fmt.Errorf("%s 实例路径为空", className)
	}

	// 2. 获取类定义及方法入参模板
	clsBSTR := allocBSTR(className)
	defer freeBSTR(clsBSTR)
	var clsDef *comObject
	// IWbemServices::GetObject (vtable slot 6)
	hr, _, _ = syscall.SyscallN(services.vtbl.methods[6], uintptr(unsafe.Pointer(services)), clsBSTR, 0, 0, uintptr(unsafe.Pointer(&clsDef)), 0)
	if int32(hr) < 0 || clsDef == nil {
		return "", fmt.Errorf("获取类 %s 定义失败 (hr=0x%08X)", className, uint32(hr))
	}
	defer comRelease(clsDef)

	mNamePtr, _ := syscall.UTF16PtrFromString(methodName)
	var inParamsDef *comObject
	// IWbemClassObject::GetMethod (vtable slot 19)
	hr, _, _ = syscall.SyscallN(clsDef.vtbl.methods[19], uintptr(unsafe.Pointer(clsDef)), uintptr(unsafe.Pointer(mNamePtr)), 0, uintptr(unsafe.Pointer(&inParamsDef)), 0)
	if int32(hr) < 0 || inParamsDef == nil {
		return "", fmt.Errorf("获取方法 %s.%s 定义失败 (hr=0x%08X)", className, methodName, uint32(hr))
	}
	defer comRelease(inParamsDef)

	var inInst *comObject
	// IWbemClassObject::SpawnInstance (vtable slot 15)
	hr, _, _ = syscall.SyscallN(inParamsDef.vtbl.methods[15], uintptr(unsafe.Pointer(inParamsDef)), 0, uintptr(unsafe.Pointer(&inInst)))
	if int32(hr) < 0 || inInst == nil {
		return "", fmt.Errorf("实例化方法入参失败 (hr=0x%08X)", uint32(hr))
	}
	defer comRelease(inInst)

	pNamePtr, _ := syscall.UTF16PtrFromString(paramName)
	pValBSTR := allocBSTR(paramValue)
	defer freeBSTR(pValBSTR)
	inVar := oleVariant{VT: vtBSTR, Val: pValBSTR}
	// IWbemClassObject::Put (vtable slot 5)
	hr, _, _ = syscall.SyscallN(inInst.vtbl.methods[5], uintptr(unsafe.Pointer(inInst)), uintptr(unsafe.Pointer(pNamePtr)), 0, uintptr(unsafe.Pointer(&inVar)), 0)
	if int32(hr) < 0 {
		return "", fmt.Errorf("填充参数 %s 失败 (hr=0x%08X)", paramName, uint32(hr))
	}

	// 3. 执行方法
	instPathBSTR := allocBSTR(instPath)
	defer freeBSTR(instPathBSTR)
	mNameBSTR := allocBSTR(methodName)
	defer freeBSTR(mNameBSTR)
	var outParams *comObject
	// IWbemServices::ExecMethod (vtable slot 24)
	hr, _, _ = syscall.SyscallN(
		services.vtbl.methods[24],
		uintptr(unsafe.Pointer(services)),
		instPathBSTR,
		mNameBSTR,
		0,
		0,
		uintptr(unsafe.Pointer(inInst)),
		uintptr(unsafe.Pointer(&outParams)),
		0,
	)
	if uint32(hr) == wbemEAccessDenied {
		return "", ErrNeedAdminPrivilege
	}
	if int32(hr) < 0 {
		return "", fmt.Errorf("执行 %s.%s 失败 (hr=0x%08X)", className, methodName, uint32(hr))
	}
	if outParams == nil {
		return "", nil
	}
	defer comRelease(outParams)

	retProp, _ := syscall.UTF16PtrFromString(outPropName)
	var retVar oleVariantOut
	hr, _, _ = syscall.SyscallN(outParams.vtbl.methods[4], uintptr(unsafe.Pointer(outParams)), uintptr(unsafe.Pointer(retProp)), 0, uintptr(unsafe.Pointer(&retVar)), 0, 0)
	if int32(hr) < 0 {
		return "", nil
	}
	retStr := variantToString(&retVar)
	procVariantClear.Call(uintptr(unsafe.Pointer(&retVar)))
	return strings.TrimSpace(retStr), nil
}

type biosBackupRecord struct {
	Timestamp string            `json:"timestamp"`
	Changed   string            `json:"changed"`
	OldValue  string            `json:"oldValue"`
	NewValue  string            `json:"newValue"`
	Snapshot  map[string]string `json:"snapshot"`
}

func saveBiosBackup(items []BiosSettingItem, name, oldVal, newVal string) {
	appData := os.Getenv("APPDATA")
	if appData == "" {
		return
	}
	dir := filepath.Join(appData, "ThinkBookTools")
	_ = os.MkdirAll(dir, 0o755)
	snap := make(map[string]string, len(items))
	for _, it := range items {
		snap[it.Name] = it.Value
	}
	rec := biosBackupRecord{
		Timestamp: time.Now().Format(time.RFC3339),
		Changed:   name,
		OldValue:  oldVal,
		NewValue:  newVal,
		Snapshot:  snap,
	}
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(filepath.Join(dir, "bios-backup.json"), data, 0o644)
}

// ValidateBiosEdit 校验该 BIOS 项是否在安全可编辑白名单内并返回元数据。
func ValidateBiosEdit(name, value string) (BiosSettingMeta, error) {
	meta, ok := knownBiosMeta[name]
	if !ok || !meta.Editable {
		return BiosSettingMeta{}, fmt.Errorf("BIOS 项 %q 为只读安全项，不允许通过工具修改", name)
	}
	allowed := []string{meta.OnValue, meta.OffValue}
	if cache, ok := LoadBiosCapabilities(); ok {
		if capItem, exists := cache.Items[name]; exists {
			if capItem.OnValue != "" {
				allowed = append(allowed, capItem.OnValue)
			}
			if capItem.OffValue != "" {
				allowed = append(allowed, capItem.OffValue)
			}
		}
	}
	for _, v := range allowed {
		if v != "" && value == v {
			return meta, nil
		}
	}
	return meta, fmt.Errorf("BIOS 项 %q 仅允许设置为 %q 或 %q（收到 %q）", name, meta.OnValue, meta.OffValue, value)
}

func isBiosRetryableSyntaxError(retStr string) bool {
	s := strings.ToLower(strings.TrimSpace(retStr))
	return s == "not supported" || s == "invalid parameter"
}

// invokeSetBiosSetting 兼容 ThinkBook（要求末尾分号 "Item,Value;"）与 ThinkPad（"Item,Value"）两种格式。
func invokeSetBiosSetting(services *comObject, name, value string) (string, error) {
	ret, err := execWMIStringMethod(services, "Lenovo_SetBiosSetting", "SetBiosSetting", "parameter", name+","+value+";")
	if err != nil {
		return "", err
	}
	if ret == "" || strings.EqualFold(ret, "Success") {
		return ret, nil
	}
	if isBiosRetryableSyntaxError(ret) {
		ret2, err2 := execWMIStringMethod(services, "Lenovo_SetBiosSetting", "SetBiosSetting", "parameter", name+","+value)
		if err2 == nil && (ret2 == "" || strings.EqualFold(ret2, "Success")) {
			return ret2, nil
		}
	}
	return ret, nil
}

// invokeSaveBiosSettings 兼容空参数 "" 与分号参数 ";" 两种保存格式。
func invokeSaveBiosSettings(services *comObject) (string, error) {
	ret, err := execWMIStringMethod(services, "Lenovo_SaveBiosSettings", "SaveBiosSettings", "parameter", "")
	if err != nil {
		return "", err
	}
	if ret == "" || strings.EqualFold(ret, "Success") {
		return ret, nil
	}
	if isBiosRetryableSyntaxError(ret) {
		ret2, err2 := execWMIStringMethod(services, "Lenovo_SaveBiosSettings", "SaveBiosSettings", "parameter", ";")
		if err2 == nil && (ret2 == "" || strings.EqualFold(ret2, "Success")) {
			return ret2, nil
		}
	}
	return ret, nil
}

// IsCurrentProcessAdmin 检查当前进程是否具有管理员权限（用于决定 BIOS 写入直接执行还是 UAC 提权）。
func IsCurrentProcessAdmin() bool {
	return enableSystemEnvironmentPrivilege() == nil
}

func formatBiosWMIError(method, name, value, retStr string) error {
	label := name
	if m, ok := knownBiosMeta[name]; ok && m.Label != "" {
		label = m.Label
	}
	switch strings.ToLower(strings.TrimSpace(retStr)) {
	case "not supported":
		return fmt.Errorf("当前设备 BIOS 固件不支持在系统内修改「%s」（固件返回 Not Supported），如需调整请开机按 F2 进入 BIOS 设置", label)
	case "invalid parameter":
		return fmt.Errorf("BIOS 固件拒绝了该设置值（%s=%s，固件返回 Invalid Parameter）", name, value)
	case "access denied":
		return fmt.Errorf("BIOS 已设置管理员密码或写保护，无法通过系统修改（固件返回 Access Denied）")
	case "system busy":
		return fmt.Errorf("当前已有挂起的 BIOS 修改尚未生效，请先重启电脑后再调整其他 BIOS 设置（固件返回 System Busy）")
	default:
		if name != "" {
			return fmt.Errorf("%s(%s=%s) 返回: %s", method, name, value, retStr)
		}
		return fmt.Errorf("%s 返回: %s", method, retStr)
	}
}

// SetBiosSetting 修改并保存单条白名单 BIOS 设置项（需管理员权限，写前自动备份，写后回读并记录待重启状态）。
func SetBiosSetting(name, value string) (BiosSettingItem, error) {
	if _, err := ValidateBiosEdit(name, value); err != nil {
		return BiosSettingItem{}, err
	}

	beforeItems, beforeErr := ListBiosSettings()
	oldVal := ""
	if beforeErr == nil {
		for _, it := range beforeItems {
			if it.Name == name {
				oldVal = it.Value
				break
			}
		}
		saveBiosBackup(beforeItems, name, oldVal, value)
	}

	_, err := runCOMThread(func() (struct{}, error) {
		services, err := connectRootWMI()
		if err != nil {
			return struct{}{}, err
		}
		defer comRelease(services)

		ret1, err := invokeSetBiosSetting(services, name, value)
		if err != nil {
			return struct{}{}, err
		}
		if ret1 != "" && !strings.EqualFold(ret1, "Success") {
			return struct{}{}, formatBiosWMIError("SetBiosSetting", name, value, ret1)
		}

		ret2, err := invokeSaveBiosSettings(services)
		if err != nil {
			_, _ = execWMIStringMethod(services, "Lenovo_DiscardBiosSettings", "DiscardBiosSettings", "parameter", "")
			return struct{}{}, err
		}
		if ret2 != "" && !strings.EqualFold(ret2, "Success") {
			_, _ = execWMIStringMethod(services, "Lenovo_DiscardBiosSettings", "DiscardBiosSettings", "parameter", "")
			return struct{}{}, formatBiosWMIError("SaveBiosSettings", name, value, ret2)
		}
		return struct{}{}, nil
	})
	if err != nil {
		return BiosSettingItem{}, err
	}

	// Lenovo/ThinkBook 固件在重启前，Lenovo_BiosSetting 往往仍返回开机时的旧值；
	// 必须以本次已成功 SaveBiosSettings 提交的目标值 value 为准记录待重启变更，避免被回读旧值覆盖。
	recordBiosPendingChange(name, oldVal, value)

	// 刷新原始缓存快照，并返回叠加待重启状态后的目标项
	if afterItems, afterErr := ListBiosSettings(); afterErr == nil {
		SaveBiosCache(afterItems)
		overlaid, _ := ApplyBiosPendingOverlay(afterItems)
		for _, it := range overlaid {
			if it.Name == name {
				return it, nil
			}
		}
	}
	item, _ := parseBiosSettingLine(name + "," + value)
	overlaid, _ := ApplyBiosPendingOverlay([]BiosSettingItem{item})
	if len(overlaid) > 0 {
		return overlaid[0], nil
	}
	return item, nil
}

var procBiosGetTickCount64 = modKernel32.NewProc("GetTickCount64")

type biosPendingEntry struct {
	Baseline string `json:"baseline"`
	Target   string `json:"target"`
}

type biosPendingState struct {
	BootUnix  int64                       `json:"bootUnix"`
	UptimeSec uint64                      `json:"uptimeSec"`
	Changes   map[string]biosPendingEntry `json:"changes"`
}

func currentBootSession() (bootUnix int64, uptimeSec uint64) {
	r, _, _ := procBiosGetTickCount64.Call()
	uptimeSec = uint64(r) / 1000
	bootUnix = time.Now().Unix() - int64(uptimeSec)
	return bootUnix, uptimeSec
}

func biosPendingPath() string {
	appData := os.Getenv("APPDATA")
	if appData == "" {
		return ""
	}
	return filepath.Join(appData, "ThinkBookTools", "bios-pending.json")
}

func isSameBootSession(saved biosPendingState, curBootUnix int64, curUptimeSec uint64) bool {
	if saved.UptimeSec > 0 && curUptimeSec < saved.UptimeSec {
		return false
	}
	diff := curBootUnix - saved.BootUnix
	if diff < 0 {
		diff = -diff
	}
	return diff <= 60
}

func loadBiosPendingChanges() map[string]biosPendingEntry {
	p := biosPendingPath()
	if p == "" {
		return nil
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	var st biosPendingState
	if err := json.Unmarshal(data, &st); err != nil {
		return nil
	}
	curBoot, curUp := currentBootSession()
	if !isSameBootSession(st, curBoot, curUp) {
		_ = os.Remove(p)
		return nil
	}
	return st.Changes
}

func saveBiosPendingChanges(m map[string]biosPendingEntry) {
	p := biosPendingPath()
	if p == "" {
		return
	}
	if len(m) == 0 {
		_ = os.Remove(p)
		return
	}
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	bootUnix, uptimeSec := currentBootSession()
	data, err := json.MarshalIndent(biosPendingState{
		BootUnix:  bootUnix,
		UptimeSec: uptimeSec,
		Changes:   m,
	}, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(p, data, 0o644)
}

func recordBiosPendingChange(name, oldVal, targetVal string) {
	name = strings.TrimSpace(name)
	targetVal = strings.TrimSpace(targetVal)
	oldVal = strings.TrimSpace(oldVal)
	if name == "" || targetVal == "" {
		return
	}
	m := loadBiosPendingChanges()
	if m == nil {
		m = map[string]biosPendingEntry{}
	}
	entry, exists := m[name]
	if !exists {
		if oldVal != "" && strings.EqualFold(oldVal, targetVal) {
			return
		}
		m[name] = biosPendingEntry{
			Baseline: oldVal,
			Target:   targetVal,
		}
	} else if entry.Baseline != "" && strings.EqualFold(entry.Baseline, targetVal) {
		delete(m, name)
	} else {
		entry.Target = targetVal
		m[name] = entry
	}
	saveBiosPendingChanges(m)
}

// ApplyBiosPendingOverlay 将本次开机周期内已提交但需重启生效的 BIOS 目标值叠加到展示列表，
// 并返回按界面顺序排序的待生效项友好名称列表。系统重启后该记录会自动失效并清除。
func ApplyBiosPendingOverlay(items []BiosSettingItem) ([]BiosSettingItem, []string) {
	out := make([]BiosSettingItem, len(items))
	copy(out, items)

	changes := loadBiosPendingChanges()
	if len(changes) == 0 {
		return out, nil
	}

	activeNames := make([]string, 0, len(changes))
	activeMap := make(map[string]biosPendingEntry, len(changes))
	for name, entry := range changes {
		if entry.Target == "" {
			continue
		}
		if entry.Baseline != "" && strings.EqualFold(entry.Target, entry.Baseline) {
			continue
		}
		activeMap[name] = entry
		activeNames = append(activeNames, name)
	}
	if len(activeNames) == 0 {
		return out, nil
	}

	for i := range out {
		if entry, ok := activeMap[out[i].Name]; ok {
			out[i].Value = entry.Target
			out[i].Enabled = isBiosValueEnabled(entry.Target)
			out[i].PendingReboot = true
		}
	}

	sort.Slice(activeNames, func(i, j int) bool {
		oi, oj := 900, 900
		if m, ok := knownBiosMeta[activeNames[i]]; ok {
			oi = m.Order
		}
		if m, ok := knownBiosMeta[activeNames[j]]; ok {
			oj = m.Order
		}
		if oi != oj {
			return oi < oj
		}
		return activeNames[i] < activeNames[j]
	})
	labels := make([]string, 0, len(activeNames))
	for _, name := range activeNames {
		if m, ok := knownBiosMeta[name]; ok && m.Label != "" {
			labels = append(labels, m.Label)
		} else {
			labels = append(labels, name)
		}
	}
	return out, labels
}

// PendingBiosRebootChanges 返回本次开机周期内已修改且尚未重启生效的 BIOS 项友好名称列表。
// 若用户将所有改过的项恢复回修改前的值，或系统已重启，返回空切片。
func PendingBiosRebootChanges(currentItems []BiosSettingItem) []string {
	_, labels := ApplyBiosPendingOverlay(currentItems)
	return labels
}

// BiosCacheSnapshot 保存最近一次提权读取的 BIOS 设置快照，供非管理员主界面展示。
type BiosCacheSnapshot struct {
	Timestamp string            `json:"timestamp"`
	Items     []BiosSettingItem `json:"items"`
}

func biosCachePath() string {
	appData := os.Getenv("APPDATA")
	if appData == "" {
		return ""
	}
	return filepath.Join(appData, "ThinkBookTools", "bios-cache.json")
}

func biosItemsEqual(a, b []BiosSettingItem) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Name != b[i].Name || a[i].Value != b[i].Value || a[i].Editable != b[i].Editable || a[i].Enabled != b[i].Enabled {
			return false
		}
	}
	return true
}

// SaveBiosCache 将最新读取到的 BIOS 列表强制写入本地快照缓存并刷新时间戳（用于显式刷新/探测/写入）。
func SaveBiosCache(items []BiosSettingItem) string {
	return saveBiosCache(items, true)
}

// SaveBiosCacheIfChanged 仅当本地缓存不存在或内容发生变化时才落盘，避免定时刷新产生无谓 SSD 写入。
func SaveBiosCacheIfChanged(items []BiosSettingItem) string {
	return saveBiosCache(items, false)
}

func saveBiosCache(items []BiosSettingItem, force bool) string {
	if len(items) == 0 {
		return ""
	}
	if !force {
		if prev, err := LoadBiosCache(); err == nil && prev.Timestamp != "" && biosItemsEqual(prev.Items, items) {
			return prev.Timestamp
		}
	}
	ts := time.Now().Format("2006-01-02 15:04:05")
	p := biosCachePath()
	if p == "" {
		return ts
	}
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	snap := BiosCacheSnapshot{
		Timestamp: ts,
		Items:     items,
	}
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return ts
	}
	_ = os.WriteFile(p, data, 0o644)
	return ts
}

// LoadBiosCache 读取本地缓存的 BIOS 设置快照。
func LoadBiosCache() (BiosCacheSnapshot, error) {
	p := biosCachePath()
	if p == "" {
		return BiosCacheSnapshot{}, os.ErrNotExist
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return BiosCacheSnapshot{}, err
	}
	var snap BiosCacheSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return BiosCacheSnapshot{}, err
	}
	return snap, nil
}

// BiosItemCapability 记录单项 BIOS 固件可写性探测结果与精确候选值。
type BiosItemCapability struct {
	Writable   bool     `json:"writable"`
	Selections []string `json:"selections,omitempty"`
	OnValue    string   `json:"onValue,omitempty"`
	OffValue   string   `json:"offValue,omitempty"`
	Reason     string   `json:"reason,omitempty"`
}

// BiosCapabilityCache 按当前 BIOS 版本缓存可写性探测结果，升级 BIOS 后自动失效重测。
type BiosCapabilityCache struct {
	BiosVersion string                        `json:"biosVersion"`
	ProbedAt    string                        `json:"probedAt"`
	Items       map[string]BiosItemCapability `json:"items"`
}

// BiosCapabilityApplySummary 汇总叠加探测缓存后的元数据。
type BiosCapabilityApplySummary struct {
	Probed            bool
	ProbedAt          string
	BiosVersion       string
	HiddenUnsupported int
}

// CurrentBiosVersion 免管理员读取当前主板 BIOS 版本号（如 SWCN24WW），用于绑定能力缓存生命周期。
func CurrentBiosVersion() string {
	k, err := winreg.Open(winreg.LocalMachine, `HARDWARE\DESCRIPTION\System\BIOS`, false)
	if err != nil {
		return ""
	}
	defer k.Close()
	if v, ok := k.GetStringValue("BIOSVersion"); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	if v, ok := k.GetStringValue("BIOSReleaseDate"); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return ""
}

func biosCapabilitiesPath() string {
	appData := os.Getenv("APPDATA")
	if appData == "" {
		return ""
	}
	return filepath.Join(appData, "ThinkBookTools", "bios-capabilities.json")
}

func normalizeBiosToken(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, " ", "")
	s = strings.ReplaceAll(s, "_", "")
	s = strings.ReplaceAll(s, "-", "")
	return s
}

func parseBiosSelections(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	seen := make(map[string]bool, len(parts))
	for _, p := range parts {
		v := strings.TrimSpace(p)
		if v == "" || strings.EqualFold(v, "Not found") || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

// resolveBiosOnOffValues 根据固件返回的真实 Selections 精确匹配开启/关闭值（例如 ACOnly -> "AC Only"）。
func resolveBiosOnOffValues(meta BiosSettingMeta, selections []string) (onVal, offVal string) {
	onVal = meta.OnValue
	offVal = meta.OffValue
	if len(selections) == 0 {
		return onVal, offVal
	}
	wantOn := normalizeBiosToken(meta.OnValue)
	wantOff := normalizeBiosToken(meta.OffValue)

	matchedOn := false
	matchedOff := false
	for _, s := range selections {
		ns := normalizeBiosToken(s)
		if !matchedOn && ns == wantOn {
			onVal = s
			matchedOn = true
		}
		if !matchedOff && ns == wantOff {
			offVal = s
			matchedOff = true
		}
	}
	if !matchedOff {
		for _, s := range selections {
			if !isBiosValueEnabled(s) {
				offVal = s
				matchedOff = true
				break
			}
		}
	}
	if !matchedOn {
		for _, s := range selections {
			if isBiosValueEnabled(s) {
				onVal = s
				matchedOn = true
				break
			}
		}
	}
	return onVal, offVal
}

// SaveBiosCapabilities 将探测结果持久化到 %APPDATA%\ThinkBookTools\bios-capabilities.json。
func SaveBiosCapabilities(cache BiosCapabilityCache) error {
	p := biosCapabilitiesPath()
	if p == "" {
		return nil
	}
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	data, err := json.MarshalIndent(cache, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p, data, 0o644)
}

// LoadBiosCapabilities 读取与当前 BIOS 版本匹配的探测缓存。
func LoadBiosCapabilities() (BiosCapabilityCache, bool) {
	p := biosCapabilitiesPath()
	if p == "" {
		return BiosCapabilityCache{}, false
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return BiosCapabilityCache{}, false
	}
	var cache BiosCapabilityCache
	if err := json.Unmarshal(data, &cache); err != nil || len(cache.Items) == 0 {
		return BiosCapabilityCache{}, false
	}
	curVer := CurrentBiosVersion()
	if curVer != "" && cache.BiosVersion != "" && !strings.EqualFold(curVer, cache.BiosVersion) {
		return BiosCapabilityCache{}, false
	}
	return cache, true
}

// ApplyBiosCapabilities 将探测缓存应用到 BIOS 设置列表：固件不支持修改的项自动隐藏（Editable=false），
// 可修改项同步使用固件真实候选值（如 WakeOnLan 的 "AC Only"）。
func ApplyBiosCapabilities(items []BiosSettingItem) ([]BiosSettingItem, BiosCapabilityApplySummary) {
	out := make([]BiosSettingItem, len(items))
	copy(out, items)
	summary := BiosCapabilityApplySummary{
		BiosVersion: CurrentBiosVersion(),
	}
	cache, ok := LoadBiosCapabilities()
	if !ok {
		return out, summary
	}
	summary.Probed = true
	summary.ProbedAt = cache.ProbedAt
	if summary.BiosVersion == "" {
		summary.BiosVersion = cache.BiosVersion
	}
	for i := range out {
		capItem, exists := cache.Items[out[i].Name]
		if !exists {
			continue
		}
		if !capItem.Writable {
			if out[i].Editable {
				summary.HiddenUnsupported++
			}
			out[i].Editable = false
			continue
		}
		if capItem.OnValue != "" {
			out[i].OnValue = capItem.OnValue
		}
		if capItem.OffValue != "" {
			out[i].OffValue = capItem.OffValue
		}
	}
	return out, summary
}

// ProbeBiosCapabilities 管理员权限下安全探测全部白名单项是否支持通过 WMI 修改。
// 全程仅调用 GetBiosSelections + SetBiosSetting + DiscardBiosSettings，绝不调用 SaveBiosSettings，
// 不会改动任何实际 BIOS 配置或触发重启。
func ProbeBiosCapabilities() (BiosCapabilityCache, error) {
	items, err := ListBiosSettings()
	if err != nil {
		return BiosCapabilityCache{}, err
	}
	SaveBiosCache(items)

	cache := BiosCapabilityCache{
		BiosVersion: CurrentBiosVersion(),
		ProbedAt:    time.Now().Format("2006-01-02 15:04:05"),
		Items:       make(map[string]BiosItemCapability),
	}

	_, err = runCOMThread(func() (struct{}, error) {
		services, err := connectRootWMI()
		if err != nil {
			return struct{}{}, err
		}
		defer comRelease(services)

		for _, it := range items {
			if !it.Editable {
				continue
			}
			meta := knownBiosMeta[it.Name]

			rawSel, selErr := execWMIStringMethodOut(services, "Lenovo_GetBiosSelections", "GetBiosSelections", "Item", it.Name, "Selections")
			if errors.Is(selErr, ErrNeedAdminPrivilege) {
				return struct{}{}, ErrNeedAdminPrivilege
			}
			selections := parseBiosSelections(rawSel)
			onVal, offVal := resolveBiosOnOffValues(meta, selections)

			tryVal := onVal
			if it.Enabled {
				tryVal = offVal
			}
			if tryVal == "" || strings.EqualFold(tryVal, it.Value) {
				for _, s := range selections {
					if !strings.EqualFold(s, it.Value) {
						tryVal = s
						break
					}
				}
			}

			ret, setErr := invokeSetBiosSetting(services, it.Name, tryVal)
			if errors.Is(setErr, ErrNeedAdminPrivilege) {
				return struct{}{}, ErrNeedAdminPrivilege
			}
			// 立即撤销缓冲区，确保不污染后续真实写入
			_, _ = execWMIStringMethod(services, "Lenovo_DiscardBiosSettings", "DiscardBiosSettings", "parameter", "")

			writable := setErr == nil && (ret == "" || strings.EqualFold(ret, "Success"))
			reason := ret
			if setErr != nil {
				reason = setErr.Error()
			}
			cache.Items[it.Name] = BiosItemCapability{
				Writable:   writable,
				Selections: selections,
				OnValue:    onVal,
				OffValue:   offVal,
				Reason:     reason,
			}
		}
		return struct{}{}, nil
	})
	if err != nil {
		return BiosCapabilityCache{}, err
	}
	_ = SaveBiosCapabilities(cache)
	return cache, nil
}

// LaunchElevatedBiosProbe 以 UAC 提权方式静默探测本机 BIOS 各设置项是否支持系统内修改并刷新界面。
func LaunchElevatedBiosProbe() error {
	exePath, err := os.Executable()
	if err != nil {
		return err
	}
	verb, _ := syscall.UTF16PtrFromString("runas")
	file, _ := syscall.UTF16PtrFromString(exePath)
	params, _ := syscall.UTF16PtrFromString("bios probe-silent")

	ret, _, callErr := procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(file)),
		uintptr(unsafe.Pointer(params)),
		0,
		0, // SW_HIDE
	)
	if ret <= 32 {
		if errors.Is(callErr, syscall.Errno(1223)) {
			return fmt.Errorf("已取消管理员提权授权")
		}
		return fmt.Errorf("请求管理员权限失败（code=%d）: %w", ret, callErr)
	}
	return nil
}

// LaunchElevatedBiosSnapshot 以 UAC 提权方式静默刷新本地 BIOS 状态快照并通知设置窗口。
func LaunchElevatedBiosSnapshot() error {
	exePath, err := os.Executable()
	if err != nil {
		return err
	}
	verb, _ := syscall.UTF16PtrFromString("runas")
	file, _ := syscall.UTF16PtrFromString(exePath)
	params, _ := syscall.UTF16PtrFromString("bios snapshot")

	ret, _, callErr := procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(file)),
		uintptr(unsafe.Pointer(params)),
		0,
		0, // SW_HIDE
	)
	if ret <= 32 {
		if errors.Is(callErr, syscall.Errno(1223)) {
			return fmt.Errorf("已取消管理员提权授权")
		}
		return fmt.Errorf("请求管理员权限失败（code=%d）: %w", ret, callErr)
	}
	return nil
}

// LaunchElevatedBiosDialog 以 UAC 提权方式静默执行单次 BIOS 修改并通过应用内 WinUI 弹窗反馈结果。
func LaunchElevatedBiosDialog(name, value string) error {
	if _, err := ValidateBiosEdit(name, value); err != nil {
		return err
	}
	exePath, err := os.Executable()
	if err != nil {
		return err
	}
	verb, _ := syscall.UTF16PtrFromString("runas")
	file, _ := syscall.UTF16PtrFromString(exePath)
	params, _ := syscall.UTF16PtrFromString(fmt.Sprintf(`bios set-gui "%s" "%s"`, name, value))

	ret, _, callErr := procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(file)),
		uintptr(unsafe.Pointer(params)),
		0,
		0, // SW_HIDE
	)
	if ret <= 32 {
		if errors.Is(callErr, syscall.Errno(1223)) {
			return fmt.Errorf("已取消管理员提权授权")
		}
		return fmt.Errorf("请求管理员权限失败（code=%d）: %w", ret, callErr)
	}
	return nil
}
