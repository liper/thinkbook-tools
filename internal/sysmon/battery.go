//go:build windows

package sysmon

import (
	"math"
	"syscall"
	"time"
	"unsafe"
)

const (
	batteryIOCTLQueryTag         = 0x00294040
	batteryIOCTLQueryInformation = 0x00294044
	batteryIOCTLQueryStatus      = 0x0029404C

	digcfPresent         = 0x00000002
	digcfDeviceInterface = 0x00000010

	batteryUnknownRate      = 0x80000000
	batteryUnknownCapacity  = 0xFFFFFFFF
	batteryCapacityRelative = 0x40000000

	batteryPowerOnLine = 0x00000001
	batteryDischarging = 0x00000002
	batteryCharging    = 0x00000004

	// 电池 EC 传感器采样周期与静态信息刷新周期，避免 500ms 高频开关设备句柄增加 EC 唤醒功耗。
	batterySampleInterval      = 1 * time.Second
	batteryInfoRefreshInterval = 5 * time.Minute

	// 连续时间 EMA 参数：时间常数 30 秒，超过 60 秒无同方向有效样本即过期，超过 10 秒间隔视为休眠唤醒并重置。
	batteryEMATau            = 30 * time.Second
	batteryEMAExpireDuration = 60 * time.Second
	batterySleepResetGap     = 10 * time.Second

	// 有效充放电功率门槛（500 mW = 0.5 W），过滤满电浮充/静置微弱漂移导致的 99h+ 假读数。
	batteryMinValidRateMW = 500.0
	// 冷启动至少累积 2 个同方向有效样本再输出估算，跳过刚插拔电源第 1 帧握手/切刷新率毛刺。
	batteryMinWarmupSamples = 2

	// 锂电池充至 100% 时的恒压（CV）衰减分段参数：80% 起进入恒压区，
	// 80%→100% 区间等效耗时系数从 1.85 平滑过渡到 1.10，确保 80% 拐点处连续无跳变。
	batteryCVThresholdRatio = 0.80
	batteryCVStartFactor    = 1.85
	batteryCVEndFactor      = 1.10

	// 默认临界休眠保留电量比例（5%），优先使用电池固件报告的 DefaultAlert2。
	batteryDefaultReserveRatio = 0.05
	batteryMaxReserveRatio     = 0.15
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
	powerState  uint32 // BATTERY_POWER_ON_LINE / BATTERY_DISCHARGING / BATTERY_CHARGING
	rateMW      int32
	hasRate     bool
	relative    bool   // Capabilities 包含 BATTERY_CAPACITY_RELATIVE 时为 true（非绝对 mW/mWh）
	capacityMWh uint32 // 当前剩余容量
	hasCapacity bool
	fullMWh     uint32 // 满充容量
	alert2MWh   uint32 // 临界告警保留容量（DefaultAlert2）
}

func (s *Sampler) closeBatteryHandle() {
	if s.batteryHandle != 0 && s.batteryHandle != syscall.InvalidHandle {
		syscall.CloseHandle(s.batteryHandle)
	}
	s.batteryHandle = 0
	s.batteryTag = 0
	s.batteryInfoTime = time.Time{}
}

func (s *Sampler) ensureBatteryHandle() (syscall.Handle, bool) {
	if s.batteryHandle != 0 && s.batteryHandle != syscall.InvalidHandle {
		return s.batteryHandle, true
	}
	if len(s.batteryPath) == 0 {
		if s.batteryPathResolved {
			return 0, false
		}
		s.batteryPathResolved = true
		path := findBatteryDevicePath()
		if len(path) == 0 {
			return 0, false
		}
		s.batteryPath = path
	}
	hb, err := syscall.CreateFile(
		&s.batteryPath[0],
		syscall.GENERIC_READ|syscall.GENERIC_WRITE,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE,
		nil,
		syscall.OPEN_EXISTING,
		syscall.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		s.batteryPath = nil
		s.batteryPathResolved = false
		return 0, false
	}
	s.batteryHandle = hb
	return hb, true
}

func queryBatteryTag(hb syscall.Handle) (uint32, bool) {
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
	); err != nil || tag == 0 {
		return 0, false
	}
	return tag, true
}

