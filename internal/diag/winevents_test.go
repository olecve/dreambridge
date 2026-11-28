package diag

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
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
<Event xmlns='http://schemas.microsoft.com/win/2004/08/events/event'><System><Provider Name='Microsoft-Windows-Something-Else'/><EventID>1001</EventID><Level>4</Level><TimeCreated SystemTime='2026-11-28T12:00:00Z'/></System></Event>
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
		"Microsoft-Windows-Kernel-Power 41 0":              {EventUncleanRestart, true, "no stop code was recorded: a power cut, a hard reset, a hang"},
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
	if w := systemEventQuery(7, true); !strings.Contains(w, "WHEA-Logger'] and Level=3") || strings.Contains(w, "EventID=41") {
		t.Errorf("warnings query: %s", w)
	}
	q := systemEventQuery(7, false)
	for _, want := range []string{"Microsoft-Windows-WHEA-Logger'] and (Level=1 or Level=2)", "EventID=41", "Microsoft-Windows-WER-SystemErrorReporting'] and EventID=1001", "EventID=4101", "EventID=6008", "604800000"} {
		if !strings.Contains(q, want) {
			t.Errorf("query lacks %q: %s", want, q)
		}
	}
}

func TestEventsMatchRuns(t *testing.T) {
	dir := t.TempDir()
	at := func(h, m int) time.Time { return time.Date(2026, 11, 28, h, m, 0, 0, time.Local) }
	ev := func(provider string, id, level int, tm time.Time, data map[string]string) SystemEvent {
		if data == nil {
			data = map[string]string{}
		}
		return SystemEvent{Time: tm, Provider: provider, ID: id, Level: level, Data: data}
	}
	// 10:00 a clean run with a driver reset during it. 14:00 a run that
	// crashed at 14:20 during a generation; the laptop came back at 14:23.
	// 18:00 another restart, without dreambridge: it belongs to no run.
	clean := writeLog(t, dir, "dreambridge-20261128-100000.log", started, `time=10:30:00 level=INFO msg="dreambridge stopped"`)
	os.Chtimes(clean, at(10, 30), at(10, 30))
	crashed := writeLog(t, dir, "dreambridge-20261128-140000.log", started,
		`time=14:00:01 level=INFO msg="model in use" engine=sdserver model=m.gguf mode=normal gpu=default`,
		`time=14:19:00 level=INFO msg="generation started" id=r1`)
	os.Chtimes(crashed, at(14, 20), at(14, 20))
	reset := ev(providerDisplay, 4101, 3, at(10, 15), nil)
	reset.Values = []string{"amdkmdag"}
	events := []SystemEvent{
		ev(providerKernelPower, 41, 1, at(18, 5), map[string]string{"BugcheckCode": "0"}),
		ev(providerKernelPower, 41, 1, at(14, 23), map[string]string{"BugcheckCode": "0"}),
		ev(providerWHEA, 18, 2, at(14, 23), map[string]string{"ErrorType": "Bus/Interconnect Error"}),
		ev(providerEventLog, 6008, 2, at(14, 23), nil),
		reset,
	}
	a := AnalyzeLogsWith(dir, "", events, at(19, 0))
	if len(a.Events) != 5 {
		t.Fatalf("all events: %d", len(a.Events))
	}
	crash, ok := a.Runs[0], a.Runs[1]
	if len(crash.Events) != 3 {
		t.Fatalf("crashed run's events: %+v", crash.Events)
	}
	for _, e := range crash.Events {
		if e.Time.Equal(at(18, 5)) {
			t.Fatal("the later restart was matched to the crash")
		}
	}
	if len(ok.Events) != 1 || ok.Events[0].Kind() != EventDriverReset {
		t.Fatalf("clean run's events: %+v", ok.Events)
	}
	text := a.Text()
	for _, want := range []string{
		"    Windows: Nov 28 14:23:00  WHEA-Logger 18: a fatal hardware error",
		"    Windows: Nov 28 10:15:00  Display 4101: amdkmdag stopped responding",
		"Windows crash records of the last 14 days (newest first):",
		"  Nov 28 18:05:00  Kernel-Power 41:",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q:\n%s", want, text)
		}
	}
	if s := a.Section(); !strings.Contains(strings.Join(s.Lines, "\n"), "Windows crash records") {
		t.Errorf("report section lacks the records")
	}
	f := a.Findings[0]
	if !strings.Contains(f.Text, "at the start of a generation") || !strings.Contains(f.Text, "Windows logged: WHEA-Logger 18: a fatal hardware error") ||
		!strings.Contains(f.Hint, "undervolt") {
		t.Fatalf("finding %+v", f)
	}
}

