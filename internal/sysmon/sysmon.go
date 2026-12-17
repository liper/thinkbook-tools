//go:build windows

package sysmon

import (
	"math"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

var (
	modKernel32 = syscall.NewLazyDLL("kernel32.dll")
	modIphlpapi = syscall.NewLazyDLL("iphlpapi.dll")
	modPdh      = syscall.NewLazyDLL("pdh.dll")

	procGetSystemTimes              = modKernel32.NewProc("GetSystemTimes")
	procGlobalMemoryStatusEx        = modKernel32.NewProc("GlobalMemoryStatusEx")
	procGetIfTable2                 = modIphlpapi.NewProc("GetIfTable2")
	procFreeMibTable                = modIphlpapi.NewProc("FreeMibTable")
	procPdhOpenQueryW               = modPdh.NewProc("PdhOpenQueryW")
	procPdhAddEnglishCounterW       = modPdh.NewProc("PdhAddEnglishCounterW")
	procPdhCollectQueryData         = modPdh.NewProc("PdhCollectQueryData")
	procPdhGetFormattedCounterValue = modPdh.NewProc("PdhGetFormattedCounterValue")
	procPdhCloseQuery               = modPdh.NewProc("PdhCloseQuery")
)

const (
	ifTypeSoftwareLoopback = 24
	ifTypeTunnel           = 131
	ifOperStatusUp         = 1

	// InterfaceAndOperStatusFlags 位掩码（netioapi.h MIB_IF_ROW2）。
	ifFlagHardwareInterface = 1 << 0
	ifFlagFilterInterface   = 1 << 1
	ifFlagConnectorPresent  = 1 << 2
	ifFlagNotMediaConnected = 1 << 4

	pdhFmtDouble         = 0x00000200
	pdhFmtNoCap100       = 0x00008000
	pdhCStatusValidData  = 0x00000000
	pdhCStatusNewData    = 0x00000001
	pdhUtilityCounterEng = `\Processor Information(_Total)\% Processor Utility`
	pdhTimeCounterEng    = `\Processor(_Total)\% Processor Time`
)

// pdhFmtCounterValue 精确对应 Windows x64 pdh.h 的 PDH_FMT_COUNTERVALUE（16 字节）。
type pdhFmtCounterValue struct {
	CStatus     uint32
	_           uint32
	DoubleValue float64
}

type fileTime struct {
	LowDateTime  uint32
	HighDateTime uint32
}

func (f fileTime) uint64() uint64 {
	return uint64(f.HighDateTime)<<32 | uint64(f.LowDateTime)
}

type memoryStatusEx struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
}

type guid struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

// mibIfRow2 精确对应 Windows SDK x64 netioapi.h 的 MIB_IF_ROW2（总大小 1352 字节）。
type mibIfRow2 struct {
	InterfaceLuid               uint64
	InterfaceIndex              uint32
	InterfaceGuid               guid
	Alias                       [257]uint16
	Description                 [257]uint16
	PhysicalAddressLength       uint32
	PhysicalAddress             [32]byte
	PermanentPhysicalAddress    [32]byte
	Mtu                         uint32
	Type                        uint32
	TunnelType                  uint32
	MediaType                   uint32
	PhysicalMediumType          uint32
	AccessType                  uint32
	DirectionType               uint32
	InterfaceAndOperStatusFlags uint8
	_                           [3]byte
	OperStatus                  uint32
	AdminStatus                 uint32
	MediaConnectState           uint32
	NetworkGuid                 guid
	ConnectionType              uint32
	_                           uint32
	TransmitLinkSpeed           uint64
	ReceiveLinkSpeed            uint64
	InOctets                    uint64
	InUcastPkts                 uint64
	InNUcastPkts                uint64
	InDiscards                  uint64
	InErrors                    uint64
	InUnknownProtos             uint64
	InUcastOctets               uint64
	InMulticastOctets           uint64
	InBroadcastOctets           uint64
	OutOctets                   uint64
	OutUcastPkts                uint64
	OutNUcastPkts               uint64
	OutDiscards                 uint64
	OutErrors                   uint64
	OutUcastOctets              uint64
	OutMulticastOctets          uint64
	OutBroadcastOctets          uint64
	OutQLen                     uint64
}

