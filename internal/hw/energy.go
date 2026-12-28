//go:build windows

package hw

import (
	"encoding/binary"
	"fmt"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const (
	energyDrvPath = `\\.\EnergyDrv`

	ioctlEnergySettings          = 0x831020E8
	ioctlEnergyBatteryChargeMode = 0x831020F8
	ioctlEnergyBatteryCycles     = 0x83102120
	ioctlEnergySmartBatteryInfo  = 0x83102138
	ioctlEnergyChargePolicy      = 0x83102148
	ioctlEnergyNightCharge       = 0x83102150

	cmdGetBatteryMode  uint32 = 0xFF
	cmdConservationOn  uint32 = 0x03
	cmdConservationOff uint32 = 0x05
	cmdRapidChargeOn   uint32 = 0x07
	cmdRapidChargeOff  uint32 = 0x08

	cmdNightChargeGetState   uint32 = 0x00000011
	cmdNightChargeSetOff     uint32 = 0x00000012
	cmdNightChargeSetOn      uint32 = 0x80000012
	cmdNightChargeQueryCap   uint32 = 0x00000013
	cmdNightChargeGetEff     uint32 = 0x00000014
	cmdChargePolicyExclusive uint32 = 0x00000004
	nightChargeEffMagic      uint32 = 0xC3C3

	cmdHalsQuery        uint32 = 0x02
	cmdSalsUSBChargeOn  uint32 = 0x0A
	cmdSalsUSBChargeOff uint32 = 0x0B

	bitRapidChargeState     = 2
	bitConservationState    = 5
	bitRapidChargeSupported = 17

	bitHalsUSBChargeSupported = 6
	bitHalsUSBChargeEnabled   = 7

	// Windows 原生电池设备驱动 IOCTL
	ioctlBatteryQueryTag         = 0x00294040
	ioctlBatteryQueryInformation = 0x00294044
	ioctlBatteryQueryStatus      = 0x0029404C

	digcfPresent         = 0x00000002
	digcfDeviceInterface = 0x00000010
)

type ChargeMode int

const (
	ModeUnknown ChargeMode = iota
	ModeNormal
	ModeConservation
	ModeRapid
)

func (m ChargeMode) Label() string {
	switch m {
	case ModeConservation:
		return "养护模式"
	case ModeRapid:
		return "智能快充"
	case ModeNormal:
		return "常规模式"
	default:
		return "未知状态"
	}
}

func (m ChargeMode) Description() string {
	switch m {
	case ModeConservation:
		return "养护模式（限制充电上限，保护电池寿命）"
	case ModeRapid:
		return "智能快充（快速补电）"
	case ModeNormal:
		return "常规模式（正常充至 100%）"
	default:
		return "无法读取硬件充电模式"
	}
}

type BatteryModeInfo struct {
	Raw            uint32
	Mode           ChargeMode
	Conservation   bool
	RapidCharge    bool
	RapidSupported bool
}

type USBChargingInfo struct {
	Raw       uint32
	Supported bool
	Enabled   bool
}

// NightChargeInfo 描述夜间充电模式（过夜电池保护，IOCTL 0x83102150）状态。
type NightChargeInfo struct {
	Supported             bool
	Enabled               bool
	Effective             bool // 当前是否处于夜间缓充生效中
	ConservationExclusive bool // 硬件策略是否与养护模式互斥
	CapRaw                uint32
	StateRaw              uint32
	EffectiveRaw          uint32
}

type BatteryHealthInfo struct {
	DesignCapacityMWh      uint32
	FullChargedCapacityMWh uint32
	CurrentCapacityMWh     uint32
	HealthPercent          float64
	CycleCount             uint32
	HasCycleCount          bool
	VoltageMV              uint32
	RateMW                 int32
	HasRate                bool
	TempC                  float64
	HasTemp                bool
	Chemistry              string
	Manufacturer           string
	Serial                 string
	ManufactureDate        string
	FirstUseDate           string
}

type SystemPowerInfo struct {
	PluggedIn bool
	Percent   int // -1 表示未知
}

type guid struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

var guidDevClassBattery = guid{
	Data1: 0x72631e54,
	Data2: 0x78a4,
	Data3: 0x11d0,
	Data4: [8]byte{0xbc, 0xf7, 0x00, 0xaa, 0x00, 0xb7, 0xb3, 0x2a},
}

type spDeviceInterfaceData struct {
	CbSize             uint32
	InterfaceClassGuid guid
	Flags              uint32
	Reserved           uintptr
}

type batteryQueryInformation struct {
	BatteryTag       uint32
	InformationLevel uint32
	AtRate           uint32
}

type batteryInformation struct {
	Capabilities        uint32
	Technology          byte
	Reserved            [3]byte
	Chemistry           [4]byte
	DesignedCapacity    uint32
	FullChargedCapacity uint32
	DefaultAlert1       uint32
	DefaultAlert2       uint32
	CriticalBias        uint32
	CycleCount          uint32
}

type batteryWaitStatus struct {
	BatteryTag   uint32
	Timeout      uint32
	PowerState   uint32
	LowCapacity  uint32
	HighCapacity uint32
}

type batteryStatus struct {
	PowerState uint32
	Capacity   uint32
	Voltage    uint32
	Rate       int32
}

var (
	procGetSystemPowerStatus         = modKernel32.NewProc("GetSystemPowerStatus")
	procSetupDiGetClassDevsW         = modSetupAPI.NewProc("SetupDiGetClassDevsW")
	procSetupDiEnumDeviceInterfaces  = modSetupAPI.NewProc("SetupDiEnumDeviceInterfaces")
	procSetupDiGetDeviceIntfDetailW  = modSetupAPI.NewProc("SetupDiGetDeviceInterfaceDetailW")
	procSetupDiDestroyDeviceInfoList = modSetupAPI.NewProc("SetupDiDestroyDeviceInfoList")
)

// ACDCPowerSourceGUID 是 Windows 电源设置通知 GUID
// GUID_ACDC_POWER_SOURCE = {5D3E9A59-E9D5-4B00-A6BD-FF34FF516548}，
// 插拔电源时由 RegisterPowerSettingNotification 投递 WM_POWERSETTINGCHANGE。
var ACDCPowerSourceGUID = GUID{0x5d3e9a59, 0xe9d5, 0x4b00, [8]byte{0xa6, 0xbd, 0xff, 0x34, 0xff, 0x51, 0x65, 0x48}}

type systemPowerStatus struct {
	ACLineStatus        byte
	BatteryFlag         byte
	BatteryLifePercent  byte
	SystemStatusFlag    byte
	BatteryLifeTime     uint32
	BatteryFullLifeTime uint32
}

func openEnergyDrv() (syscall.Handle, error) {
	pathPtr, err := syscall.UTF16PtrFromString(energyDrvPath)
	if err != nil {
		return syscall.InvalidHandle, err
	}
	handle, err := syscall.CreateFile(
		pathPtr,
		syscall.GENERIC_READ|syscall.GENERIC_WRITE,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE,
		nil,
		syscall.OPEN_EXISTING,
		syscall.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return syscall.InvalidHandle, fmt.Errorf("打开 %s 失败（请确认已安装 Lenovo ACPI Virtual Power Controller 驱动）: %w", energyDrvPath, err)
	}
	return handle, nil
}

func sendEnergyIOCTL(ioctl uint32, cmd uint32) (uint32, error) {
	handle, err := openEnergyDrv()
	if err != nil {
		return 0, err
	}
	defer syscall.CloseHandle(handle)

	inBuf := cmd
	var outBuf [2]uint32
	var bytesReturned uint32

	err = syscall.DeviceIoControl(
		handle,
		ioctl,
		(*byte)(unsafe.Pointer(&inBuf)),
		uint32(unsafe.Sizeof(inBuf)),
		(*byte)(unsafe.Pointer(&outBuf[0])),
		uint32(unsafe.Sizeof(outBuf)),
		&bytesReturned,
		nil,
	)
	if err != nil {
		return 0, fmt.Errorf("DeviceIoControl(ioctl=0x%08X, cmd=0x%08X) 调用失败: %w", ioctl, cmd, err)
	}
	return outBuf[0], nil
}

func sendEnergyCmd(cmd uint32) (uint32, error) {
	return sendEnergyIOCTL(ioctlEnergyBatteryChargeMode, cmd)
}

func sendEnergyIoctlBytes(ioctl uint32, in []byte, outLen int) ([]byte, error) {
	handle, err := openEnergyDrv()
	if err != nil {
		return nil, err
	}
	defer syscall.CloseHandle(handle)

	var inPtr *byte
	var inSize uint32
	if len(in) > 0 {
		inPtr = &in[0]
		inSize = uint32(len(in))
	}

	out := make([]byte, outLen)
	var bytesReturned uint32
	err = syscall.DeviceIoControl(
		handle,
		ioctl,
		inPtr,
		inSize,
		&out[0],
		uint32(len(out)),
		&bytesReturned,
		nil,
	)
	if err != nil {
		return nil, fmt.Errorf("DeviceIoControl(0x%08X) 调用失败: %w", ioctl, err)
	}
	if int(bytesReturned) < len(out) {
		out = out[:bytesReturned]
	}
	return out, nil
}

func parseRawBatteryMode(raw uint32) BatteryModeInfo {
	info := BatteryModeInfo{
		Raw:            raw,
		Conservation:   (raw & (1 << bitConservationState)) != 0,
		RapidCharge:    (raw & (1 << bitRapidChargeState)) != 0,
		RapidSupported: (raw & (1 << bitRapidChargeSupported)) != 0,
	}

	switch {
	case info.Conservation:
		info.Mode = ModeConservation
	case info.RapidCharge:
		info.Mode = ModeRapid
	default:
		info.Mode = ModeNormal
	}
	return info
}

func GetBatteryMode() (BatteryModeInfo, error) {
	raw, err := sendEnergyCmd(cmdGetBatteryMode)
	if err != nil {
		return BatteryModeInfo{Mode: ModeUnknown}, err
	}
	return parseRawBatteryMode(raw), nil
}

func SetBatteryMode(target ChargeMode) (BatteryModeInfo, error) {
	cur, err := GetBatteryMode()
	if err != nil {
		return BatteryModeInfo{Mode: ModeUnknown}, err
	}

	var cmds []uint32
	switch target {
	case ModeConservation:
		if cur.RapidCharge {
			cmds = append(cmds, cmdRapidChargeOff)
		}
		if !cur.Conservation {
			cmds = append(cmds, cmdConservationOn)
		}
	case ModeRapid:
		if !cur.RapidSupported {
			return cur, fmt.Errorf("当前固件不支持智能快充")
		}
		if cur.Conservation {
			cmds = append(cmds, cmdConservationOff)
		}
		if !cur.RapidCharge {
			cmds = append(cmds, cmdRapidChargeOn)
		}
	case ModeNormal:
		if cur.Conservation {
			cmds = append(cmds, cmdConservationOff)
		}
		if cur.RapidCharge {
			cmds = append(cmds, cmdRapidChargeOff)
		}
	default:
		return cur, fmt.Errorf("不支持的目标模式")
	}

	for i, cmd := range cmds {
		if _, err := sendEnergyCmd(cmd); err != nil {
			return BatteryModeInfo{Mode: ModeUnknown}, err
		}
		if i+1 < len(cmds) {
			time.Sleep(80 * time.Millisecond)
		}
	}

	time.Sleep(100 * time.Millisecond)
	return GetBatteryMode()
}

func parseHalsUSBCharging(raw uint32) USBChargingInfo {
	return USBChargingInfo{
		Raw:       raw,
		Supported: (raw & (1 << bitHalsUSBChargeSupported)) != 0,
		Enabled:   (raw & (1 << bitHalsUSBChargeEnabled)) != 0,
	}
}

func GetUSBCharging() (USBChargingInfo, error) {
	raw, err := sendEnergyIOCTL(ioctlEnergySettings, cmdHalsQuery)
	if err != nil {
		return USBChargingInfo{}, err
	}
	return parseHalsUSBCharging(raw), nil
}

func SetUSBCharging(enable bool) (USBChargingInfo, error) {
	cur, err := GetUSBCharging()
	if err != nil {
		return USBChargingInfo{}, err
	}
	if !cur.Supported {
		return cur, fmt.Errorf("当前固件未声明支持关机 USB 供电（HALS=0x%08X）", cur.Raw)
	}
	cmd := cmdSalsUSBChargeOff
	if enable {
		cmd = cmdSalsUSBChargeOn
	}
	if _, err := sendEnergyIOCTL(ioctlEnergySettings, cmd); err != nil {
		return USBChargingInfo{}, err
	}
	time.Sleep(100 * time.Millisecond)
	return GetUSBCharging()
}

func parseNightChargeSupport(raw uint32) bool {
	return (raw&0x01) != 0 && ((raw>>4)&0x01) != 0
}

func parseNightChargeState(raw uint32) (enabled bool, ok bool) {
	if raw&0x01 == 0 {
		return false, false
	}
	return (raw & 0x10) != 0, true
}

func parseNightChargeEffective(raw uint32) bool {
	return (raw&0x01) != 0 && ((raw>>16)&0xFFFF) == nightChargeEffMagic && (raw&0x02) != 0
}

func parseConservationNightExclusive(raw uint32) bool {
	return (raw&0x01) != 0 && ((raw>>4)&0x01) != 0
}

// GetNightCharge 读取夜间充电模式（过夜电池保护）的支持位、开关与生效状态（免管理员权限）。
func GetNightCharge() (NightChargeInfo, error) {
	capRaw, err := sendEnergyIOCTL(ioctlEnergyNightCharge, cmdNightChargeQueryCap)
	if err != nil {
		return NightChargeInfo{}, err
	}
	info := NightChargeInfo{
		Supported: parseNightChargeSupport(capRaw),
		CapRaw:    capRaw,
	}
	if !info.Supported {
		return info, nil
	}

	stRaw, stErr := sendEnergyIOCTL(ioctlEnergyNightCharge, cmdNightChargeGetState)
	if stErr != nil {
		return info, stErr
	}
	info.StateRaw = stRaw
	if en, ok := parseNightChargeState(stRaw); ok {
		info.Enabled = en
	}

	if effRaw, effErr := sendEnergyIOCTL(ioctlEnergyNightCharge, cmdNightChargeGetEff); effErr == nil {
		info.EffectiveRaw = effRaw
		info.Effective = parseNightChargeEffective(effRaw)
	}
	if polRaw, polErr := sendEnergyIOCTL(ioctlEnergyChargePolicy, cmdChargePolicyExclusive); polErr == nil {
		info.ConservationExclusive = parseConservationNightExclusive(polRaw)
	}
	return info, nil
}

// SetNightCharge 切换夜间充电模式（免管理员权限），并轮询回读确认生效。
func SetNightCharge(enable bool) (NightChargeInfo, error) {
	cur, err := GetNightCharge()
	if err != nil {
		return NightChargeInfo{}, err
	}
	if !cur.Supported {
		return cur, fmt.Errorf("当前固件不支持夜间充电模式（Cap=0x%08X）", cur.CapRaw)
	}
	if cur.Enabled == enable {
		return cur, nil
	}

	// 若硬件声明与养护模式互斥且当前开启了养护模式，先关闭养护模式
	if enable && cur.ConservationExclusive {
		if bm, bmErr := GetBatteryMode(); bmErr == nil && bm.Conservation {
			_, _ = sendEnergyCmd(cmdConservationOff)
			time.Sleep(80 * time.Millisecond)
		}
	}

	cmd := cmdNightChargeSetOff
	if enable {
		cmd = cmdNightChargeSetOn
	}
	if _, err := sendEnergyIOCTL(ioctlEnergyNightCharge, cmd); err != nil {
		return cur, err
	}

	for i := 0; i < 10; i++ {
		time.Sleep(50 * time.Millisecond)
		next, readErr := GetNightCharge()
		if readErr == nil && next.Enabled == enable {
			return next, nil
		}
	}
	return GetNightCharge()
}

func decodeFatDate(v uint16) string {
	if v == 0 || v == 0xFFFF {
		return ""
	}
	year := int((v>>9)&0x7F) + 1980
	month := int((v >> 5) & 0x0F)
	day := int(v & 0x1F)
	if month < 1 || month > 12 || day < 1 || day > 31 || year < 2000 || year > 2099 {
		return ""
	}
	return fmt.Sprintf("%04d-%02d-%02d", year, month, day)
}

func parseCString(b []byte) string {
	for i, c := range b {
		if c == 0 {
			return strings.TrimSpace(string(b[:i]))
		}
	}
	return strings.TrimSpace(string(b))
}

func parseSmartBatteryGSBI(data []byte, info *BatteryHealthInfo) {
	if len(data) < 64 {
		return
	}
	// 偏移 0/2/4 为 10mWh 单位（设计容量 / 满充容量 / 当前容量），仅当原生未读到时兜底
	if info.DesignCapacityMWh == 0 {
		info.DesignCapacityMWh = uint32(binary.LittleEndian.Uint16(data[0:2])) * 10
	}
	if info.FullChargedCapacityMWh == 0 {
		info.FullChargedCapacityMWh = uint32(binary.LittleEndian.Uint16(data[2:4])) * 10
	}
	if info.CurrentCapacityMWh == 0 {
		info.CurrentCapacityMWh = uint32(binary.LittleEndian.Uint16(data[4:6])) * 10
	}
	if info.VoltageMV == 0 {
		info.VoltageMV = uint32(binary.LittleEndian.Uint16(data[10:12]))
	}

	// 偏移 14..15 为电池温度（单位 0.1K，例如 2996 => 26.45°C）
	rawTemp := binary.LittleEndian.Uint16(data[14:16])
	if rawTemp > 2200 && rawTemp < 3800 {
		info.TempC = float64(rawTemp)/10.0 - 273.15
		info.HasTemp = true
	}

	if d := decodeFatDate(binary.LittleEndian.Uint16(data[16:18])); d != "" {
		info.ManufactureDate = d
	}
	if d := decodeFatDate(binary.LittleEndian.Uint16(data[18:20])); d != "" {
		info.FirstUseDate = d
	}

	if info.Chemistry == "" {
		info.Chemistry = parseCString(data[22:40])
	}
	if m := parseCString(data[40:52]); m != "" {
		info.Manufacturer = m
	}
	if s := parseCString(data[52:64]); s != "" {
		info.Serial = s
	}
}

func queryNativeBatteryHealth(info *BatteryHealthInfo) error {
	g := guidDevClassBattery
	hDev, _, err := procSetupDiGetClassDevsW.Call(
		uintptr(unsafe.Pointer(&g)),
		0,
		0,
		digcfPresent|digcfDeviceInterface,
	)
	if hDev == uintptr(syscall.InvalidHandle) || hDev == 0 {
		return fmt.Errorf("枚举电池设备失败: %w", err)
	}
	defer procSetupDiDestroyDeviceInfoList.Call(hDev)

	var did spDeviceInterfaceData
	did.CbSize = uint32(unsafe.Sizeof(did))

	ok, _, err := procSetupDiEnumDeviceInterfaces.Call(
		hDev,
		0,
		uintptr(unsafe.Pointer(&g)),
		0,
		uintptr(unsafe.Pointer(&did)),
	)
	if ok == 0 {
		return fmt.Errorf("未找到系统电池接口: %w", err)
	}

	var reqSize uint32
	procSetupDiGetDeviceIntfDetailW.Call(
		hDev,
		uintptr(unsafe.Pointer(&did)),
		0,
		0,
		uintptr(unsafe.Pointer(&reqSize)),
		0,
	)
	if reqSize < 8 {
		return fmt.Errorf("获取电池设备路径长度失败")
	}

	detailBuf := make([]byte, reqSize)
	// SP_DEVICE_INTERFACE_DETAIL_DATA_W.cbSize 在 amd64 下为 8
	binary.LittleEndian.PutUint32(detailBuf[0:4], 8)
	ok, _, err = procSetupDiGetDeviceIntfDetailW.Call(
		hDev,
		uintptr(unsafe.Pointer(&did)),
		uintptr(unsafe.Pointer(&detailBuf[0])),
		uintptr(reqSize),
		uintptr(unsafe.Pointer(&reqSize)),
		0,
	)
	if ok == 0 {
		return fmt.Errorf("获取电池设备路径失败: %w", err)
	}

	pathUTF16 := (*uint16)(unsafe.Pointer(&detailBuf[4]))
	hb, err := syscall.CreateFile(
		pathUTF16,
		syscall.GENERIC_READ|syscall.GENERIC_WRITE,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE,
		nil,
		syscall.OPEN_EXISTING,
		syscall.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return fmt.Errorf("打开系统电池设备失败: %w", err)
	}
	defer syscall.CloseHandle(hb)

	var zero uint32
	var tag uint32
	var ret uint32
	if err := syscall.DeviceIoControl(
		hb,
		ioctlBatteryQueryTag,
		(*byte)(unsafe.Pointer(&zero)),
		4,
		(*byte)(unsafe.Pointer(&tag)),
		4,
		&ret,
		nil,
	); err != nil {
		return fmt.Errorf("查询电池 Tag 失败: %w", err)
	}

	bqi := batteryQueryInformation{BatteryTag: tag, InformationLevel: 0}
	var bi batteryInformation
	if err := syscall.DeviceIoControl(
		hb,
		ioctlBatteryQueryInformation,
		(*byte)(unsafe.Pointer(&bqi)),
		uint32(unsafe.Sizeof(bqi)),
		(*byte)(unsafe.Pointer(&bi)),
		uint32(unsafe.Sizeof(bi)),
		&ret,
		nil,
	); err == nil {
		info.DesignCapacityMWh = bi.DesignedCapacity
		info.FullChargedCapacityMWh = bi.FullChargedCapacity
		info.CycleCount = bi.CycleCount
		info.HasCycleCount = true
		info.Chemistry = parseCString(bi.Chemistry[:])
	}

	bws := batteryWaitStatus{BatteryTag: tag}
	var bs batteryStatus
	if err := syscall.DeviceIoControl(
		hb,
		ioctlBatteryQueryStatus,
		(*byte)(unsafe.Pointer(&bws)),
		uint32(unsafe.Sizeof(bws)),
		(*byte)(unsafe.Pointer(&bs)),
		uint32(unsafe.Sizeof(bs)),
		&ret,
		nil,
	); err == nil {
		if bs.Capacity != 0xFFFFFFFF {
			info.CurrentCapacityMWh = bs.Capacity
		}
		if bs.Voltage != 0xFFFFFFFF {
			info.VoltageMV = bs.Voltage
		}
		if uint32(bs.Rate) != 0x80000000 {
			info.RateMW = bs.Rate
			info.HasRate = true
		}
	}
	return nil
}

func GetBatteryHealth() (BatteryHealthInfo, error) {
	var info BatteryHealthInfo
	nativeErr := queryNativeBatteryHealth(&info)

	// 从 EnergyDrv 读取智能电池温度、厂商、生产/首用日期
	var zero [4]byte
	gsbi, gsbiErr := sendEnergyIoctlBytes(ioctlEnergySmartBatteryInfo, zero[:], 83)
	if gsbiErr == nil {
		parseSmartBatteryGSBI(gsbi, &info)
	}

	// 若原生未返回循环次数，从 0x83102120 兜底
	if !info.HasCycleCount {
		if cyc, err := sendEnergyIoctlBytes(ioctlEnergyBatteryCycles, nil, 20); err == nil && len(cyc) >= 2 {
			info.CycleCount = uint32(binary.LittleEndian.Uint16(cyc[0:2]))
			info.HasCycleCount = true
		}
	}

	if info.DesignCapacityMWh > 0 && info.FullChargedCapacityMWh > 0 {
		info.HealthPercent = float64(info.FullChargedCapacityMWh) * 100.0 / float64(info.DesignCapacityMWh)
	}

	if nativeErr != nil && gsbiErr != nil {
		return info, fmt.Errorf("无法读取电池健康信息: %v / %v", nativeErr, gsbiErr)
	}
	return info, nil
}

func (h BatteryHealthInfo) SummaryShort() string {
	var parts []string
	if h.HealthPercent > 0 {
		parts = append(parts, fmt.Sprintf("健康 %.1f%%", h.HealthPercent))
	}
	if h.HasCycleCount {
		parts = append(parts, fmt.Sprintf("%d次循环", h.CycleCount))
	}
	if h.HasTemp {
		parts = append(parts, fmt.Sprintf("%.1f°C", h.TempC))
	}
	if len(parts) == 0 {
		return "电池健康度：暂无数据"
	}
	return "电池：" + strings.Join(parts, " | ")
}

func (h BatteryHealthInfo) DetailReport() string {
	var b strings.Builder
	if h.HealthPercent > 0 {
		fmt.Fprintf(&b, "电池健康度：%.1f%%\n", h.HealthPercent)
	}
	if h.DesignCapacityMWh > 0 {
		fmt.Fprintf(&b, "设计容量：%.2f Wh (%d mWh)\n", float64(h.DesignCapacityMWh)/1000.0, h.DesignCapacityMWh)
	}
	if h.FullChargedCapacityMWh > 0 {
		fmt.Fprintf(&b, "当前满充容量：%.2f Wh (%d mWh)\n", float64(h.FullChargedCapacityMWh)/1000.0, h.FullChargedCapacityMWh)
	}
	if h.CurrentCapacityMWh > 0 {
		fmt.Fprintf(&b, "当前剩余容量：%.2f Wh (%d mWh)\n", float64(h.CurrentCapacityMWh)/1000.0, h.CurrentCapacityMWh)
	}
	if h.HasCycleCount {
		fmt.Fprintf(&b, "充电循环次数：%d 次\n", h.CycleCount)
	}
	if h.HasTemp {
		fmt.Fprintf(&b, "电池实时温度：%.1f °C\n", h.TempC)
	}
	if h.VoltageMV > 0 {
		fmt.Fprintf(&b, "电池实时电压：%.2f V (%d mV)\n", float64(h.VoltageMV)/1000.0, h.VoltageMV)
	}
	if h.HasRate {
		state := "静置"
		if h.RateMW > 0 {
			state = "充电中"
		} else if h.RateMW < 0 {
			state = "放电中"
		}
		fmt.Fprintf(&b, "实时充放电功率：%.2f W (%s)\n", float64(h.RateMW)/1000.0, state)
	}
	if h.Manufacturer != "" {
		fmt.Fprintf(&b, "电芯厂商：%s\n", h.Manufacturer)
	}
	if h.Chemistry != "" {
		fmt.Fprintf(&b, "电芯类型：%s\n", h.Chemistry)
	}
	if h.Serial != "" {
		fmt.Fprintf(&b, "电池序列号：%s\n", h.Serial)
	}
	if h.ManufactureDate != "" {
		fmt.Fprintf(&b, "出厂日期：%s\n", h.ManufactureDate)
	}
	if h.FirstUseDate != "" {
		fmt.Fprintf(&b, "首次使用日期：%s\n", h.FirstUseDate)
	}
	return strings.TrimSpace(b.String())
}

func GetSystemPowerInfo() SystemPowerInfo {
	var s systemPowerStatus
	ret, _, _ := procGetSystemPowerStatus.Call(uintptr(unsafe.Pointer(&s)))
	if ret == 0 {
		return SystemPowerInfo{Percent: -1}
	}
	pct := -1
	if s.BatteryLifePercent <= 100 {
		pct = int(s.BatteryLifePercent)
	}
	return SystemPowerInfo{
		PluggedIn: s.ACLineStatus == 1,
		Percent:   pct,
	}
}
