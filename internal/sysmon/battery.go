//go:build windows

package sysmon

import (
	"math"
	"syscall"
	"unsafe"
)

const (
	batteryIOCTLQueryTag         = 0x00294040
	batteryIOCTLQueryInformation = 0x00294044
	batteryIOCTLQueryStatus      = 0x0029404C

	digcfPresent         = 0x00000002
	digcfDeviceInterface = 0x00000010

	batteryUnknownRate = 0x80000000

	// batteryRateEMAAlpha 为功率指数移动平均的平滑系数（每 500ms 采样一次，时间常数约 30 秒）。
	batteryRateEMAAlpha = 1.0 / 60.0
	// batteryEMAExpireSamples 为某方向 EMA 连续未收到同符号样本的最大次数，超过后丢弃旧均值。
	batteryEMAExpireSamples = 120
)

var (
	modSetupAPI = syscall.NewLazyDLL("setupapi.dll")

	procGetSystemPowerStatus         = modKernel32.NewProc("GetSystemPowerStatus")
	procSetupDiGetClassDevsW         = modSetupAPI.NewProc("SetupDiGetClassDevsW")
	procSetupDiEnumDeviceInterfaces  = modSetupAPI.NewProc("SetupDiEnumDeviceInterfaces")
	procSetupDiGetDeviceIntfDetailW  = modSetupAPI.NewProc("SetupDiGetDeviceInterfaceDetailW")
	procSetupDiDestroyDeviceInfoList = modSetupAPI.NewProc("SetupDiDestroyDeviceInfoList")
)

type batteryClassGUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

var guidDevClassBattery = batteryClassGUID{
	Data1: 0x72631e54,
	Data2: 0x78a4,
	Data3: 0x11d0,
	Data4: [8]byte{0xbc, 0xf7, 0x00, 0xaa, 0x00, 0xb7, 0xb3, 0x2a},
}