type mibIfTable2 struct {
	NumEntries uint32
	_          uint32
	Table      [1]mibIfRow2
}

// NetCounter 表示单个候选网卡在某时刻的收发累计字节数。
type NetCounter struct {
	LUID      uint64
	InOctets  uint64
	OutOctets uint64
	Hardware  bool
	Score     int
}

// BatteryTimeMode 表示任务栏「剩余」一行当前处于剩余使用时长模式还是充满时长模式。
type BatteryTimeMode uint32

const (
	// BatteryTimeNone 无有效功率数据。
	BatteryTimeNone BatteryTimeMode = iota
	// BatteryTimeRemaining 放电中，按负功率平均估算剩余使用时长。
	BatteryTimeRemaining
	// BatteryTimeToFull 充电中，按正功率平均估算充满所需时长，展示标签切换为「充满」。
	BatteryTimeToFull
)

// Snapshot 表示一次采样得到的实时系统监控指标。
type Snapshot struct {
	UpBytesPerSec       float64
	DownBytesPerSec     float64
	CPUPercent          int
	MemPercent          int
	BatteryPercent      int   // 电池剩余电量百分比，-1 表示无电池或未知
	BatteryRateMW       int32 // 电池充放电功率（毫瓦），充电为正、放电为负
	HasBatteryRate      bool
	BatteryRateRelative bool // 固件以相对单位报告功率（非绝对 mW）
	BatteryPluggedIn    bool
	BatteryTimeMode     BatteryTimeMode // 当前时长模式：剩余 / 充满
	BatteryTimeMinutes  int             // 估算时长（分钟），-1 表示无法估算
	Valid               bool
}

// Sampler 负责按固定周期采集 CPU、内存、自动选中网卡的上下行速率与电池状态。
type Sampler struct {
	pdhInit    bool
	pdhQuery   uintptr
	pdhCounter uintptr
	pdhPrimed  bool

	hasPrevCPU bool
	prevIdle   uint64
	prevKernel uint64
	prevUser   uint64

	hasPrevNet  bool
	prevNetTime time.Time
	prevNet     map[uint64]NetCounter
	activeLUID  uint64
	idleTicks   int

	batteryPath         []uint16
	batteryPathResolved bool
	batteryHandle       syscall.Handle
	batteryTag          uint32
	batteryInfoTime     time.Time
	batteryFullMWh      uint32
	batteryAlert2MWh    uint32
	batteryRelative     bool
	lastBatteryPoll     time.Time
	lastBatteryReading  batteryReading
	hasLastBattery      bool
	lastBatteryEMAAt    time.Time
	dischargeEMA        rateEMA      // 放电（负功率）方向连续时间 EMA
	chargeEMA           rateEMA      // 充电（正功率）方向连续时间 EMA
	chargeTargetPct     atomic.Int32 // 目标充电上限百分比（养护模式 80，常规/快充 100）

	last Snapshot
}

// NewSampler 创建一个新的系统监控采样器。
func NewSampler() *Sampler {
	s := &Sampler{
		prevNet: make(map[uint64]NetCounter, 8),
		last:    Snapshot{BatteryPercent: -1, BatteryTimeMinutes: -1},
	}
	s.chargeTargetPct.Store(100)
	return s
}

// SetChargeTargetPercent 设置电池充电目标上限百分比（如联想养护模式为 80，常规/快充为 100）。
func (s *Sampler) SetChargeTargetPercent(pct int) {
	if s == nil {
		return
	}
	if pct < 50 || pct > 100 {
		pct = 100
	}
	s.chargeTargetPct.Store(int32(pct))
}

// Close 释放底层 PDH 性能计数器查询句柄与缓存的电池设备句柄。
func (s *Sampler) Close() {
	if s == nil {
		return
	}
	if s.pdhQuery != 0 && procPdhCloseQuery.Find() == nil {
		procPdhCloseQuery.Call(s.pdhQuery)
	}
	s.pdhQuery = 0
	s.pdhCounter = 0
	s.pdhPrimed = false
	s.pdhInit = false
	s.closeBatteryHandle()
}

