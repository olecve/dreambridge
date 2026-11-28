package sysstat

// Power is the computer's power source.
type Power struct {
	Known     bool // false on desktops and when it cannot be read
	OnBattery bool
	Percent   int // battery charge, -1 if unknown
}

// ReadPower reports whether the computer runs on battery. A laptop GPU at
// full load can draw more power than the battery delivers.
func ReadPower() Power { return readPower() }
