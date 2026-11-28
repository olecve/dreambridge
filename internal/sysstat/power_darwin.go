package sysstat

import (
	"regexp"
	"strconv"
	"strings"
)

var batteryPercent = regexp.MustCompile(`(\d+)%`)

func readPower() Power {
	out, err := run("pmset", "-g", "batt")
	if err != nil {
		return Power{Percent: -1}
	}
	return parsePmset(string(out))
}

// parsePmset reads "Now drawing from 'Battery Power'" and the percentage.
func parsePmset(out string) Power {
	p := Power{Percent: -1}
	switch {
	case strings.Contains(out, "'Battery Power'"):
		p.Known, p.OnBattery = true, true
	case strings.Contains(out, "'AC Power'"):
		p.Known = true
	default:
		return p
	}
	if m := batteryPercent.FindStringSubmatch(out); m != nil {
		p.Percent, _ = strconv.Atoi(m[1])
	} else if !p.OnBattery {
		p.Known = true // a desktop Mac on AC without a battery
	}
	return p
}