// Sample 执行一次完整采样并返回最新快照。
func (s *Sampler) Sample() Snapshot {
	now := time.Now()
	snap := s.last
	snap.Valid = true

	if pct, ok := sampleMemoryPercent(); ok {
		snap.MemPercent = pct
	}
	if pct, ok := s.samplePDHCPU(); ok {
		snap.CPUPercent = pct
	} else if idle, kernel, user, ok := sampleCPUTimes(); ok {
		// PDH 不可用或首次预热阶段，安全回退到 GetSystemTimes 保证有稳定读数
		if s.hasPrevCPU {
			snap.CPUPercent = computeCPUPercent(s.prevIdle, s.prevKernel, s.prevUser, idle, kernel, user)
		}
		s.prevIdle = idle
		s.prevKernel = kernel
		s.prevUser = user
		s.hasPrevCPU = true
	}

	if counters, ok := sampleNetCounters(); ok {
		up, down := s.updateNetSpeed(now, counters)
		snap.UpBytesPerSec = up
		snap.DownBytesPerSec = down
	}

	if pct, plugged, ok := queryPowerPercent(); ok {
		snap.BatteryPercent = pct
		snap.BatteryPluggedIn = plugged
	}
	snap.BatteryRateMW = 0
	snap.HasBatteryRate = false
	snap.BatteryRateRelative = false
	var capacityMWh, fullMWh, alert2MWh uint32
	var powerState uint32
	hasCapacity, hasFull := false, false
	if reading, fresh, ok := s.sampleBatteryStatus(now); ok {
		powerState = reading.powerState
		snap.BatteryRateRelative = reading.relative
		if reading.hasRate {
			snap.BatteryRateMW = reading.rateMW
			snap.HasBatteryRate = true
		}
		if fresh {
			s.observeBatterySample(now, reading.rateMW, reading.hasRate)
		}
		if reading.hasCapacity {
			capacityMWh = reading.capacityMWh
			hasCapacity = true
		}
		if reading.fullMWh > 0 {
			fullMWh = reading.fullMWh
			hasFull = true
		}
		alert2MWh = reading.alert2MWh
	} else {
		s.observeBatterySample(now, 0, false)
	}
	if !hasFull && s.batteryFullMWh > 0 {
		fullMWh = s.batteryFullMWh
		hasFull = true
		alert2MWh = s.batteryAlert2MWh
	}
	if !hasCapacity && snap.BatteryPercent >= 0 && fullMWh > 0 {
		capacityMWh = uint32(math.Round(float64(fullMWh) * float64(snap.BatteryPercent) / 100.0))
		hasCapacity = true
	}

	snap.BatteryTimeMode = classifyBatteryTimeMode(powerState, snap.BatteryRateMW, snap.HasBatteryRate, snap.BatteryPluggedIn)
	snap.BatteryTimeMinutes = -1
	switch snap.BatteryTimeMode {
	case BatteryTimeToFull:
		if mins, ok := s.batteryChargeToFullMinutes(capacityMWh, fullMWh, hasCapacity, hasFull); ok {
			snap.BatteryTimeMinutes = mins
		}
	case BatteryTimeRemaining:
		if mins, ok := s.batteryRemainMinutes(capacityMWh, fullMWh, alert2MWh, hasCapacity); ok {
			snap.BatteryTimeMinutes = mins
		}
	}

	s.last = snap
	return snap
}

func (s *Sampler) ensurePDH() bool {
	if s.pdhInit {
		return s.pdhQuery != 0 && s.pdhCounter != 0
	}
	s.pdhInit = true

	if procPdhOpenQueryW.Find() != nil ||
		procPdhAddEnglishCounterW.Find() != nil ||
		procPdhCollectQueryData.Find() != nil ||
		procPdhGetFormattedCounterValue.Find() != nil {
		return false
	}

	var q uintptr
	if ret, _, _ := procPdhOpenQueryW.Call(0, 0, uintptr(unsafe.Pointer(&q))); ret != 0 || q == 0 {
		return false
	}

	var c uintptr
	added := false
	for _, path := range []string{pdhUtilityCounterEng, pdhTimeCounterEng} {
		p, err := syscall.UTF16PtrFromString(path)
		if err != nil {
			continue
		}
		if ret, _, _ := procPdhAddEnglishCounterW.Call(q, uintptr(unsafe.Pointer(p)), 0, uintptr(unsafe.Pointer(&c))); ret == 0 && c != 0 {
			added = true
			break
		}
	}
	if !added {
		if procPdhCloseQuery.Find() == nil {
			procPdhCloseQuery.Call(q)
		}
		return false
	}

	s.pdhQuery = q
	s.pdhCounter = c
	// 立即收集第一帧建立基准，下一次采样即可输出有效的 % Processor Utility
	if ret, _, _ := procPdhCollectQueryData.Call(q); ret == 0 {
		s.pdhPrimed = true
	}
	return true
}

