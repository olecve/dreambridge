package diag

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"
)

// Windows records why the computer crashed or restarted in its System event
// log. These records tell an unclean restart from a blue screen, a hardware error
// or a GPU driver reset, which dreambridge's own log cannot.

// SystemEvent is one crash-related record from the Windows System log.
type SystemEvent struct {
	Time     time.Time
	Provider string // for example "Microsoft-Windows-Kernel-Power"
	ID       int
	Level    int               // 1 critical, 2 error, 3 warning, 4 information
	Data     map[string]string // named event data
	Values   []string          // unnamed event data, in order
}

// EventKind groups system events by what they say about a crash.
type EventKind int

const (
	EventOther          EventKind = iota
	EventUncleanRestart           // Kernel-Power 41 without a recorded stop code
	EventBlueScreen               // a bug check (blue screen)
	EventHardware                 // WHEA-Logger: the CPU, GPU or bus reported an error
	EventDriverReset              // Display 4101: the GPU driver stopped responding
	EventUnexpected               // EventLog 6008: the previous shutdown was unexpected
)

const (
	providerKernelPower = "Microsoft-Windows-Kernel-Power"
	providerWHEA        = "Microsoft-Windows-WHEA-Logger"
	providerBugCheck    = "Microsoft-Windows-WER-SystemErrorReporting"
	providerDisplay     = "Display"
	providerEventLog    = "EventLog"
)

// Kind tells what the event says about a crash.
func (e SystemEvent) Kind() EventKind {
	switch {
	case e.Provider == providerKernelPower && e.ID == 41:
		if e.bugCheckCode() != 0 {
			return EventBlueScreen
		}
		return EventUncleanRestart
	case e.Provider == providerBugCheck && e.ID == 1001:
		return EventBlueScreen
	case e.Provider == providerWHEA:
		return EventHardware
	case e.Provider == providerDisplay && e.ID == 4101:
		return EventDriverReset
	case e.Provider == providerEventLog && e.ID == 6008:
		return EventUnexpected
	}
	return EventOther
}

// Fatal reports whether the event is a crash rather than a warning: a
// corrected hardware error, for example, is logged but not fatal.
func (e SystemEvent) Fatal() bool {
	switch e.Kind() {
	case EventUncleanRestart, EventBlueScreen, EventUnexpected:
		return true
	case EventHardware:
		return e.Level <= 2 // critical or error; warnings are corrected errors
	}
	return false
}

// bugCheckCode is the blue screen's stop code, or 0. Kernel-Power 41 gives
// it in decimal; BugCheck 1001 starts its first value with it in hex.
func (e SystemEvent) bugCheckCode() uint64 {
	if v := e.Data["BugcheckCode"]; v != "" {
		n, _ := strconv.ParseUint(strings.TrimSpace(v), 0, 64)
		return n
	}
	for _, v := range append([]string{e.Data["param1"]}, e.Values...) {
		f := strings.Fields(v)
		if len(f) > 0 && strings.HasPrefix(strings.ToLower(f[0]), "0x") {
			n, err := strconv.ParseUint(f[0][2:], 16, 64)
			if err == nil {
				return n
			}
		}
	}
	return 0
}

// bugChecks names the stop codes that point at the GPU, its driver, power
// or hardware.
var bugChecks = map[uint64]string{
	0x116: "VIDEO_TDR_FAILURE: the GPU driver stopped responding and could not be reset",
	0x117: "VIDEO_TDR_TIMEOUT_DETECTED: the GPU driver stopped responding",
	0x10e: "VIDEO_MEMORY_MANAGEMENT_INTERNAL: the GPU driver's memory management failed",
	0x119: "VIDEO_SCHEDULER_INTERNAL_ERROR: the GPU scheduler failed",
	0x124: "WHEA_UNCORRECTABLE_ERROR: the hardware reported a fatal error",
	0x9f:  "DRIVER_POWER_STATE_FAILURE: a driver failed a power state change",
	0x133: "DPC_WATCHDOG_VIOLATION: a driver did not respond in time",
	0xd1:  "DRIVER_IRQL_NOT_LESS_OR_EQUAL: a driver accessed invalid memory",
	0x3b:  "SYSTEM_SERVICE_EXCEPTION",
	0x1e:  "KMODE_EXCEPTION_NOT_HANDLED",
	0x50:  "PAGE_FAULT_IN_NONPAGED_AREA",
	0xa:   "IRQL_NOT_LESS_OR_EQUAL",
	0xef:  "CRITICAL_PROCESS_DIED",
}

