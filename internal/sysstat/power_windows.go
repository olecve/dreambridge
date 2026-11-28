package sysstat

import "unsafe"

var procGetSystemPowerStatus = kernel32.NewProc("GetSystemPowerStatus")

type systemPowerStatus struct {
	ACLineStatus        byte // 0 battery, 1 AC, 255 unknown
	BatteryFlag         byte // 128: no battery
	BatteryLifePercent  byte // 0-100, 255 unknown
	SystemStatusFlag    byte
	BatteryLifeTime     uint32
	BatteryFullLifeTime uint32
}

func readPower() Power {
	var s systemPowerStatus
	if r, _, _ := procGetSystemPowerStatus.Call(uintptr(unsafe.Pointer(&s))); r == 0 {
		return Power{Percent: -1}
	}
	if s.ACLineStatus == 255 || s.BatteryFlag == 128 {
		return Power{Percent: -1}
	}
	p := Power{Known: true, OnBattery: s.ACLineStatus == 0, Percent: -1}
	if s.BatteryLifePercent <= 100 {
		p.Percent = int(s.BatteryLifePercent)
	}
	return p
}