func (s *Sampler) samplePDHCPU() (int, bool) {
	if !s.ensurePDH() {
		return 0, false
	}
	if ret, _, _ := procPdhCollectQueryData.Call(s.pdhQuery); ret != 0 {
		return 0, false
	}
	if !s.pdhPrimed {
		s.pdhPrimed = true
		return 0, false
	}

	var val pdhFmtCounterValue
	ret, _, _ := procPdhGetFormattedCounterValue.Call(
		s.pdhCounter,
		uintptr(pdhFmtDouble|pdhFmtNoCap100),
		0,
		uintptr(unsafe.Pointer(&val)),
	)
	if ret != 0 || (val.CStatus != pdhCStatusValidData && val.CStatus != pdhCStatusNewData) {
		return 0, false
	}
	if math.IsNaN(val.DoubleValue) || math.IsInf(val.DoubleValue, 0) {
		return 0, false
	}
	pct := int(math.Round(val.DoubleValue))
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	return pct, true
}

func computeCPUPercent(prevIdle, prevKernel, prevUser, curIdle, curKernel, curUser uint64) int {
	if curIdle < prevIdle || curKernel < prevKernel || curUser < prevUser {
		return 0
	}
	dIdle := curIdle - prevIdle
	dKernel := curKernel - prevKernel
	dUser := curUser - prevUser
	total := dKernel + dUser
	if total == 0 || dIdle >= total {
		return 0
	}
	busy := total - dIdle
	pct := int(math.Round(float64(busy) * 100.0 / float64(total)))
	if pct < 0 {
		return 0
	}
	if pct > 100 {
		return 100
	}
	return pct
}

// updateNetSpeed 实现类似 TrafficMonitor auto_select=true 的逻辑：
// 自动锁定当前产生流量的活跃网卡，断连或切换网络时平滑迁移，休眠唤醒或计数回绕时防止飙尖峰。
func (s *Sampler) updateNetSpeed(now time.Time, counters []NetCounter) (up, down float64) {
	curMap := make(map[uint64]NetCounter, len(counters))
	for _, c := range counters {
		curMap[c.LUID] = c
	}

	if !s.hasPrevNet {
		s.prevNet = curMap
		s.prevNetTime = now
		s.hasPrevNet = true
		s.activeLUID = pickInitialInterface(counters)
		return 0, 0
	}

	dt := now.Sub(s.prevNetTime).Seconds()
	s.prevNetTime = now

	// 采样间隔过短（<50ms）或系统休眠唤醒（>10s）时，只刷新基准避免出现异常尖峰。
	if dt < 0.05 || dt > 10.0 {
		s.prevNet = curMap
		if _, ok := curMap[s.activeLUID]; !ok {
			s.activeLUID = pickInitialInterface(counters)
		}
		return 0, 0
	}

	type deltaInfo struct {
		luid     uint64
		up       float64
		down     float64
		total    float64
		hardware bool
		score    int
	}

	var best deltaInfo
	var active deltaInfo
	hasActive := false

	for _, c := range counters {
		prev, ok := s.prevNet[c.LUID]
		if !ok {
			continue
		}
		var dIn, dOut uint64
		if c.InOctets >= prev.InOctets {
			dIn = c.InOctets - prev.InOctets
		}
		if c.OutOctets >= prev.OutOctets {
			dOut = c.OutOctets - prev.OutOctets
		}
		info := deltaInfo{
			luid:     c.LUID,
			up:       float64(dOut) / dt,
			down:     float64(dIn) / dt,
			total:    float64(dIn+dOut) / dt,
			hardware: c.Hardware,
			score:    c.Score,
		}
		if c.LUID == s.activeLUID {
			active = info
			hasActive = true
		}
		if info.total > best.total || (info.total == best.total && info.score > best.score) {
			best = info
		}
	}

	s.prevNet = curMap

	// 1. 当前锁定网卡仍在线且有流量，继续保持，避免频繁抖动切换。
	if hasActive && active.total > 0 {
		s.idleTicks = 0
		return active.up, active.down
	}

	// 2. 当前锁定网卡消失，或连续空转且其他网卡明显有流量，则自动切换到最活跃网卡。
	if !hasActive {
		if best.luid != 0 {
			s.activeLUID = best.luid
			s.idleTicks = 0
			return best.up, best.down
		}
		s.activeLUID = pickInitialInterface(counters)
		return 0, 0
	}

	if best.luid != 0 && best.luid != s.activeLUID && best.total >= 256 {
		s.idleTicks++
		if s.idleTicks >= 2 {
			s.activeLUID = best.luid
			s.idleTicks = 0
			return best.up, best.down
		}
	} else {
		s.idleTicks = 0
	}

	return active.up, active.down
}

