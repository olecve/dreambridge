package diag

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Severity orders findings.
type Severity int

const (
	SevInfo Severity = iota
	SevWarn
	SevProblem
)

// Finding is one suspicious thing found in the logs or the live readings.
type Finding struct {
	Severity Severity
	Text     string
	Hint     string // what to do, or ""
}

// RunSummary describes one run of dreambridge from its log file.
type RunSummary struct {
	Path    string
	Started time.Time
	Current bool // the run that is going on now
	// Clean is true when the run logged "dreambridge stopped", its last
	// line. Logs of older versions count "shutting down" too.
	Clean bool
	// EndKnown is false for logs of versions before v0.0.6, which do not
	// always log their end: such a run is neither clean nor a crash.
	EndKnown bool
	Engine   string // last engine in use: "sdserver" or "fake"
	Model    string // last model in use
	// GPU is what ran the model, as logged: "none", "default" (usually the
	// dedicated GPU), "integrated", "cpu", "custom", or "" if not logged.
	GPU      string
	Mode     string // its GPU mode
	Done     int    // generations finished
	Failed   int    // generations failed
	Errors   []LoggedError
	LastStep string // "step 5 of 20" of the last generation that did not finish, or ""
	// InGeneration is true when the log ends inside a generation: started,
	// maybe with progress, without its end.
	InGeneration bool
	LastMonitor  string // attributes of the last monitor line
	// End is when the log was last written: when the run ended, or for an
	// abrupt end, shortly before.
	End time.Time
	// Events are the Windows crash records from this run and, after an
	// abrupt end, from the restart that followed.
	Events []SystemEvent
}

// LoggedError is an error from a log, with the hint logged with it. The
// hint can come from sd-server's output, which the log check cannot see.
type LoggedError struct {
	Text, Hint string
}

// Analysis is the result of reading the logs.
type Analysis struct {
	Runs     []RunSummary // newest first
	Findings []Finding    // most serious first
	// Events are the Windows crash records of the last days, newest first,
	// also those outside dreambridge's runs. EventsErr says why they could
	// not be read, or is "".
	Events    []SystemEvent
	EventsErr string
}

// eventDays is how far back Windows crash records are read.
const eventDays = 14

// AnalyzeLogs reads the newest run logs in dir (up to 10), and on Windows
// the crash records of the System event log. current is this run's log
// file, which is still being written.
func AnalyzeLogs(dir, current string) Analysis {
	evs, err := ReadSystemEvents(context.Background(), eventDays)
	a := AnalyzeLogsWith(dir, current, evs, time.Now())
	if err != nil {
		a.EventsErr = err.Error()
	}
	return a
}

// AnalyzeLogsWith is AnalyzeLogs with the system events given, at time now.
func AnalyzeLogsWith(dir, current string, events []SystemEvent, now time.Time) Analysis {
	files := RunLogs(dir)
	slices.Reverse(files)
	if len(files) > 10 {
		files = files[:10]
	}
	var a Analysis
	for _, f := range files {
		a.Runs = append(a.Runs, summarizeRun(f, f == current))
	}
	a.Events = events
	attachEvents(a.Runs, events, now)
	a.Findings = findings(a.Runs)
	a.Findings = append(a.Findings, eventFindings(a.Runs, events)...)
	sort.SliceStable(a.Findings, func(i, j int) bool { return a.Findings[i].Severity > a.Findings[j].Severity })
	return a
}

// bootEvent reports whether Windows logs the event at the start after a
// crash, not when it happens: those mark the restart that followed.
func bootEvent(e SystemEvent) bool {
	switch e.Kind() {
	case EventUncleanRestart, EventBlueScreen, EventUnexpected:
		return true
	case EventHardware:
		return e.Fatal()
	}
	return false
}

