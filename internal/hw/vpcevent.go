//go:build windows

package hw

import (
	"fmt"
	"sync"
	"syscall"
	"unsafe"
)

const (
	ioctlEnergyGetEvent3      = 0x83102124
	ioctlEnergyRegisterEvent3 = 0x83102128

	// 来自 AcpiVpc / IdeaNotebookAddin 的硬件事件位掩码
	VPCEventGeneral         uint32 = 0x0002 // Fn Lock / 触控板等通用事件
	VPCEventBatteryReset    uint32 = 0x0004
	VPCEventAdapter         uint32 = 0x0008 // 电源适配器变化
	VPCEventBatteryOverTemp uint32 = 0x0020 // 电池过温告警
	VPCEventMic             uint32 = 0x0100 // 麦克风静音键事件
	VPCEventKeyboardLED     uint32 = 0x1000 // 键盘背光变化事件

	waitObject0  = 0x00000000
	waitInfinite = 0xFFFFFFFF
)

var (
	procCreateEventW           = modKernel32.NewProc("CreateEventW")
	procSetEvent               = modKernel32.NewProc("SetEvent")
	procWaitForMultipleObjects = modKernel32.NewProc("WaitForMultipleObjects")
)

// VPCEvent 表示来自 \\.\EnergyDrv 的异步硬件通知事件。
type VPCEvent struct {
	Mask            uint32
	KeyboardLED     bool
	Adapter         bool
	BatteryOverTemp bool
	Mic             bool
	General         bool
}

func parseVPCEventMask(mask uint32) VPCEvent {
	return VPCEvent{
		Mask:            mask,
		KeyboardLED:     (mask & VPCEventKeyboardLED) != 0,
		Adapter:         (mask & VPCEventAdapter) != 0,
		BatteryOverTemp: (mask & VPCEventBatteryOverTemp) != 0,
		Mic:             (mask & VPCEventMic) != 0,
		General:         (mask & VPCEventGeneral) != 0,
	}
}

// VPCEventWatcher 通过 IOCTL 0x83102128 / 0x83102124 异步监听 \\.\EnergyDrv 硬件事件，
// 实现按键（Fn+Space / Fn+Esc / F4）与电源/电池告警的毫秒级推送，避免高频轮询。
type VPCEventWatcher struct {
	drvHandle  syscall.Handle
	vpcEvent   syscall.Handle
	stopEvent  syscall.Handle
	closeOnce  sync.Once
	doneCh     chan struct{}
	onEvent    func(VPCEvent)
}

// StartVPCEventWatcher 启动硬件事件监听线程；驱动不支持时返回错误，调用方可安全回退定时轮询。
func StartVPCEventWatcher(onEvent func(VPCEvent)) (*VPCEventWatcher, error) {
	if onEvent == nil {
		return nil, fmt.Errorf("onEvent 回调不能为空")
	}
	hDrv, err := openEnergyDrv()
	if err != nil {
		return nil, err
	}

	hVpcEv, _, evErr := procCreateEventW.Call(0, 0, 0, 0) // 自动重置事件
	if hVpcEv == 0 {
		syscall.CloseHandle(hDrv)
		return nil, fmt.Errorf("创建硬件事件句柄失败: %w", evErr)
	}
	hStopEv, _, stopErr := procCreateEventW.Call(0, 1, 0, 0) // 手动重置停止事件
	if hStopEv == 0 {
		syscall.CloseHandle(syscall.Handle(hVpcEv))
		syscall.CloseHandle(hDrv)
		return nil, fmt.Errorf("创建停止事件句柄失败: %w", stopErr)
	}

	// 向 EnergyDrv 注册事件句柄（64 位下传入 8 字节句柄值）
	var regHandle uintptr = hVpcEv
	var bytesReturned uint32
	if err := syscall.DeviceIoControl(
		hDrv,
		ioctlEnergyRegisterEvent3,
		(*byte)(unsafe.Pointer(&regHandle)),
		uint32(unsafe.Sizeof(regHandle)),
		nil,
		0,
		&bytesReturned,
		nil,
	); err != nil {
		syscall.CloseHandle(syscall.Handle(hStopEv))
		syscall.CloseHandle(syscall.Handle(hVpcEv))
		syscall.CloseHandle(hDrv)
		return nil, fmt.Errorf("向 EnergyDrv 注册异步事件失败: %w", err)
	}

	w := &VPCEventWatcher{
		drvHandle: hDrv,
		vpcEvent:  syscall.Handle(hVpcEv),
		stopEvent: syscall.Handle(hStopEv),
		doneCh:    make(chan struct{}),
		onEvent:   onEvent,
	}
	go w.loop()
	return w, nil
}

func (w *VPCEventWatcher) loop() {
	defer close(w.doneCh)
	handles := [2]syscall.Handle{w.stopEvent, w.vpcEvent}
	for {
		ret, _, _ := procWaitForMultipleObjects.Call(
			2,
			uintptr(unsafe.Pointer(&handles[0])),
			0,
			waitInfinite,
		)
		if ret == waitObject0 {
			// stopEvent 触发
			return
		}
		if ret != waitObject0+1 {
			return
		}
		var mask uint32
		var bytesReturned uint32
		err := syscall.DeviceIoControl(
			w.drvHandle,
			ioctlEnergyGetEvent3,
			nil,
			0,
			(*byte)(unsafe.Pointer(&mask)),
			uint32(unsafe.Sizeof(mask)),
			&bytesReturned,
			nil,
		)
		if err != nil {
			continue
		}
		if mask != 0 {
			w.onEvent(parseVPCEventMask(mask))
		}
	}
}

// Stop 优雅注销并关闭事件监听。
func (w *VPCEventWatcher) Stop() {
	if w == nil {
		return
	}
	w.closeOnce.Do(func() {
		procSetEvent.Call(uintptr(w.stopEvent))
		<-w.doneCh
		// 通知驱动注销（传 0 句柄，容错忽略错误）
		var zero uintptr
		var ret uint32
		_ = syscall.DeviceIoControl(
			w.drvHandle,
			ioctlEnergyRegisterEvent3,
			(*byte)(unsafe.Pointer(&zero)),
			uint32(unsafe.Sizeof(zero)),
			nil,
			0,
			&ret,
			nil,
		)
		syscall.CloseHandle(w.stopEvent)
		syscall.CloseHandle(w.vpcEvent)
		syscall.CloseHandle(w.drvHandle)
	})
}