func queryBatteryInfo(hb syscall.Handle, tag uint32) (batteryInformation, bool) {
	bqi := batteryQueryInformation{BatteryTag: tag}
	var bi batteryInformation
	var ret uint32
	if err := syscall.DeviceIoControl(
		hb,
		batteryIOCTLQueryInformation,
		(*byte)(unsafe.Pointer(&bqi)),
		uint32(unsafe.Sizeof(bqi)),
		(*byte)(unsafe.Pointer(&bi)),
		uint32(unsafe.Sizeof(bi)),
		&ret,
		nil,
	); err != nil {
		return bi, false
	}
	return bi, true
}

// sampleBatteryStatus 复用电池设备句柄并按 batterySampleInterval 降频采样，
// 静态信息（FullChargedCapacity / DefaultAlert2 / Capabilities）缓存 5 分钟或随 BatteryTag 刷新。
func (s *Sampler) sampleBatteryStatus(now time.Time) (reading batteryReading, fresh bool, ok bool) {
	if s.hasLastBattery && !s.lastBatteryPoll.IsZero() {
		elapsed := now.Sub(s.lastBatteryPoll)
		if elapsed >= 0 && elapsed < batterySampleInterval {
			return s.lastBatteryReading, false, true
		}
	}

	hb, ok := s.ensureBatteryHandle()
	if !ok {
		return reading, false, false
	}

	tag := s.batteryTag
	if tag == 0 {
		var okTag bool
		tag, okTag = queryBatteryTag(hb)
		if !okTag {
			s.closeBatteryHandle()
			s.batteryPath = nil
			s.batteryPathResolved = false
			return reading, false, false
		}
		s.batteryTag = tag
	}

	bws := batteryWaitStatus{BatteryTag: tag}
	var bs batteryStatus
	var ret uint32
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
		// Tag 可能随热插拔或固件事件失效，先尝试重新查一次 Tag，仍失败再重置句柄
		if newTag, okTag := queryBatteryTag(hb); okTag && newTag != tag {
			s.batteryTag = newTag
			s.batteryInfoTime = time.Time{}
			bws.BatteryTag = newTag
			if err2 := syscall.DeviceIoControl(
				hb,
				batteryIOCTLQueryStatus,
				(*byte)(unsafe.Pointer(&bws)),
				uint32(unsafe.Sizeof(bws)),
				(*byte)(unsafe.Pointer(&bs)),
				uint32(unsafe.Sizeof(bs)),
				&ret,
				nil,
			); err2 != nil {
				s.closeBatteryHandle()
				s.batteryPath = nil
				s.batteryPathResolved = false
				return reading, false, false
			}
			tag = newTag
		} else {
			s.closeBatteryHandle()
			s.batteryPath = nil
			s.batteryPathResolved = false
			return reading, false, false
		}
	}

	// 静态电池信息仅在首次、Tag 变化或超过 batteryInfoRefreshInterval 时查询
	if s.batteryInfoTime.IsZero() || now.Sub(s.batteryInfoTime) >= batteryInfoRefreshInterval || s.batteryFullMWh == 0 {
		if bi, okInfo := queryBatteryInfo(hb, tag); okInfo {
			if bi.FullChargedCapacity > 0 && bi.FullChargedCapacity != batteryUnknownCapacity {
				s.batteryFullMWh = bi.FullChargedCapacity
			}
			s.batteryAlert2MWh = bi.DefaultAlert2
			s.batteryRelative = (bi.Capabilities & batteryCapacityRelative) != 0
			s.batteryInfoTime = now
		}
	}

	reading = batteryReading{
		powerState: bs.PowerState,
		relative:   s.batteryRelative,
		fullMWh:    s.batteryFullMWh,
		alert2MWh:  s.batteryAlert2MWh,
	}
	if uint32(bs.Rate) != batteryUnknownRate {
		reading.rateMW = bs.Rate
		reading.hasRate = true
	}
	if bs.Capacity != batteryUnknownCapacity {
		reading.capacityMWh = bs.Capacity
		reading.hasCapacity = true
	}

	s.lastBatteryReading = reading
	s.hasLastBattery = true
	s.lastBatteryPoll = now
	return reading, true, true
}

// rateEMA 维护单一符号方向（充电或放电）功率的连续时间指数移动平均，
// 支持休眠唤醒重置与冷启动快速收敛。
type rateEMA struct {
	valueMW  float64
	active   bool
	samples  int
	lastSeen time.Time
}

func (e *rateEMA) reset() {
	*e = rateEMA{}
}