type spDeviceInterfaceData struct {
	CbSize             uint32
	InterfaceClassGuid batteryClassGUID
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

type systemPowerStatus struct {
	ACLineStatus        byte
	BatteryFlag         byte
	BatteryLifePercent  byte
	SystemStatusFlag    byte
	BatteryLifeTime     uint32
	BatteryFullLifeTime uint32
}

// queryPowerPercent 通过 GetSystemPowerStatus 读取电量百分比与是否插电。
// 无电池或电量未知时百分比返回 -1。
func queryPowerPercent() (percent int, pluggedIn bool, ok bool) {
	if procGetSystemPowerStatus.Find() != nil {
		return -1, false, false
	}
	var s systemPowerStatus
	if ret, _, _ := procGetSystemPowerStatus.Call(uintptr(unsafe.Pointer(&s))); ret == 0 {
		return -1, false, false
	}
	pluggedIn = s.ACLineStatus == 1
	if s.BatteryFlag&128 != 0 || s.BatteryLifePercent == 255 {
		return -1, pluggedIn, true
	}
	return int(s.BatteryLifePercent), pluggedIn, true
}

// findBatteryDevicePath 枚举电池设备类接口并返回设备路径（UTF-16，含结尾 0）。
func findBatteryDevicePath() []uint16 {
	g := guidDevClassBattery
	hDev, _, _ := procSetupDiGetClassDevsW.Call(
		uintptr(unsafe.Pointer(&g)),
		0,
		0,
		digcfPresent|digcfDeviceInterface,
	)
	if hDev == uintptr(syscall.InvalidHandle) || hDev == 0 {
		return nil
	}
	defer procSetupDiDestroyDeviceInfoList.Call(hDev)

	var did spDeviceInterfaceData
	did.CbSize = uint32(unsafe.Sizeof(did))
	ok, _, _ := procSetupDiEnumDeviceInterfaces.Call(
		hDev,
		0,
		uintptr(unsafe.Pointer(&g)),
		0,
		uintptr(unsafe.Pointer(&did)),
	)
	if ok == 0 {
		return nil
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
		return nil
	}

	detailBuf := make([]byte, reqSize)
	// SP_DEVICE_INTERFACE_DETAIL_DATA_W.cbSize 在 amd64 下为 8
	detailBuf[0] = 8
	ok, _, _ = procSetupDiGetDeviceIntfDetailW.Call(
		hDev,
		uintptr(unsafe.Pointer(&did)),
		uintptr(unsafe.Pointer(&detailBuf[0])),
		uintptr(reqSize),
		uintptr(unsafe.Pointer(&reqSize)),
		0,
	)
	if ok == 0 {
		return nil
	}

	n := int((reqSize - 4) / 2)
	if n <= 0 {
		return nil
	}
	u16 := unsafe.Slice((*uint16)(unsafe.Pointer(&detailBuf[4])), n)
	path := append([]uint16(nil), u16...)
	if len(path) == 0 || path[len(path)-1] != 0 {
		path = append(path, 0)
	}
	return path
}

// batteryReading 表示一次电池状态查询结果。
type batteryReading struct {
	rateMW      int32
	hasRate     bool
	capacityMWh uint32 // 当前剩余容量
	hasCapacity bool
	fullMWh     uint32 // 满充容量（仅在剩余容量缺失时查询）
}

// queryBatteryStatus 读取电池充放电功率（毫瓦，充电为正、放电为负）与当前剩余容量。
func queryBatteryStatus(path []uint16) (batteryReading, bool) {
	var out batteryReading
	if len(path) == 0 {
		return out, false
	}
	hb, err := syscall.CreateFile(
		&path[0],
		syscall.GENERIC_READ|syscall.GENERIC_WRITE,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE,
		nil,
		syscall.OPEN_EXISTING,
		syscall.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return out, false
	}
	defer syscall.CloseHandle(hb)

	var zero, tag, ret uint32
	if err := syscall.DeviceIoControl(
		hb,
		batteryIOCTLQueryTag,
		(*byte)(unsafe.Pointer(&zero)),
		4,
		(*byte)(unsafe.Pointer(&tag)),
		4,
		&ret,
		nil,
	); err != nil {
		return out, false
	}

	bws := batteryWaitStatus{BatteryTag: tag}
	var bs batteryStatus
	if err := syscall.DeviceIoControl(
		hb,
		batteryIOCTLQueryStatus,
		(*byte)(unsafe.Pointer(&bws)),
		uint32(unsafe.Sizeof(bws)),
		(*byte)(unsafe.Pointer(&bs)),
		uint32(unsafe.Sizeof(bs)),
		&ret,
		nil,
	); err != nil {
		return out, false
	}
	if uint32(bs.Rate) != batteryUnknownRate {
		out.rateMW = bs.Rate
		out.hasRate = true
	}
	if bs.Capacity != 0xFFFFFFFF && bs.Capacity > 0 {
		out.capacityMWh = bs.Capacity
		out.hasCapacity = true
	}
	// 电池信息中的满充容量始终查询，用于计算充满时间
	bqi := batteryQueryInformation{BatteryTag: tag}
	var bi batteryInformation
	if err := syscall.DeviceIoControl(
		hb,
		batteryIOCTLQueryInformation,
		(*byte)(unsafe.Pointer(&bqi)),
		uint32(unsafe.Sizeof(bqi)),
		(*byte)(unsafe.Pointer(&bi)),
		uint32(unsafe.Sizeof(bi)),
		&ret,
		nil,
	); err == nil {
		out.fullMWh = bi.FullChargedCapacity
	}
	return out, true
}

// sampleBatteryStatus 缓存电池设备路径并在句柄失效时自动重新枚举。
func (s *Sampler) sampleBatteryStatus() (batteryReading, bool) {
	var out batteryReading
	if len(s.batteryPath) == 0 {
		if s.batteryPathResolved {
			return out, false
		}
		s.batteryPathResolved = true
		path := findBatteryDevicePath()
		if len(path) == 0 {
			return out, false
		}
		s.batteryPath = path
	}
	if reading, ok := queryBatteryStatus(s.batteryPath); ok {
		if reading.fullMWh > 0 {
			s.batteryFullMWh = reading.fullMWh
		}
		return reading, true
	}
	// 设备被移除或句柄失效：清空缓存，下次重新枚举
	s.batteryPath = nil
	s.batteryPathResolved = false
	return out, false
}

// rateEMA 维护单一符号方向（充电或放电）功率的指数移动平均。
type rateEMA struct {
	valueMW float64
	active  bool
	stale   int
}

func (e *rateEMA) add(rateMW int32) {
	if !e.active {
		e.valueMW = float64(rateMW)
		e.active = true
		e.stale = 0
		return
	}
	e.valueMW += batteryRateEMAAlpha * (float64(rateMW) - e.valueMW)
	e.stale = 0
}

// tickOther 在遇到非本方向样本或读数缺失时调用，连续过久无同符号样本后丢弃旧均值。
func (e *rateEMA) tickOther() {
	if !e.active {
		return
	}
	e.stale++
	if e.stale >= batteryEMAExpireSamples {
		e.active = false
		e.stale = 0
		e.valueMW = 0
	}
}

func (e *rateEMA) average() (float64, bool) {
	if !e.active {
		return 0, false
	}
	return e.valueMW, true
}

// observeBatteryRate 将一次功率采样按其正负分别并入充电或放电方向的 EMA，另一方向仅累计过期计数。
func (s *Sampler) observeBatteryRate(rateMW int32) {
	switch {
	case rateMW < 0:
		s.dischargeEMA.add(rateMW)
		s.chargeEMA.tickOther()
	case rateMW > 0:
		s.chargeEMA.add(rateMW)
		s.dischargeEMA.tickOther()
	default:
		s.dischargeEMA.tickOther()
		s.chargeEMA.tickOther()
	}
}

// batteryRemainMinutes 按放电方向 EMA 平均功率与当前剩余容量估算使用时长。
func (s *Sampler) batteryRemainMinutes(capacityMWh uint32, hasCapacity bool) (int, bool) {
	if !hasCapacity || capacityMWh == 0 {
		return 0, false
	}
	avgMW, ok := s.dischargeEMA.average()
	if !ok || avgMW >= -50 {
		// 无有效放电样本或平均放电功率接近 0 时不做剩余时长估算
		return 0, false
	}
	mins := int(math.Round(float64(capacityMWh) / (-avgMW) * 60.0))
	if mins < 0 {
		return 0, false
	}
	return mins, true
}

// batteryChargeToFullMinutes 按充电方向 EMA 平均功率与待充容量估算充满时长。
func (s *Sampler) batteryChargeToFullMinutes(gapMWh uint32, hasGap bool) (int, bool) {
	if !hasGap {
		return 0, false
	}
	avgMW, ok := s.chargeEMA.average()
	if !ok || avgMW < 50 {
		// 无有效充电样本或平均充电功率过小（接近静置）时不估算
		return 0, false
	}
	if gapMWh == 0 {
		return 0, true
	}
	mins := int(math.Round(float64(gapMWh) / avgMW * 60.0))
	if mins < 0 {
		return 0, false
	}
	return mins, true
}