// attachEvents gives each run (newest first) the crash records of its time.
// A run that did not end cleanly also gets the records of the restart that
// followed: up to the next run, at most three days, and only the first
// restart (records logged within minutes of the first boot record).
func attachEvents(runs []RunSummary, events []SystemEvent, now time.Time) {
	for i := range runs {
		r := &runs[i]
		from := r.Started.Add(-time.Minute)
		until := r.End.Add(time.Minute)
		if r.Current {
			until = now
		}
		var boot []SystemEvent // the restart that followed a crash
		if !r.Current && !r.Clean {
			next := now
			if i > 0 {
				next = runs[i-1].Started
			}
			// Only the first restart after the end can be this crash's, and
			// only if the evidence ties it to the end. Its boot records are
			// added, not everything up to them: a driver reset in the next
			// run belongs to that run.
			for _, rs := range restarts(events) {
				if rs.Time.Before(r.End.Add(-time.Minute)) {
					continue
				}
				if !rs.Time.After(next) && rs.follows(r.End) {
					boot = rs.Events
				}
				break
			}
		}
		for _, e := range events {
			if !e.Time.Before(from) && !e.Time.After(until) {
				r.Events = append(r.Events, e)
			}
		}
		for _, e := range boot {
			if e.Time.After(until) { // not already in the run's own time
				r.Events = append(r.Events, e)
			}
		}
		sort.SliceStable(r.Events, func(a, b int) bool { return r.Events[a].Time.After(r.Events[b].Time) })
	}
}

// strongestEvent is the crash record that says most about a crash: a blue
// screen, then a fatal hardware error, an unclean restart. Driver resets and
// corrected errors are not crash records: the computer went on after them.
func strongestEvent(evs []SystemEvent) (SystemEvent, bool) {
	rank := func(e SystemEvent) int {
		switch {
		case e.Kind() == EventBlueScreen:
			return 5
		case e.Kind() == EventHardware && e.Fatal():
			return 4
		case e.Kind() == EventUncleanRestart:
			return 3
		}
		return 0
	}
	best, ok := SystemEvent{}, false
	for _, e := range evs {
		if rank(e) > 0 && (!ok || rank(e) > rank(best)) {
			best, ok = e, true
		}
	}
	return best, ok
}

var (
	kvRe       = regexp.MustCompile(`(\w+)=("(?:[^"\\]|\\.)*"|\S+)`)
	logNameRe  = regexp.MustCompile(`dreambridge-(\d{8}-\d{6})(?:-(\d+))?\.log$`)
	gpuTempRe  = regexp.MustCompile(`(\d+)C\b`)
	fractionRe = regexp.MustCompile(`([\d.]+)/([\d.]+)GB`)
)

// RunLogs returns the run logs in dir, oldest first. Names hold the start
// time to the second; a second run in the same second adds "-2", "-3", ...
func RunLogs(dir string) []string {
	files, _ := filepath.Glob(filepath.Join(dir, "dreambridge-*.log"))
	key := func(f string) (string, int) {
		m := logNameRe.FindStringSubmatch(f)
		if m == nil {
			return f, 0
		}
		n, _ := strconv.Atoi(m[2])
		return m[1], n
	}
	sort.SliceStable(files, func(i, j int) bool {
		ti, ni := key(files[i])
		tj, nj := key(files[j])
		if ti != tj {
			return ti < tj
		}
		return ni < nj
	})
	return files
}

// fields parses a slog text line into key → value (quotes removed).
func fields(line string) map[string]string {
	out := map[string]string{}
	for _, m := range kvRe.FindAllStringSubmatch(line, -1) {
		v := m[2]
		if uq, err := strconv.Unquote(v); err == nil {
			v = uq
		}
		out[m[1]] = v
	}
	return out
}