// Describe says what the event means, in one sentence.
func (e SystemEvent) Describe() string {
	switch e.Kind() {
	case EventUncleanRestart:
		return "Kernel-Power 41: Windows restarted without shutting down cleanly, and no stop code was recorded: a power cut, a hard reset, a hang, or a blue screen Windows could not save."
	case EventBlueScreen:
		code := e.bugCheckCode()
		name := bugChecks[code]
		if name == "" {
			name = "see the minidump in C:\\Windows\\Minidump"
		}
		return fmt.Sprintf("Blue screen (stop code 0x%x): %s.", code, name)
	case EventHardware:
		s := fmt.Sprintf("WHEA-Logger %d: ", e.ID)
		if e.Fatal() {
			s += "a fatal hardware error"
		} else {
			s += "a corrected hardware error"
		}
		var parts []string
		for _, k := range []string{"ErrorSource", "ErrorType", "PrimaryDeviceName", "DeviceName", "Component"} {
			if v := strings.TrimSpace(e.Data[k]); v != "" {
				parts = append(parts, k+" "+v)
			}
		}
		if len(parts) > 0 {
			s += " (" + strings.Join(parts, ", ") + ")"
		}
		return s + "."
	case EventDriverReset:
		driver := "the display driver"
		if len(e.Values) > 0 && strings.TrimSpace(e.Values[0]) != "" {
			driver = strings.TrimSpace(e.Values[0])
		}
		return fmt.Sprintf("Display 4101: %s stopped responding and Windows reset it.", driver)
	case EventUnexpected:
		return "EventLog 6008: the previous shutdown was unexpected."
	}
	return fmt.Sprintf("%s %d.", e.Provider, e.ID)
}

// Line is the event's local time and description.
func (e SystemEvent) Line() string {
	return e.Time.Local().Format("Jan 2 15:04:05") + "  " + e.Describe()
}

// Hint says what to try, given what the event shows.
func (e SystemEvent) Hint() string {
	switch e.Kind() {
	case EventUncleanRestart:
		return "If the computer switched off or restarted at once, power or heat is likely: try a lower-power mode (for example Silent), remove any undervolt or overclock, and use the charger. To catch a blue screen that may have flashed by, turn off \"Automatically restart\" (System, Advanced system settings, Startup and Recovery) and read its stop code next time."
	case EventBlueScreen:
		switch e.bugCheckCode() {
		case 0x116, 0x117, 0x10e, 0x119:
			return "The GPU driver crashed: do a clean driver reinstall (AMD Cleanup Utility or DDU), or try an older driver or the laptop maker's own."
		case 0x124:
			return "A fatal hardware error: often unstable power, heat or an undervolt. Remove any undervolt or overclock, try a lower-power mode, and check temperatures."
		}
		return "A blue screen: the stop code and the minidump in C:\\Windows\\Minidump name the cause; a driver update or a clean reinstall often helps."
	case EventHardware:
		return "The CPU, GPU or PCIe bus reported an error: often unstable power, heat or an undervolt. Remove any undervolt or overclock, try a lower-power mode, and check temperatures."
	case EventDriverReset:
		return "The GPU took too long and Windows reset its driver: try safe mode or a smaller image, and a clean driver reinstall."
	}
	return ""
}

// systemEventQuery selects the crash records of the last days, or with
// warnings, the corrected hardware errors. They are read apart: a machine
// can log hundreds of corrected errors, which must not use up the limit
// and hide a blue screen.
func systemEventQuery(days int, warnings bool) string {
	window := fmt.Sprintf("TimeCreated[timediff(@SystemTime) <= %d]", int64(days)*24*3600*1000)
	if warnings {
		return fmt.Sprintf("*[System[Provider[@Name='%s'] and Level=3 and %s]]", providerWHEA, window)
	}
	return fmt.Sprintf("*[System[((Provider[@Name='%s'] and (Level=1 or Level=2)) or (Provider[@Name='%s'] and EventID=41) or "+
		"(Provider[@Name='%s'] and EventID=1001) or (Provider[@Name='%s'] and EventID=4101) or (Provider[@Name='%s'] and EventID=6008)) and %s]]",
		providerWHEA, providerKernelPower, providerBugCheck, providerDisplay, providerEventLog, window)
}

