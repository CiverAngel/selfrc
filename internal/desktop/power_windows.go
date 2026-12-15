//go:build windows

package desktop

import (
	"unsafe"

	"selfrc/internal/winapi"
)

var procGetSystemPowerStatus = winapi.NewProc("kernel32.dll", "GetSystemPowerStatus")

// systemPowerStatus is SYSTEM_POWER_STATUS.
type systemPowerStatus struct {
	ACLineStatus        byte
	BatteryFlag         byte
	BatteryLifePercent  byte
	SystemStatusFlag    byte
	BatteryLifeTime     uint32
	BatteryFullLifeTime uint32
}

// Battery reports a laptop's charge; ok is false on a computer without one.
func Battery() (level int, charging, ok bool) {
	var s systemPowerStatus
	if procGetSystemPowerStatus.Call(uintptr(unsafe.Pointer(&s))) == 0 {
		return 0, false, false
	}
	const noBattery, unknown, flagCharging = 128, 255, 8
	if s.BatteryFlag == unknown || s.BatteryFlag&noBattery != 0 || s.BatteryLifePercent > 100 {
		return 0, false, false
	}
	return int(s.BatteryLifePercent), s.BatteryFlag&flagCharging != 0, true
}