func summarizeRun(path string, current bool) RunSummary {
	r := RunSummary{Path: path, Current: current}
	if m := logNameRe.FindStringSubmatch(path); m != nil {
		r.Started, _ = time.ParseInLocation("20060102-150405", m[1], time.Local)
	}
	f, err := os.Open(path)
	if err != nil {
		return r
	}
	defer f.Close()
	if fi, err := f.Stat(); err == nil {
		r.End = fi.ModTime()
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	// Generations that started and did not end, by request ID, with how far
	// they got. The server runs one at a time, but requests wait in a queue,
	// so events are matched by ID.
	active := map[string]string{}
	shutdown := false
	genHints := map[string]string{} // error → hint of a generation failure
	var order []string
	for sc.Scan() {
		line := sc.Text()
		if !strings.Contains(line, "msg=") {
			continue // sd-server output
		}
		kv := fields(line)
		switch kv["msg"] {
		case "dreambridge started":
			r.EndKnown = true
		case "dreambridge stopped":
			r.Clean = true
		case "shutting down":
			// Cleanup that follows can hang, so for new logs only
			// "dreambridge stopped" proves a clean end.
			shutdown = true
		case "model in use":
			r.Engine = kv["engine"]
			r.Model = baseName(kv["model"])
			r.GPU = kv["gpu"]
			r.Mode = kv["mode"]
			if r.Mode == "" && kv["safe_mode"] == "true" {
				r.Mode = "safe"
			}
		case "generation started":
			active[kv["id"]] = ""
			order = append(order, kv["id"])
		case "generation progress":
			if _, ok := active[kv["id"]]; ok {
				active[kv["id"]] = fmt.Sprintf("step %s of %s", kv["step"], kv["total"])
			}
		case "sending result":
			if _, ok := active[kv["id"]]; ok {
				active[kv["id"]] = "sending the result"
			}
		case "generation done":
			r.Done++
			delete(active, kv["id"])
		case "generation failed":
			r.Failed++
			delete(active, kv["id"])
			r.Errors = append(r.Errors, LoggedError{Text: kv["err"], Hint: genHints[kv["err"]]})
			delete(genHints, kv["err"])
		case "monitor":
			r.LastMonitor = strings.TrimSpace(line[strings.Index(line, "msg=monitor")+len("msg=monitor"):])
		case "failure":
			if kv["kind"] == string(KindGenerate) {
				// Logged just before its "generation failed" line, which
				// counts the error: keep the hint for it.
				genHints[kv["err"]] = kv["hint"]
				continue
			}
			r.Errors = append(r.Errors, LoggedError{kv["kind"] + ": " + kv["err"], kv["hint"]})
		}
	}
	if !r.EndKnown && shutdown {
		r.Clean = true // older versions logged only this, in plain mode
	}
	if r.Clean {
		r.EndKnown = true
	}
	for i := len(order) - 1; i >= 0; i-- { // the newest one still going
		if step, ok := active[order[i]]; ok {
			r.InGeneration, r.LastStep = true, step
			break
		}
	}
	return r
}

// findings turns run summaries into suspicious things, most serious first.
func findings(runs []RunSummary) []Finding {
	var out []Finding
	// The GPU comparison counts only runs whose backend is known: a model on
	// the dedicated GPU, or on the integrated GPU or CPU.
	var abrupt, abruptGPU, abruptGentle, cleanGentle int
	finished := 0
	for _, r := range runs {
		if r.Current || !r.EndKnown {
			continue
		}
		finished++
		gentle, dedicated := r.gpuUse()
		if r.Clean {
			if gentle {
				cleanGentle++
			}
			continue
		}
		abrupt++
		switch {
		case dedicated:
			abruptGPU++
		case gentle:
			abruptGentle++
		}
	}
	// The newest run that ended abruptly: how far it got, and the readings.
	for _, r := range runs {
		if r.Current || r.Clean || !r.EndKnown {
			continue
		}
		when := r.Started.Format("Jan 2 15:04")
		model := r.modelName()
		mode := r.Mode
		if mode == "" {
			mode = "normal"
		}
		var text string
		switch {
		case r.InGeneration && r.LastStep == "":
			text = fmt.Sprintf("The run of %s (%s, %s mode) ended abruptly at the start of a generation: the GPU's first moment of full load.", when, model, mode)
		case r.InGeneration:
			text = fmt.Sprintf("The run of %s (%s, %s mode) ended abruptly during a generation, at %s.", when, model, mode, r.LastStep)
		default:
			text = fmt.Sprintf("The run of %s (%s, %s mode) ended abruptly while no generation was running.", when, model, mode)
		}
		hint := "If the whole computer restarted, the GPU's load may have hit a power, heat or driver problem. Try the GPU mode menu (s): safe mode, the integrated GPU, or CPU only."
		if gentle, dedicated := r.gpuUse(); !gentle && !dedicated && r.GPU != "custom" {
			hint = "No model ran on sd-server, so the GPU was not in use: dreambridge was killed, or the computer restarted for another reason."
		}
		if e, ok := strongestEvent(r.Events); ok {
			text += " Windows logged: " + e.Describe()
			hint = e.Hint()
		}
		if n := countKind(r.Events, EventDriverReset); n > 0 {
			text += fmt.Sprintf(" During the run, Windows reset the GPU driver %s (Display 4101).", times(n))
		}
		out = append(out, Finding{SevProblem, text, hint})
		out = append(out, monitorFindings(r.LastMonitor, "before that crash")...)
		break
	}
	if abrupt >= 2 {
		f := Finding{Severity: SevProblem, Text: fmt.Sprintf("%d of the last %d runs ended abruptly.", abrupt, finished)}
		if abruptGPU >= 2 && abruptGentle == 0 && cleanGentle > 0 {
			if abruptGPU == abrupt {
				f.Text += " All of them ran a model on the dedicated GPU (normal or safe mode), while runs on the integrated GPU or CPU only ended cleanly."
			} else {
				f.Text += fmt.Sprintf(" The %d of them with a known backend all ran a model on the dedicated GPU (normal or safe mode), while runs on the integrated GPU or CPU only ended cleanly.", abruptGPU)
			}
			f.Hint = "This suggests the dedicated GPU under load is involved: check the BIOS, the GPU driver and power settings (for example a Silent mode), or have the computer checked. Meanwhile the integrated GPU or CPU only may work."
		}
		out = append(out, f)
	}
	// One finding per error text. A hint logged with any of its copies wins
	// over Explain's, which sees only the text.
	var errs []LoggedError
	index := map[string]int{}
	for _, r := range runs {
		for _, e := range r.Errors {
			if e.Text == "" {
				continue
			}
			if i, ok := index[e.Text]; ok {
				if errs[i].Hint == "" {
					errs[i].Hint = e.Hint
				}
				continue
			}
			index[e.Text] = len(errs)
			errs = append(errs, e)
		}
	}
	for _, e := range errs {
		hint := e.Hint
		if hint == "" {
			hint = Explain(e.Text, nil)
		}
		out = append(out, Finding{SevWarn, "Error: " + e.Text, hint})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Severity > out[j].Severity })
	return out
}