func pickInitialInterface(counters []NetCounter) uint64 {
	var bestLUID uint64
	bestScore := -1
	var bestTraffic uint64
	for _, c := range counters {
		traffic := c.InOctets + c.OutOctets
		if c.Score > bestScore || (c.Score == bestScore && traffic > bestTraffic) {
			bestScore = c.Score
			bestTraffic = traffic
			bestLUID = c.LUID
		}
	}
	return bestLUID
}

func sampleCPUTimes() (idle, kernel, user uint64, ok bool) {
	if procGetSystemTimes.Find() != nil {
		return 0, 0, 0, false
	}
	var ftIdle, ftKernel, ftUser fileTime
	ret, _, _ := procGetSystemTimes.Call(
		uintptr(unsafe.Pointer(&ftIdle)),
		uintptr(unsafe.Pointer(&ftKernel)),
		uintptr(unsafe.Pointer(&ftUser)),
	)
	if ret == 0 {
		return 0, 0, 0, false
	}
	return ftIdle.uint64(), ftKernel.uint64(), ftUser.uint64(), true
}

func sampleMemoryPercent() (int, bool) {
	if procGlobalMemoryStatusEx.Find() != nil {
		return 0, false
	}
	var st memoryStatusEx
	st.Length = uint32(unsafe.Sizeof(st))
	ret, _, _ := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&st)))
	if ret == 0 {
		return 0, false
	}
	pct := int(st.MemoryLoad)
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	return pct, true
}

func isCandidateInterface(row *mibIfRow2) (ok bool, hardware bool, score int) {
	if row.OperStatus != ifOperStatusUp {
		return false, false, 0
	}
	if row.Type == ifTypeSoftwareLoopback || row.Type == ifTypeTunnel {
		return false, false, 0
	}
	flags := row.InterfaceAndOperStatusFlags
	// 过滤 NDIS 过滤驱动实例，避免同一块物理网卡流量重复计入或读到虚拟过滤层。
	if flags&ifFlagFilterInterface != 0 {
		return false, false, 0
	}
	if flags&ifFlagNotMediaConnected != 0 {
		return false, false, 0
	}

	hardware = flags&ifFlagHardwareInterface != 0
	if hardware {
		score += 4
	}
	if flags&ifFlagConnectorPresent != 0 {
		score += 2
	}
	if row.ReceiveLinkSpeed > 0 || row.TransmitLinkSpeed > 0 {
		score += 1
	}
	return true, hardware, score
}

func sampleNetCounters() ([]NetCounter, bool) {
	if procGetIfTable2.Find() != nil || procFreeMibTable.Find() != nil {
		return nil, false
	}
	var tbl *mibIfTable2
	ret, _, _ := procGetIfTable2.Call(uintptr(unsafe.Pointer(&tbl)))
	if ret != 0 || tbl == nil {
		return nil, false
	}
	defer procFreeMibTable.Call(uintptr(unsafe.Pointer(tbl)))

	n := int(tbl.NumEntries)
	if n <= 0 {
		return nil, true
	}

	rows := unsafe.Slice(&tbl.Table[0], n)
	out := make([]NetCounter, 0, 8)
	for i := range rows {
		row := &rows[i]
		ok, hw, score := isCandidateInterface(row)
		if !ok {
			continue
		}
		out = append(out, NetCounter{
			LUID:      row.InterfaceLuid,
			InOctets:  row.InOctets,
			OutOctets: row.OutOctets,
			Hardware:  hw,
			Score:     score,
		})
	}
	return out, true
}