func TestEventLinesError(t *testing.T) {
	title, lines := Analysis{EventsErr: "wevtutil: exit status 5"}.EventLines()
	if title == "" || len(lines) != 1 || !strings.Contains(lines[0], "cannot read the event log: wevtutil: exit status 5") {
		t.Fatalf("%q %v", title, lines)
	}
}

func TestEventPatterns(t *testing.T) {
	at := func(d, h int) time.Time { return time.Date(2026, 11, d, h, 0, 0, 0, time.Local) }
	whea := func(tm time.Time) SystemEvent {
		return SystemEvent{Time: tm, Provider: providerWHEA, ID: 18, Level: 2, Data: map[string]string{}}
	}
	power := func(tm time.Time) SystemEvent {
		return SystemEvent{Time: tm, Provider: providerKernelPower, ID: 41, Level: 1, Data: map[string]string{"BugcheckCode": "0"}}
	}
	crash := func(tm time.Time, evs ...SystemEvent) RunSummary {
		return RunSummary{Started: tm, EndKnown: true, Events: evs}
	}
	// Two crashes, each with a fatal hardware error and the power record
	// of the restart: the hardware error is the cause.
	runs := []RunSummary{
		crash(at(27, 10), whea(at(27, 11)), power(at(27, 11))),
		crash(at(26, 10), whea(at(26, 11)), power(at(26, 11))),
	}
	// A clean run on the evening of the 27th: after it, dreambridge did not
	// run until the restart on the 28th.
	runs = append([]RunSummary{{Started: at(27, 20), EndKnown: true, Clean: true}}, runs...)
	all := []SystemEvent{power(at(28, 9)), whea(at(27, 11)), power(at(27, 11)), whea(at(26, 11)), power(at(26, 11))}
	fs := fmt.Sprint(eventFindings(runs, all))
	if !strings.Contains(fs, "Windows' records of all 2 recorded crashes point at a hardware error (WHEA).") {
		t.Errorf("no hardware pattern: %s", fs)
	}
	// The 28th's restart has no run: it happened without dreambridge.
	if !strings.Contains(fs, "Windows restarted unexpectedly once in the last 14 days while dreambridge was not running.") {
		t.Errorf("no outside restart: %s", fs)
	}
	// Different causes are listed, not blamed.
	runs[2] = crash(at(26, 10), power(at(26, 11)))
	fs = fmt.Sprint(eventFindings(runs, nil))
	if !strings.Contains(fs, "point at different causes: a hardware error (WHEA): 1; unclean restarts without a recorded stop code") {
		t.Errorf("mixed causes: %s", fs)
	}
	// One recorded crash is no pattern.
	if fs := eventFindings(runs[:2], nil); len(fs) != 0 {
		t.Errorf("pattern from one crash: %+v", fs)
	}
}

func TestCrashCause(t *testing.T) {
	bs := func(code string) SystemEvent {
		return SystemEvent{Provider: providerKernelPower, ID: 41, Level: 1, Data: map[string]string{"BugcheckCode": code}}
	}
	reset := SystemEvent{Provider: providerDisplay, ID: 4101, Level: 3, Data: map[string]string{}}
	for _, tc := range []struct {
		evs  []SystemEvent
		want string
	}{
		{nil, ""},
		{[]SystemEvent{bs("0")}, causeUnclean},
		{[]SystemEvent{bs("278")}, causeDriver},       // 0x116
		{[]SystemEvent{bs("292")}, causeHardware},     // 0x124
		{[]SystemEvent{bs("80")}, causeBlueScreen},    // 0x50
		{[]SystemEvent{reset, bs("0")}, causeUnclean}, // a recovered reset is context, not the cause
		{[]SystemEvent{reset}, ""},
		{[]SystemEvent{reset, bs("239")}, causeBlueScreen}, // 0xef after a recovered reset
	} {
		if got := crashCause(tc.evs); got != tc.want {
			t.Errorf("%+v: %q, want %q", tc.evs, got, tc.want)
		}
	}
}

func TestOutsideRestartsCountedOnce(t *testing.T) {
	at := func(d, h, m int) time.Time { return time.Date(2026, 11, d, h, m, 0, 0, time.Local) }
	rec := func(provider string, id int, tm time.Time, data map[string]string) SystemEvent {
		if data == nil {
			data = map[string]string{}
		}
		return SystemEvent{Time: tm, Provider: provider, ID: id, Level: 1, Data: data}
	}
	runs := []RunSummary{{Started: at(26, 8, 0), EndKnown: true, Clean: true}}
	events := []SystemEvent{
		// A blue screen leaves two records at the same boot: one restart.
		rec(providerKernelPower, 41, at(27, 9, 0), map[string]string{"BugcheckCode": "278"}),
		rec(providerBugCheck, 1001, at(27, 9, 1), map[string]string{"param1": "0x00000116 (0x0)"}),
		// A restart recorded only as 6008.
		rec(providerEventLog, 6008, at(28, 9, 0), nil),
		// Before the oldest kept log: dreambridge may have run then.
		rec(providerKernelPower, 41, at(25, 9, 0), map[string]string{"BugcheckCode": "0"}),
	}
	fs := fmt.Sprint(eventFindings(runs, events))
	if !strings.Contains(fs, "restarted unexpectedly 2 times") {
		t.Fatalf("findings %s", fs)
	}
}