func countKind(evs []SystemEvent, k EventKind) int {
	n := 0
	for _, e := range evs {
		if e.Kind() == k {
			n++
		}
	}
	return n
}

func (r RunSummary) modelName() string {
	switch {
	case r.Model != "":
		return r.Model
	case r.Engine == "fake":
		return "fake engine"
	}
	return "no model"
}

// gpuUse tells whether the run's model ran on the integrated GPU or CPU
// (gentle) or on the default, usually dedicated, GPU. Runs without a local
// model, or with a backend chosen by the user, are neither.
func (r RunSummary) gpuUse() (gentle, dedicated bool) {
	switch r.GPU {
	case "integrated", "cpu":
		return true, false
	case "default":
		return false, true
	case "":
		// Logged before the gpu field: decide by engine, model and mode.
		if r.Engine != "sdserver" || r.Model == "" {
			return false, false
		}
		gentle = r.Mode == "igpu" || r.Mode == "cpu"
		return gentle, !gentle
	}
	return false, false
}

// monitorFindings looks for warning signs in a monitor line.
func monitorFindings(monitor, when string) []Finding {
	if monitor == "" {
		return nil
	}
	kv := fields("msg=monitor " + monitor)
	var out []Finding
	for k, v := range kv {
		if !strings.HasPrefix(k, "gpu") {
			continue
		}
		if m := gpuTempRe.FindStringSubmatch(v); m != nil {
			if t, _ := strconv.Atoi(m[1]); t >= 85 {
				out = append(out, Finding{SevWarn, fmt.Sprintf("The GPU was hot %s: %s.", when, v),
					"Overheating can crash the computer: clean the vents, use a flat hard surface, or a quieter, lower-power mode."})
			}
		}
		if m := fractionRe.FindStringSubmatch(v); m != nil && nearlyFull(m[1], m[2]) {
			out = append(out, Finding{SevWarn, fmt.Sprintf("The GPU's memory was nearly full %s: %s.", when, v),
				"Use a smaller image size or model, or safe mode."})
		}
	}
	if m := fractionRe.FindStringSubmatch(kv["memory"]); m != nil && nearlyFull(m[1], m[2]) {
		out = append(out, Finding{SevWarn, fmt.Sprintf("The computer's memory was nearly full %s: %s.", when, kv["memory"]),
			"Close other programs, or use a smaller model."})
	}
	if strings.HasPrefix(kv["power"], "battery") {
		out = append(out, Finding{SevWarn, fmt.Sprintf("The computer ran on battery %s (%s).", when, kv["power"]),
			"Plug in the charger: a GPU at full load can draw more power than the battery gives."})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Text < out[j].Text })
	return out
}

