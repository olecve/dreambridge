package sysstat

import "testing"

func TestParsePmset(t *testing.T) {
	cases := map[string]Power{
		"Now drawing from 'Battery Power'\n -InternalBattery-0 (id=123)\t85%; discharging; 3:10 remaining present: true": {Known: true, OnBattery: true, Percent: 85},
		"Now drawing from 'AC Power'\n -InternalBattery-0 (id=123)\t100%; charged; 0:00 remaining present: true":         {Known: true, Percent: 100},
		"Now drawing from 'AC Power'\n": {Known: true, Percent: -1},
		"something else":                {Percent: -1},
	}
	for in, want := range cases {
		if got := parsePmset(in); got != want {
			t.Errorf("parsePmset(%q) = %+v, want %+v", in, got, want)
		}
	}
}
