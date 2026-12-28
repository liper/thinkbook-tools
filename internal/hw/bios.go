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
		Label: "F1–F12 作为默认主功能", Description: "开机默认 F1–F12 直接生效（与 HotkeyMode 互补）",
		Category: "keyboard", Editable: true, OnValue: "Enable", OffValue: "Disable", Order: 30,
	},
	"HotkeyMode": {
		Label: "顶行热键优先模式", Description: "开机默认顶行按键直接作为亮度/音量快捷键",
		Category: "keyboard", Editable: true, OnValue: "Enable", OffValue: "Disable", Order: 40,
	},

	// 电源与唤醒
	"PowerOnWithACAttach": {
		Label: "通电自动开机", Description: "接入电源适配器或扩展坞供电时自动开机（适合合盖外接显示器）",
		Category: "power", Editable: true, OnValue: "Enable", OffValue: "Disable", Order: 100,
	},
	"WakeOnLan": {
		Label: "有线网卡网络唤醒（WOL）", Description: "允许通过有线局域网魔术包远程唤醒电脑",
		Category: "power", Editable: true, OnValue: "ACOnly", OffValue: "Disabled", Order: 110,
	},
	"WakeOnLanFromDock": {
		Label: "扩展坞网络唤醒", Description: "允许通过扩展坞网口远程唤醒电脑",
		Category: "power", Editable: true, OnValue: "Enable", OffValue: "Disable", Order: 120,
	},
	"FlipToStart": {
		Label: "开盖自动开机（BIOS 项）", Description: "与主页「开盖开机」联动，建议优先使用主页开关",
		Category: "power", Editable: false, Order: 130,
	},
	"AlwaysOnUSB": {
		Label: "关机 USB 供电（BIOS 项）", Description: "与主页「关机 USB 供电」联动，建议优先使用主页免提权开关",
		Category: "power", Editable: false, Order: 140,
	},

	// 硬件隐私开关（固件级物理屏蔽）
	"IntegratedCamera": {
		Label: "内置摄像头（固件级）", Description: "关闭后从固件层彻底断电屏蔽内置摄像头，重启生效",
		Category: "privacy", Editable: true, OnValue: "Enable", OffValue: "Disable", Order: 200,
	},
	"Microphone": {
		Label: "内置麦克风（固件级）", Description: "关闭后从固件层彻底屏蔽内置麦克风，重启生效",
		Category: "privacy", Editable: true, OnValue: "Enable", OffValue: "Disable", Order: 210,
	},
	"FingerprintReader": {
		Label: "指纹识别器", Description: "固件层开关电源键指纹识别模块，重启生效",
		Category: "privacy", Editable: true, OnValue: "Enable", OffValue: "Disable", Order: 220,
	},

	// 端口与无线模块
	"Bluetooth": {
		Label: "蓝牙模块", Description: "固件层开关内置蓝牙控制器",
		Category: "ports", Editable: true, OnValue: "Enable", OffValue: "Disable", Order: 300,
	},
	"WirelessLAN": {
		Label: "无线网卡（Wi-Fi）", Description: "固件层开关内置 Wi-Fi 无线网卡",
		Category: "ports", Editable: true, OnValue: "Enable", OffValue: "Disable", Order: 310,
	},
	"EthernetLAN": {
		Label: "有线网卡（RJ45）", Description: "固件层开关板载有线以太网口",
		Category: "ports", Editable: true, OnValue: "Enable", OffValue: "Disable", Order: 320,
	},
	"MemoryCardSlot": {
		Label: "SD 读卡器插槽", Description: "固件层开关内置读卡器",
		Category: "ports", Editable: true, OnValue: "Enable", OffValue: "Disable", Order: 330,
	},
	"Thunderbolt(TM)": {
		Label: "雷电 / USB4 接口支持", Description: "固件层开关雷电协议支持（常规 USB-C 仍保留）",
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
	Name        string `json:"name"`
	Value       string `json:"value"`
	Label       string `json:"label"`
	Description string `json:"description"`
	Category    string `json:"category"`
	Editable    bool   `json:"editable"`
	Enabled     bool   `json:"enabled"`
	OnValue     string `json:"onValue,omitempty"`
	OffValue    string `json:"offValue,omitempty"`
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

	retProp, _ := syscall.UTF16PtrFromString("return")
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
	if value != meta.OnValue && value != meta.OffValue {
		return meta, fmt.Errorf("BIOS 项 %q 仅允许设置为 %q 或 %q（收到 %q）", name, meta.OnValue, meta.OffValue, value)
	}
	return meta, nil
}

// IsCurrentProcessAdmin 检查当前进程是否具有管理员权限（用于决定 BIOS 写入直接执行还是 UAC 提权）。
func IsCurrentProcessAdmin() bool {
	return enableSystemEnvironmentPrivilege() == nil
}

// SetBiosSetting 修改并保存单条白名单 BIOS 设置项（需管理员权限，写前自动备份，写后回读校验）。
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

		ret1, err := execWMIStringMethod(services, "Lenovo_SetBiosSetting", "SetBiosSetting", "parameter", name+","+value)
		if err != nil {
			return struct{}{}, err
		}
		if ret1 != "" && !strings.EqualFold(ret1, "Success") {
			return struct{}{}, fmt.Errorf("SetBiosSetting(%s=%s) 返回: %s", name, value, ret1)
		}

		ret2, err := execWMIStringMethod(services, "Lenovo_SaveBiosSettings", "SaveBiosSettings", "parameter", "")
		if err != nil {
			_, _ = execWMIStringMethod(services, "Lenovo_DiscardBiosSettings", "DiscardBiosSettings", "parameter", "")
			return struct{}{}, err
		}
		if ret2 != "" && !strings.EqualFold(ret2, "Success") {
			_, _ = execWMIStringMethod(services, "Lenovo_DiscardBiosSettings", "DiscardBiosSettings", "parameter", "")
			return struct{}{}, fmt.Errorf("SaveBiosSettings 返回: %s", ret2)
		}
		return struct{}{}, nil
	})
	if err != nil {
		return BiosSettingItem{}, err
	}

	// 回读验证最新值
	afterItems, afterErr := ListBiosSettings()
	if afterErr == nil {
		SaveBiosCache(afterItems)
		for _, it := range afterItems {
			if it.Name == name {
				return it, nil
			}
		}
	}
	item, _ := parseBiosSettingLine(name + "," + value)
	return item, nil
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

// SaveBiosCache 将最新读取到的 BIOS 列表写入本地快照缓存。
func SaveBiosCache(items []BiosSettingItem) {
	p := biosCachePath()
	if p == "" || len(items) == 0 {
		return
	}
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	snap := BiosCacheSnapshot{
		Timestamp: time.Now().Format("2006-01-02 15:04:05"),
		Items:     items,
	}
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(p, data, 0o644)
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

// LaunchElevatedBiosDialog 以 UAC 提权方式拉起单次 BIOS 修改确认框（复用 Flip to Boot 模式）。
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
		swShowNormal,
	)
	if ret <= 32 {
		if errors.Is(callErr, syscall.Errno(1223)) {
			return fmt.Errorf("已取消管理员提权授权")
		}
		return fmt.Errorf("请求管理员权限失败（code=%d）: %w", ret, callErr)
	}
	return nil
}