// ReadSystemEvents returns the crash-related records of the last days from
// the Windows System log, newest first. On other systems, or when the log
// cannot be read, it returns nil.
func ReadSystemEvents(ctx context.Context, days int) ([]SystemEvent, error) {
	if runtime.GOOS != "windows" {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var all []SystemEvent
	for _, q := range []struct {
		warnings bool
		limit    int
	}{{false, 200}, {true, 50}} {
		out, err := exec.CommandContext(ctx, "wevtutil", "qe", "System", "/q:"+systemEventQuery(days, q.warnings), "/f:xml", "/rd:true",
			fmt.Sprintf("/c:%d", q.limit)).Output()
		if err != nil {
			return nil, toolError("wevtutil", ctx, err)
		}
		evs, err := ParseSystemEvents(out)
		if err != nil {
			return nil, err
		}
		all = append(all, evs...)
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].Time.After(all[j].Time) })
	return all, nil
}

// toolError explains why a tool failed: a timeout, or its own message
// rather than only its exit status.
func toolError(name string, ctx context.Context, err error) error {
	if ctx.Err() == context.DeadlineExceeded {
		return fmt.Errorf("%s did not answer in time: %w", name, ctx.Err())
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if msg := strings.TrimSpace(string(toUTF8(ee.Stderr))); msg != "" {
			return fmt.Errorf("%s: %s (%v)", name, msg, err)
		}
	}
	return fmt.Errorf("%s: %w", name, err)
}

// ParseSystemEvents reads wevtutil's XML output: <Event> elements one after
// the other, without a root element. It accepts UTF-8 and UTF-16.
func ParseSystemEvents(data []byte) ([]SystemEvent, error) {
	data = toUTF8(data)
	dec := xml.NewDecoder(bytes.NewReader(data))
	var out []SystemEvent
	for {
		var raw struct {
			System struct {
				Provider struct {
					Name string `xml:"Name,attr"`
				}
				EventID     string
				Level       int
				TimeCreated struct {
					SystemTime string `xml:"SystemTime,attr"`
				}
			}
			EventData struct {
				Data []struct {
					Name  string `xml:"Name,attr"`
					Value string `xml:",chardata"`
				}
			}
		}
		err := dec.Decode(&raw)
		if err == io.EOF {
			break
		}
		if err != nil {
			return out, fmt.Errorf("event log output: %w", err)
		}
		e := SystemEvent{Provider: raw.System.Provider.Name, Level: raw.System.Level, Data: map[string]string{}}
		e.ID, _ = strconv.Atoi(strings.TrimSpace(raw.System.EventID))
		e.Time, _ = time.Parse(time.RFC3339Nano, raw.System.TimeCreated.SystemTime)
		for _, d := range raw.EventData.Data {
			if d.Name != "" {
				e.Data[d.Name] = d.Value
			} else {
				e.Values = append(e.Values, d.Value)
			}
		}
		if e.Kind() == EventOther {
			continue // not a crash record, even if the query let it through
		}
		out = append(out, e)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Time.After(out[j].Time) })
	return out, nil
}

// toUTF8 decodes UTF-16 (with or without a byte order mark), which some
// Windows tools write when their output is redirected.
func toUTF8(b []byte) []byte {
	little := bytes.HasPrefix(b, []byte{0xff, 0xfe})
	big := bytes.HasPrefix(b, []byte{0xfe, 0xff})
	if !little && !big && len(b) >= 4 && b[1] == 0 && b[3] == 0 {
		little = true // no mark, but ASCII as UTF-16LE
	}
	if !little && !big {
		if !utf8.Valid(b) {
			return []byte(strings.ToValidUTF8(string(b), "?"))
		}
		return b
	}
	if bytes.HasPrefix(b, []byte{0xff, 0xfe}) || bytes.HasPrefix(b, []byte{0xfe, 0xff}) {
		b = b[2:]
	}
	u := make([]uint16, len(b)/2)
	for i := range u {
		if little {
			u[i] = uint16(b[2*i]) | uint16(b[2*i+1])<<8
		} else {
			u[i] = uint16(b[2*i])<<8 | uint16(b[2*i+1])
		}
	}
	return []byte(string(utf16.Decode(u)))
}

// Crash causes that Windows records point at.
const (
	causeHardware   = "a hardware error (WHEA)"
	causeDriver     = "the GPU driver (a VIDEO_ blue screen)"
	causeBlueScreen = "a blue screen"
	causeUnclean    = "unclean restarts without a recorded stop code (a power cut, a hard reset, a hang, or an unsaved blue screen)"
)