func (e *rateEMA) add(rateMW int32, now time.Time) {
	if !e.active {
		e.valueMW = float64(rateMW)
		e.active = true
		e.samples = 1
		e.lastSeen = now
		return
	}
	dt := now.Sub(e.lastSeen)
	if dt > batterySleepResetGap {
		// 休眠或长时间挂起唤醒：放弃过期历史均值，重新冷启动
		e.valueMW = float64(rateMW)
		e.samples = 1
		e.lastSeen = now
		return
	}
	dtSec := dt.Seconds()
	if dtSec <= 0 {
		dtSec = batterySampleInterval.Seconds()
	}
	e.samples++
	baseAlpha := 1.0 - math.Exp(-dtSec/batteryEMATau.Seconds())
	// 冷启动阶段使用自适应步长（1/n 与连续时间 alpha 取大者），快速消化插拔电初帧瞬态误差
	alpha := 1.0 / float64(e.samples)
	if baseAlpha > alpha {
		alpha = baseAlpha
	}
	e.valueMW += alpha * (float64(rateMW) - e.valueMW)
	e.lastSeen = now
}

// expireIfStale 若距离最近一次本方向有效样本已超过过期时长，则丢弃旧均值。
func (e *rateEMA) expireIfStale(now time.Time) {
	if !e.active {
		return
	}
	if now.Sub(e.lastSeen) >= batteryEMAExpireDuration {
		e.reset()
	}
}

func (e *rateEMA) readyAverage() (float64, bool) {
	if !e.active || e.samples < batteryMinWarmupSamples {
		return 0, false
	}
	return e.valueMW, true
}

// observeBatterySample 按时间差、PowerState 与充放电功率更新双方向 EMA。
func (s *Sampler) observeBatterySample(now time.Time, rateMW int32, hasRate bool) {
	if !s.lastBatteryEMAAt.IsZero() && now.Sub(s.lastBatteryEMAAt) > batterySleepResetGap {
		// 系统休眠/挂起唤醒：同时清空充放电两方向旧均值，防止历史高负载污染唤醒后估算
		s.dischargeEMA.reset()
		s.chargeEMA.reset()
	}
	s.lastBatteryEMAAt = now

	if !hasRate {
		s.dischargeEMA.expireIfStale(now)
		s.chargeEMA.expireIfStale(now)
		return
	}

	switch {
	case float64(rateMW) <= -batteryMinValidRateMW:
		s.dischargeEMA.add(rateMW, now)
		s.chargeEMA.expireIfStale(now)
	case float64(rateMW) >= batteryMinValidRateMW:
		s.chargeEMA.add(rateMW, now)
		s.dischargeEMA.expireIfStale(now)
	default:
		// 低于有效门槛（0.5W）的微弱漂移/浮充不并入 EMA，仅检查过期
		s.dischargeEMA.expireIfStale(now)
		s.chargeEMA.expireIfStale(now)
	}
}

// usableDischargeCapacityMWh 计算扣除临界休眠保留电量后的实际可用容量。
func usableDischargeCapacityMWh(capacityMWh, fullMWh, alert2MWh uint32) uint32 {
	if capacityMWh == 0 {
		return 0
	}
	var reserve uint32
	if fullMWh > 0 {
		maxReserve := uint32(math.Round(float64(fullMWh) * batteryMaxReserveRatio))
		if alert2MWh > 0 && alert2MWh <= maxReserve {
			reserve = alert2MWh
		} else {
			reserve = uint32(math.Round(float64(fullMWh) * batteryDefaultReserveRatio))
		}
	}
	if capacityMWh <= reserve {
		return 0
	}
	return capacityMWh - reserve
}

// batteryRemainMinutes 按放电方向 EMA 平均功率与扣除临界保留后的可用容量估算使用时长。
func (s *Sampler) batteryRemainMinutes(capacityMWh, fullMWh, alert2MWh uint32, hasCapacity bool) (int, bool) {
	if !hasCapacity {
		return 0, false
	}
	avgMW, ok := s.dischargeEMA.readyAverage()
	if !ok || avgMW > -batteryMinValidRateMW {
		return 0, false
	}
	usable := usableDischargeCapacityMWh(capacityMWh, fullMWh, alert2MWh)
	if usable == 0 {
		return 0, true
	}
	mins := int(math.Round(float64(usable) / (-avgMW) * 60.0))
	if mins < 0 {
		return 0, false
	}
	return mins, true
}

