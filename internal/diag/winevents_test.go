package diag

import (
	"strconv"
	"strings"
	"testing"
	"unicode/utf16"
)

// sampleEvents is wevtutil qe System /f:xml output, shortened: one record
// of each kind, oldest first, as wevtutil writes them without /rd.
const sampleEvents = `<Event xmlns='http://schemas.microsoft.com/win/2004/08/events/event'><System><Provider Name='Display'/><EventID Qualifiers='0'>4101</EventID><Level>3</Level><TimeCreated SystemTime='2026-11-28T13:24:58.1000000Z'/><Computer>LAPTOP</Computer></System><EventData><Data>amdkmdag</Data><Data></Data></EventData></Event>
<Event xmlns='http://schemas.microsoft.com/win/2004/08/events/event'><System><Provider Name='Microsoft-Windows-WHEA-Logger' Guid='{c26c4f3c-3f66-4e99-8f8a-39405cfed220}'/><EventID>18</EventID><Level>2</Level><TimeCreated SystemTime='2026-11-28T13:31:02.0000000Z'/></System><EventData><Data Name='ErrorSource'>3</Data><Data Name='ApicId'>0</Data><Data Name='ErrorType'>Bus/Interconnect Error</Data></EventData></Event>
<Event xmlns='http://schemas.microsoft.com/win/2004/08/events/event'><System><Provider Name='Microsoft-Windows-WHEA-Logger'/><EventID>17</EventID><Level>3</Level><TimeCreated SystemTime='2026-11-28T13:31:03.0000000Z'/></System><EventData><Data Name='ErrorSource'>4</Data><Data Name='PrimaryDeviceName'>PCI\VEN_1002&amp;DEV_73EF</Data></EventData></Event>
<Event xmlns='http://schemas.microsoft.com/win/2004/08/events/event'><System><Provider Name='EventLog'/><EventID Qualifiers='32768'>6008</EventID><Level>2</Level><TimeCreated SystemTime='2026-11-28T13:31:05.0000000Z'/></System><EventData><Data>3:25:01 PM</Data><Data>11/28/2026</Data></EventData></Event>
<Event xmlns='http://schemas.microsoft.com/win/2004/08/events/event'><System><Provider Name='Microsoft-Windows-Kernel-Power' Guid='{331c3b3a-2005-44c2-ac5e-77220c37d6b4}'/><EventID>41</EventID><Version>8</Version><Level>1</Level><TimeCreated SystemTime='2026-11-28T13:31:06.5000000Z'/></System><EventData><Data Name='BugcheckCode'>0</Data><Data Name='BugcheckParameter1'>0x0</Data><Data Name='PowerButtonTimestamp'>0</Data></EventData></Event>
<Event xmlns='http://schemas.microsoft.com/win/2004/08/events/event'><System><Provider Name='Microsoft-Windows-Kernel-Power'/><EventID>41</EventID><Level>1</Level><TimeCreated SystemTime='2026-11-27T09:00:00Z'/></System><EventData><Data Name='BugcheckCode'>278</Data></EventData></Event>
<Event xmlns='http://schemas.microsoft.com/win/2004/08/events/event'><System><Provider Name='Microsoft-Windows-WER-SystemErrorReporting'/><EventID Qualifiers='16384'>1001</EventID><Level>2</Level><TimeCreated SystemTime='2026-11-27T09:00:10Z'/></System><EventData><Data Name='param1'>0x00000124 (0x0000000000000000, 0xffffb00000001234, 0x00000000be000000, 0x00000000800400a1)</Data><Data Name='param2'>C:\Windows\Minidump\112726-9000-01.dmp</Data></EventData></Event>
`

func TestParseSystemEvents(t *testing.T) {
	evs, err := ParseSystemEvents([]byte(sampleEvents))
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 7 {
		t.Fatalf("%d events", len(evs))
	}
	for i := 1; i < len(evs); i++ {
		if evs[i].Time.After(evs[i-1].Time) {
			t.Fatalf("not newest first: %v after %v", evs[i].Time, evs[i-1].Time)
		}
	}
	type want struct {
		kind  EventKind
		fatal bool
		text  string
	}
	byID := map[string]want{
		"Microsoft-Windows-Kernel-Power 41 0":              {EventPowerLoss, true, "the power was cut or the computer hard-reset"},
		"Microsoft-Windows-Kernel-Power 41 278":            {EventBlueScreen, true, "stop code 0x116): VIDEO_TDR_FAILURE"},
		"Microsoft-Windows-WER-SystemErrorReporting 1001 ": {EventBlueScreen, true, "stop code 0x124): WHEA_UNCORRECTABLE_ERROR"},
		"Microsoft-Windows-WHEA-Logger 18 ":                {EventHardware, true, "a fatal hardware error (ErrorSource 3, ErrorType Bus/Interconnect Error)"},
		"Microsoft-Windows-WHEA-Logger 17 ":                {EventHardware, false, `a corrected hardware error (ErrorSource 4, PrimaryDeviceName PCI\VEN_1002&DEV_73EF)`},
		"Display 4101 ":                                    {EventDriverReset, false, "amdkmdag stopped responding and Windows reset it"},
		"EventLog 6008 ":                                   {EventUnexpected, true, "the previous shutdown was unexpected"},
	}
	for _, e := range evs {
		key := e.Provider + " " + strconv.Itoa(e.ID) + " " + e.Data["BugcheckCode"]
		w, ok := byID[key]
		if !ok {
			t.Fatalf("unexpected event %q", key)
		}
		if e.Kind() != w.kind || e.Fatal() != w.fatal || !strings.Contains(e.Describe(), w.text) {
			t.Errorf("%s: kind %d fatal %v %q", key, e.Kind(), e.Fatal(), e.Describe())
		}
		if e.Hint() == "" && e.Kind() != EventUnexpected {
			t.Errorf("%s: no hint", key)
		}
	}
	if evs[0].Time.Format("15:04:05.0") != "13:31:06.5" {
		t.Errorf("time %v", evs[0].Time)
	}
}

func TestParseSystemEventsUTF16(t *testing.T) {
	u := utf16.Encode([]rune(sampleEvents))
	b := []byte{0xff, 0xfe}
	for _, c := range u {
		b = append(b, byte(c), byte(c>>8))
	}
	evs, err := ParseSystemEvents(b)
	if err != nil || len(evs) != 7 {
		t.Fatalf("%d events, %v", len(evs), err)
	}
}

func TestParseSystemEventsEmpty(t *testing.T) {
	// wevtutil prints nothing when no record matches.
	if evs, err := ParseSystemEvents(nil); err != nil || len(evs) != 0 {
		t.Fatalf("%v %v", evs, err)
	}
}

func TestSystemEventQuery(t *testing.T) {
	q := systemEventQuery(7)
	for _, want := range []string{"Microsoft-Windows-WHEA-Logger", "EventID=41", "EventID=1001", "EventID=4101", "EventID=6008", "604800000"} {
		if !strings.Contains(q, want) {
			t.Errorf("query lacks %q: %s", want, q)
		}
	}
}