func nearlyFull(used, total string) bool {
	u, err1 := strconv.ParseFloat(used, 64)
	t, err2 := strconv.ParseFloat(total, 64)
	return err1 == nil && err2 == nil && t > 0 && u/t >= 0.95
}

// Text formats the analysis for -check-logs.
func (a Analysis) Text() string {
	var b strings.Builder
	b.WriteString("dreambridge log check\n\n")
	if len(a.Findings) == 0 {
		b.WriteString("Nothing suspicious found.\n")
	}
	for _, f := range a.Findings {
		b.WriteString(map[Severity]string{SevProblem: "PROBLEM: ", SevWarn: "warning: ", SevInfo: ""}[f.Severity] + f.Text + "\n")
		if f.Hint != "" {
			b.WriteString("  → " + f.Hint + "\n")
		}
	}
	b.WriteString("\nRuns (newest first):\n")
	for _, r := range a.Runs {
		b.WriteString("  " + r.Line() + "\n")
		if r.LastMonitor != "" && !r.Clean && !r.Current && r.EndKnown {
			b.WriteString("    last readings: " + r.LastMonitor + "\n")
		}
		for _, e := range r.Events {
			b.WriteString("    Windows: " + e.Line() + "\n")
		}
	}
	if title, lines := a.EventLines(); title != "" {
		b.WriteString("\n" + title + ":\n")
		for _, l := range lines {
			b.WriteString("  " + l + "\n")
		}
	}
	return b.String()
}

// maxEventLines limits the list of all recent crash records.
const maxEventLines = 20

// EventLines lists the Windows crash records of the last days, also those
// outside dreambridge's runs, with a title; or "" when there is nothing to
// say (not Windows).
func (a Analysis) EventLines() (title string, lines []string) {
	title = fmt.Sprintf("Windows crash records of the last %d days (newest first)", eventDays)
	switch {
	case a.EventsErr != "":
		return title, []string{"cannot read the event log: " + a.EventsErr}
	case len(a.Events) == 0:
		if runtime.GOOS != "windows" {
			return "", nil
		}
		return title, []string{"none"}
	}
	for i, e := range a.Events {
		if i == maxEventLines {
			lines = append(lines, fmt.Sprintf("... and %d older", len(a.Events)-i))
			break
		}
		lines = append(lines, e.Line())
	}
	return title, lines
}

// Line describes a run in one line.
func (r RunSummary) Line() string {
	end := "ended abruptly"
	switch {
	case r.Current:
		end = "running now"
	case r.Clean:
		end = "ended cleanly"
	case !r.EndKnown:
		end = "end unknown"
	}
	model, mode := r.modelName(), r.Mode
	if mode == "" {
		mode = "normal"
	}
	s := fmt.Sprintf("%s  %-14s %s, %s mode, %d done, %d failed", r.Started.Format("Jan 2 15:04"), end, model, mode, r.Done, r.Failed)
	if r.InGeneration && !r.Clean && !r.Current && r.EndKnown {
		where := r.LastStep
		if where == "" {
			where = "at its start"
		}
		s += ", stopped inside a generation (" + where + ")"
	}
	return s
}

// baseName returns a path's last element, for Windows and Unix paths alike:
// logs from one system may be read on another.
func baseName(p string) string {
	if i := strings.LastIndexAny(p, `/\`); i >= 0 {
		return p[i+1:]
	}
	return p
}

// Section is the analysis as a report section.
func (a Analysis) Section() Section {
	text := strings.TrimSuffix(a.Text(), "\n")
	lines := strings.Split(text, "\n")
	return Section{Title: "Log analysis", Lines: lines[2:]} // without the title line
}