// computeChargeTargetMWh 结合养护模式充电上限（如 80%）计算本次充电的目标容量。
func computeChargeTargetMWh(capacityMWh, fullMWh uint32, targetPct int) uint32 {
	if fullMWh == 0 {
		return 0
	}
	if targetPct >= 50 && targetPct < 100 {
		limited := uint32(math.Round(float64(fullMWh) * float64(targetPct) / 100.0))
		if capacityMWh < limited {
			return limited
		}
	}
	return fullMWh
}

// estimateChargeMinutesWithCCCV 计算从当前容量充到目标容量所需分钟数：
//   - 若目标上限 ≤ 82%（例如联想养护模式 80%），全程处于恒流（CC）区，按线性计算；
//   - 若充至 100%，对 80%～100% 恒压（CV）涓流段叠加平滑衰减因子（80% 处 1.85→满电处 1.10），
//     在 80% 拐点处严格连续无跳变，避免纯线性外推严重低估充满时间。
func estimateChargeMinutesWithCCCV(capacityMWh, fullMWh, targetMWh uint32, avgMW float64) (int, bool) {
	if fullMWh == 0 || targetMWh == 0 || avgMW < batteryMinValidRateMW {
		return 0, false
	}
	if capacityMWh >= targetMWh {
		return 0, true
	}

	cvStart := uint32(math.Round(float64(fullMWh) * batteryCVThresholdRatio))
	if targetMWh <= cvStart || cvStart == 0 {
		// 全程恒流段（如养护模式 80% 上限）
		mins := int(math.Round(float64(targetMWh-capacityMWh) / avgMW * 60.0))
		return mins, true
	}

	var totalHours float64
	if capacityMWh < cvStart {
		ccGap := float64(cvStart - capacityMWh)
		cvGap := float64(targetMWh - cvStart)
		totalHours = ccGap/avgMW + (cvGap/avgMW)*batteryCVStartFactor
	} else {
		cvSpan := float64(targetMWh - cvStart)
		progress := 1.0
		if cvSpan > 0 {
			progress = float64(capacityMWh-cvStart) / cvSpan
		}
		if progress < 0 {
			progress = 0
		}
		if progress > 1 {
			progress = 1
		}
		factor := batteryCVStartFactor - (batteryCVStartFactor-batteryCVEndFactor)*progress
		totalHours = (float64(targetMWh-capacityMWh) / avgMW) * factor
	}

	mins := int(math.Round(totalHours * 60.0))
	if mins < 0 {
		return 0, false
	}
	return mins, true
}

// batteryChargeToFullMinutes 按充电方向 EMA、养护上限及 CC-CV 衰减模型估算充满时长。
func (s *Sampler) batteryChargeToFullMinutes(capacityMWh, fullMWh uint32, hasCapacity, hasFull bool) (int, bool) {
	if !hasFull || !hasCapacity || fullMWh == 0 {
		return 0, false
	}
	avgMW, ok := s.chargeEMA.readyAverage()
	if !ok || avgMW < batteryMinValidRateMW {
		return 0, false
	}
	targetPct := int(s.chargeTargetPct.Load())
	if targetPct <= 0 {
		targetPct = 100
	}
	targetMWh := computeChargeTargetMWh(capacityMWh, fullMWh, targetPct)
	return estimateChargeMinutesWithCCCV(capacityMWh, fullMWh, targetMWh, avgMW)
}

// classifyBatteryTimeMode 结合 PowerState、插电状态和实时功率判定当前应显示的时长模式，
// 防止插电满电/养护停充（rateMW == 0）时误落入放电剩余模式。
func classifyBatteryTimeMode(powerState uint32, rateMW int32, hasRate bool, pluggedIn bool) BatteryTimeMode {
	if !hasRate {
		return BatteryTimeNone
	}
	isCharging := (powerState&batteryCharging) != 0 || rateMW > 0
	isDischarging := (powerState&batteryDischarging) != 0 || rateMW < 0
	if isCharging && rateMW >= 0 {
		return BatteryTimeToFull
	}
	if isDischarging && rateMW <= 0 {
		return BatteryTimeRemaining
	}
	// rateMW == 0 且未标记充放电：插电时说明已满/养护停充，离电静置亦暂不估算
	if pluggedIn || (powerState&batteryPowerOnLine) != 0 {
		return BatteryTimeNone
	}
	return BatteryTimeNone
}