func TestRestartFollowsTheCrash(t *testing.T) {
	end := time.Date(2026, 11, 24, 14, 20, 0, 0, time.Local) // the log's last write
	unexpected := func(boot time.Time, values ...string) restart {
		e := SystemEvent{Time: boot, Provider: providerEventLog, ID: 6008, Level: 2, Values: values, Data: map[string]string{}}
		return restart{Time: boot, Events: []SystemEvent{e}}
	}
	power := func(boot time.Time) restart {
		e := SystemEvent{Time: boot, Provider: providerKernelPower, ID: 41, Level: 1, Data: map[string]string{"BugcheckCode": "0"}}
		return restart{Time: boot, Events: []SystemEvent{e}}
	}
	for _, tc := range []struct {
		name string
		rs   restart
		want bool
	}{
		{"6008 time at the end (US format, with direction marks)", unexpected(end.Add(3*time.Hour), "‎2:21:10 PM", "‎11/24/2026"), true},
		{"6008 time at the end (European format)", unexpected(end.Add(time.Hour), "14:21:10", "24.11.2026"), true},
		{"6008 time a day later: a crash during a game", unexpected(end.Add(25*time.Hour), "3:40:00 PM", "11/25/2026"), false},
		{"no 6008, back within minutes", power(end.Add(3 * time.Minute)), true},
		{"no 6008, back a day later", power(end.Add(24 * time.Hour)), false},
	} {
		if got := tc.rs.follows(end); got != tc.want {
			t.Errorf("%s: %v, want %v (times %v)", tc.name, got, tc.want, shutdownTimes(tc.rs.Events[0]))
		}
	}
}

func TestKilledRunDoesNotTakeALaterCrash(t *testing.T) {
	dir := t.TempDir()
	// Killed on Monday; Windows crashed on Tuesday, during a game, before
	// dreambridge ran again.
	killed := writeLog(t, dir, "dreambridge-20261123-100000.log", started,
		`time=10:00:01 level=INFO msg="model in use" engine=sdserver model=m.gguf mode=normal gpu=default`)
	end := time.Date(2026, 11, 23, 11, 0, 0, 0, time.Local)
	os.Chtimes(killed, end, end)
	boot := time.Date(2026, 11, 24, 18, 5, 0, 0, time.Local)
	events := []SystemEvent{
		{Time: boot, Provider: providerKernelPower, ID: 41, Level: 1, Data: map[string]string{"BugcheckCode": "0"}},
		{Time: boot, Provider: providerEventLog, ID: 6008, Level: 2, Values: []string{"6:01:00 PM", "11/24/2026"}, Data: map[string]string{}},
	}
	a := AnalyzeLogsWith(dir, "", events, boot.Add(time.Hour))
	if len(a.Runs[0].Events) != 0 {
		t.Fatalf("Tuesday's crash was matched to Monday's run: %+v", a.Runs[0].Events)
	}
	if strings.Contains(a.Findings[0].Text, "Windows logged") {
		t.Fatalf("finding %+v", a.Findings[0])
	}
}