// crashCause is what a crashed run's records point at, or "" without
// records. A hardware error outweighs the rest: it often causes them. A
// recorded stop code comes next. Driver resets the computer recovered from
// are not a cause: they may have been hours before the end.
func crashCause(evs []SystemEvent) string {
	has := func(ok func(SystemEvent) bool) bool {
		for _, e := range evs {
			if ok(e) {
				return true
			}
		}
		return false
	}
	switch {
	case has(func(e SystemEvent) bool {
		return e.Kind() == EventHardware && e.Fatal() || e.Kind() == EventBlueScreen && e.bugCheckCode() == 0x124
	}):
		return causeHardware
	case has(func(e SystemEvent) bool {
		c := e.bugCheckCode()
		return e.Kind() == EventBlueScreen && (c == 0x116 || c == 0x117 || c == 0x10e || c == 0x119)
	}):
		return causeDriver
	case has(func(e SystemEvent) bool { return e.Kind() == EventBlueScreen }):
		return causeBlueScreen
	case has(func(e SystemEvent) bool { return e.Kind() == EventUncleanRestart }):
		return causeUnclean
	}
	return ""
}

var causeHints = map[string]string{
	causeHardware:   "Hardware errors under load usually mean unstable power, heat or an undervolt: remove any undervolt or overclock, try a lower-power mode (for example Silent), check temperatures, and if it persists have the computer checked.",
	causeDriver:     "The GPU driver is the common factor: do a clean driver reinstall (AMD Cleanup Utility or DDU), or try an older driver or the laptop maker's own.",
	causeBlueScreen: "The stop codes and the minidumps in C:\\Windows\\Minidump name the cause; a driver update or a clean reinstall often helps.",
	causeUnclean:    "If the computer switches off or restarts at once, power or heat is likely: try a lower-power mode (for example Silent), remove any undervolt, use the charger, and if it persists have the computer checked. Turning off \"Automatically restart\" (System, Advanced system settings, Startup and Recovery) shows a blue screen's stop code if there is one.",
}

// eventFindings looks for patterns in the crash records: one cause in every
// recorded crash, and unexpected restarts while dreambridge did not run.
func eventFindings(runs []RunSummary, events []SystemEvent) []Finding {
	var out []Finding
	counts := map[string]int{}
	recorded := 0
	matched := map[time.Time]bool{}
	for _, r := range runs {
		for _, e := range r.Events {
			matched[e.Time] = true
		}
		if r.Current || r.Clean || !r.EndKnown {
			continue
		}
		if c := crashCause(r.Events); c != "" {
			counts[c]++
			recorded++
		}
	}
	if recorded >= 2 {
		for c, n := range counts {
			if n == recorded {
				out = append(out, Finding{SevProblem,
					fmt.Sprintf("Windows' records of all %d recorded crashes point at %s.", n, c), causeHints[c]})
			}
		}
		if len(out) == 0 {
			var parts []string
			for _, c := range []string{causeHardware, causeDriver, causeBlueScreen, causeUnclean} {
				if counts[c] > 0 {
					parts = append(parts, fmt.Sprintf("%s: %d", c, counts[c]))
				}
			}
			out = append(out, Finding{SevWarn, fmt.Sprintf("Windows' records of %d crashes point at different causes: %s.", recorded, strings.Join(parts, "; ")), ""})
		}
	}
	// Restarts while dreambridge surely did not run: the problem is not only
	// dreambridge's. Only within the kept logs, and not after a run that
	// ended abruptly, where the crash may have been dreambridge's.
	outside := 0
	for _, rs := range restarts(events) {
		if rs.matched(matched) || !notRunningAt(runs, rs) {
			continue
		}
		outside++
	}
	if outside > 0 {
		out = append(out, Finding{SevWarn,
			fmt.Sprintf("Windows restarted unexpectedly %s in the last %d days while dreambridge was not running.", times(outside), eventDays),
			"So it is not only dreambridge's load: a game or a stress test (for example FurMark) likely triggers it too, which points at the computer rather than this app."})
	}
	return out
}

// restart is one unexpected restart: the boot records Windows wrote for
// it, within minutes of each other.
type restart struct {
	Time   time.Time // the first record
	Events []SystemEvent
}

// has tells whether the restart already has a record like e.
func (rs restart) has(e SystemEvent) bool {
	for _, o := range rs.Events {
		if o.Provider == e.Provider && o.ID == e.ID {
			return true
		}
	}
	return false
}

func (rs restart) matched(m map[time.Time]bool) bool {
	for _, e := range rs.Events {
		if m[e.Time] {
			return true
		}
	}
	return false
}

// follows tells whether the restart came from a crash at end, the time a
// run's log was last written. EventLog 6008 records when the computer went
// down: it must be within minutes of end. Without it only the boot time is
// known, so the computer must have come back within two hours.
func (rs restart) follows(end time.Time) bool {
	var known bool
	for _, e := range rs.Events {
		if e.Kind() != EventUnexpected {
			continue
		}
		for _, t := range shutdownTimes(e) {
			known = true
			if d := t.Sub(end); d > -10*time.Minute && d < 10*time.Minute {
				return true
			}
		}
	}
	return !known && rs.Time.Sub(end) <= 2*time.Hour
}

// shutdownTimes reads the time of an unexpected shutdown from a 6008
// record: its first two values are the local time and date, in the
// system's format. Every reading of the common formats is returned, since
// day and month order cannot be told apart.
func shutdownTimes(e SystemEvent) []time.Time {
	if len(e.Values) < 2 {
		return nil
	}
	clean := func(s string) string {
		return strings.TrimSpace(strings.Map(func(r rune) rune {
			if r == '\u200e' || r == '\u200f' {
				return -1
			}
			return r
		}, s))
	}
	tm, date := clean(e.Values[0]), clean(e.Values[1])
	var out []time.Time
	for _, dl := range []string{"1/2/2006", "2/1/2006", "2.1.2006", "2006-01-02", "2006/1/2", "2-1-2006", "1-2-2006"} {
		for _, tl := range []string{"3:04:05 PM", "15:04:05", "15.04.05"} {
			if t, err := time.ParseInLocation(dl+" "+tl, date+" "+tm, time.Local); err == nil {
				out = append(out, t)
			}
		}
	}
	return out
}

// restarts groups boot records (Kernel-Power 41, blue screens, 6008, fatal
// hardware errors) into restarts, oldest first. Each boot writes each kind
// of record once, so a second record of a kind starts a new restart, even
// minutes later: the computer crashed again soon after starting.
func restarts(events []SystemEvent) []restart {
	var boots []SystemEvent
	for _, e := range events {
		if bootEvent(e) {
			boots = append(boots, e)
		}
	}
	sort.Slice(boots, func(i, j int) bool { return boots[i].Time.Before(boots[j].Time) })
	var out []restart
	for _, e := range boots {
		if n := len(out); n > 0 && e.Time.Sub(out[n-1].Time) <= 10*time.Minute && !out[n-1].has(e) {
			out[n-1].Events = append(out[n-1].Events, e)
			continue
		}
		out = append(out, restart{Time: e.Time, Events: []SystemEvent{e}})
	}
	return out
}

// notRunningAt tells whether the logs show that dreambridge was not running
// when the computer went down before the restart. A run that ended cleanly
// did not crash, so only runs that did not end cleanly count.
//
// With 6008's shutdown time, the crash must be after the oldest kept log
// and outside those runs (up to minutes after their last log line).
// Without it, only the boot time is known: the boot must be after the
// oldest kept log and not between such a run and the next one.
func notRunningAt(runs []RunSummary, rs restart) bool {
	if len(runs) == 0 {
		return false
	}
	oldest := runs[len(runs)-1].Started
	if crashes := rs.shutdownTimes(); len(crashes) > 0 {
		for _, t := range crashes {
			if !t.After(oldest) {
				return false
			}
			for _, r := range runs {
				if !r.Current && !r.Clean && !t.Before(r.Started) && !t.After(r.End.Add(10*time.Minute)) {
					return false
				}
			}
		}
		return true
	}
	if !rs.Time.After(oldest) {
		return false // older than the kept logs
	}
	for i, r := range runs { // newest first
		if r.Current || r.Clean {
			continue
		}
		next := time.Now()
		if i > 0 {
			next = runs[i-1].Started
		}
		if !rs.Time.Before(r.Started) && !rs.Time.After(next) {
			return false
		}
	}
	return true
}

// shutdownTimes are the readings of the restart's 6008 shutdown time that
// can be right: before the boot and at most 30 days earlier.
func (rs restart) shutdownTimes() []time.Time {
	var out []time.Time
	for _, e := range rs.Events {
		if e.Kind() != EventUnexpected {
			continue
		}
		for _, t := range shutdownTimes(e) {
			if !t.After(rs.Time) && rs.Time.Sub(t) <= 30*24*time.Hour {
				out = append(out, t)
			}
		}
	}
	return out
}

func times(n int) string {
	if n == 1 {
		return "once"
	}
	return fmt.Sprintf("%d times", n)
}