func TestToolError(t *testing.T) {
	// A tool that writes an error and fails, like wevtutil with a bad query.
	name, args := "sh", []string{"-c", "echo 'The specified query is invalid.' >&2; exit 15"}
	if runtime.GOOS == "windows" {
		name, args = "cmd", []string{"/c", "echo The specified query is invalid. 1>&2 & exit 15"}
	}
	ctx := context.Background()
	_, err := exec.CommandContext(ctx, name, args...).Output()
	got := toolError("wevtutil", ctx, err).Error()
	if !strings.Contains(got, "wevtutil: The specified query is invalid.") || !strings.Contains(got, "15") {
		t.Fatalf("%q", got)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer cancel()
	<-ctx.Done()
	if got := toolError("wevtutil", ctx, ctx.Err()).Error(); !strings.Contains(got, "did not answer in time") {
		t.Fatalf("%q", got)
	}
}

func TestQuickSecondCrashIsASeparateRestart(t *testing.T) {
	at := func(m int) time.Time { return time.Date(2026, 11, 28, 14, m, 0, 0, time.Local) }
	k41 := func(tm time.Time, code string) SystemEvent {
		return SystemEvent{Time: tm, Provider: providerKernelPower, ID: 41, Level: 1, Data: map[string]string{"BugcheckCode": code}}
	}
	six := SystemEvent{Time: at(0), Provider: providerEventLog, ID: 6008, Level: 2, Data: map[string]string{}}
	// Boot at 14:00 after a crash, crashed again, boot at 14:04.
	rs := restarts([]SystemEvent{k41(at(4), "278"), k41(at(0), "0"), six})
	if len(rs) != 2 || len(rs[0].Events) != 2 || len(rs[1].Events) != 1 || rs[1].Events[0].Data["BugcheckCode"] != "278" {
		t.Fatalf("restarts %+v", rs)
	}
}

func TestNextRunsResetStaysWithIt(t *testing.T) {
	dir := t.TempDir()
	at := func(h, m int) time.Time { return time.Date(2026, 11, 28, h, m, 0, 0, time.Local) }
	crashed := writeLog(t, dir, "dreambridge-20261128-140000.log", started,
		`time=14:00:01 level=INFO msg="model in use" engine=sdserver model=m.gguf mode=normal gpu=default`)
	os.Chtimes(crashed, at(14, 20), at(14, 20))
	// The laptop came back at 14:23; dreambridge ran again from 14:25, and
	// the driver reset at 14:27 during that run.
	writeLog(t, dir, "dreambridge-20261128-142500.log", started)
	reset := SystemEvent{Time: at(14, 27), Provider: providerDisplay, ID: 4101, Level: 3, Values: []string{"amdkmdag"}, Data: map[string]string{}}
	power := SystemEvent{Time: at(14, 23), Provider: providerKernelPower, ID: 41, Level: 1, Data: map[string]string{"BugcheckCode": "0"}}
	a := AnalyzeLogsWith(dir, "", []SystemEvent{reset, power}, at(14, 30))
	crash, next := a.Runs[1], a.Runs[0]
	if len(crash.Events) != 1 || crash.Events[0].Kind() != EventUncleanRestart {
		t.Fatalf("crashed run: %+v", crash.Events)
	}
	if len(next.Events) != 1 || next.Events[0].Kind() != EventDriverReset {
		t.Fatalf("next run: %+v", next.Events)
	}
}

func TestDriverResetIsContext(t *testing.T) {
	dir := t.TempDir()
	at := func(h, m int) time.Time { return time.Date(2026, 11, 28, h, m, 0, 0, time.Local) }
	// A reset at 10:15, the computer went on, and the run was killed at 12:00.
	killed := writeLog(t, dir, "dreambridge-20261128-100000.log", started,
		`time=10:00:01 level=INFO msg="model in use" engine=sdserver model=m.gguf mode=normal gpu=default`)
	os.Chtimes(killed, at(12, 0), at(12, 0))
	reset := SystemEvent{Time: at(10, 15), Provider: providerDisplay, ID: 4101, Level: 3, Values: []string{"amdkmdag"}, Data: map[string]string{}}
	a := AnalyzeLogsWith(dir, "", []SystemEvent{reset}, at(13, 0))
	f := a.Findings[0]
	if strings.Contains(f.Text, "Windows logged") || !strings.Contains(f.Text, "During the run, Windows reset the GPU driver once (Display 4101).") ||
		strings.Contains(f.Hint, "reinstall") {
		t.Fatalf("finding %+v", f)
	}
}

func TestGameCrashAfterKilledRunCountsAsOutside(t *testing.T) {
	at := func(d, h int) time.Time { return time.Date(2026, 11, d, h, 0, 0, 0, time.Local) }
	// Killed on Monday the 23rd at 11:00; on Tuesday Windows went down at
	// 18:00 during a game and came back at 18:05.
	runs := []RunSummary{{Started: at(23, 10), End: at(23, 11), EndKnown: true}}
	boot := at(24, 18).Add(5 * time.Minute)
	events := []SystemEvent{
		{Time: boot, Provider: providerKernelPower, ID: 41, Level: 1, Data: map[string]string{"BugcheckCode": "0"}},
		{Time: boot, Provider: providerEventLog, ID: 6008, Level: 2, Values: []string{"6:00:00 PM", "11/24/2026"}, Data: map[string]string{}},
	}
	if fs := fmt.Sprint(eventFindings(runs, events)); !strings.Contains(fs, "restarted unexpectedly once") {
		t.Fatalf("not counted: %s", fs)
	}
	// Without the 6008 time, the boot after the killed run is not enough.
	if fs := fmt.Sprint(eventFindings(runs, events[:1])); strings.Contains(fs, "restarted unexpectedly") {
		t.Fatalf("counted without the shutdown time: %s", fs)
	}
	// A 6008 time inside the run: dreambridge may have crashed.
	events[1].Values = []string{"11:02:00 AM", "11/23/2026"}
	if fs := fmt.Sprint(eventFindings(runs, events)); strings.Contains(fs, "restarted unexpectedly") {
		t.Fatalf("counted a crash during the run: %s", fs)
	}
}
