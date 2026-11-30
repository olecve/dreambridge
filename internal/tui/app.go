package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/olecve/dreambridge/internal/diag"
	dl "github.com/olecve/dreambridge/internal/download"
	"github.com/olecve/dreambridge/internal/modelinfo"
	"github.com/olecve/dreambridge/internal/selftest"
	"github.com/olecve/dreambridge/internal/sysstat"
)

// Run shows the terminal UI until the user quits.
func Run(opt Options) error {
	_, err := tea.NewProgram(newModel(opt)).Run()
	return err
}

type screen int

const (
	screenPicker screen = iota
	screenRun
)

type inputKind int

const (
	inputNone inputKind = iota
	inputLink
	inputPath
)

type itemKind int

const (
	itemLocal itemKind = iota
	itemCatalog
	itemLink
	itemPath
	itemFake
	itemUpscaler        // an installed upscaler
	itemUpscalerCatalog // an upscaler to download
	itemLoRA            // an installed LoRA
	itemLoRACatalog     // a LoRA to download
	itemGet             // opens the list of models, LoRAs and upscalers to get
)

// item is one row of the model picker.
type item struct {
	kind  itemKind
	path  string // itemLocal, itemUpscaler
	size  int64
	cat   CatalogModel // itemCatalog, itemUpscalerCatalog
	ready bool         // itemLocal: false when sd-server is missing
	// family is a local model's family, or the one a LoRA is for.
	family modelinfo.Family
}

type download struct {
	name        string
	done, total int64
	start       time.Time
	speed       speedMeter // the current speed, not counting resumed bytes
	status      string     // what the download is doing, like resuming after a drop
	cancel      context.CancelFunc
	events      chan tea.Msg
}

type model struct {
	opt           Options
	width, height int
	screen        screen

	// Picker.
	items     []item
	cursor    int
	input     inputKind
	inputText string
	dl        *download
	note      string // message under the picker
	noteErr   bool
	canBack   bool // a model is running, so Esc returns to the dashboard

	// Dashboard.
	status       Status
	starting     bool
	startErr     string
	testing      bool
	notice       string
	noticeErr    bool
	logFull      bool
	logScroll    int // lines scrolled up from the bottom
	confirmQuit  bool
	stats        *sysstat.Sample // latest reading, nil before the first
	statsErr     string
	power        sysstat.Power
	gpus         []sysstat.GPU
	modeMenu     bool          // the GPU mode menu is open
	loras        *loraMenu     // the LoRA menu, while it is open
	menu         *actionMenu   // the menu (?), while it is open
	pressed      *target       // what a press is on, until its release
	frameFooter  *footer       // the footer of the frame View is building
	confirmPath  string        // a path entered once despite a LoRA warning
	confirmReset bool          // the picker asks whether to reset the settings
	getView      bool          // the picker lists what to download, not the models to start
	extraModel   string        // a model from outside the folders (the last model), kept in the list
	pathWarn     []string      // that warning, shown under the path input
	modeCursor   int           // its selected row, an index into AllModes
	showFails    bool          // the failures view instead of the dashboard
	showAnalysis bool          // the analysis view instead of the dashboard
	analysis     diag.Analysis // the latest log analysis
	anaScroll    int           // lines scrolled down in the analysis view
	failScroll   int           // lines scrolled down in the failures view

	gpuMemName string // the GPU the picker's marks are for
	gpuMem     uint64 // memory a model can use on it; 0 if unknown
}

// Messages.
type (
	tickMsg       struct{}
	healthTickMsg struct{}
	healthMsg     struct{ err error }
	startedMsg    struct{ err error }
	testDoneMsg   struct {
		res selftest.Result
		err error
	}
	reportMsg struct {
		path string
		err  error
	}
	dlProgressMsg struct{ done, total int64 }
	dlStatusMsg   struct{ text string }
	dlDoneMsg     struct {
		path     string
		err      error
		canceled bool // stopped by the user; not a failure
	}
	analysisMsg struct{ a diag.Analysis }
	gpuMemMsg   struct {
		name  string
		bytes uint64
	}
	statsMsg struct {
		sample sysstat.Sample
		err    error
		power  sysstat.Power
		gpus   []sysstat.GPU
	}
)

func newModel(opt Options) model {
	m := model{opt: opt}
	// The first status at once, not at the first tick: the fit marks read
	// it, and must not take a -cpu-only start for normal mode meanwhile.
	m.status = opt.Backend.Status()
	m.buildItems(opt.LastModel)
	if opt.Start != nil {
		m.screen, m.starting, m.canBack = screenRun, true, true
	}
	return m
}

func (m model) Init() tea.Cmd {
	cmds := []tea.Cmd{tick(), healthTick(), m.readStats(0), m.analyze(), m.readGPUMemory()}
	if m.opt.Start != nil {
		cmds = append(cmds, m.use(*m.opt.Start))
	}
	return tea.Batch(cmds...)
}

func tick() tea.Cmd {
	return tea.Tick(250*time.Millisecond, func(time.Time) tea.Msg { return tickMsg{} })
}

func healthTick() tea.Cmd {
	return tea.Tick(2*time.Second, func(time.Time) tea.Msg { return healthTickMsg{} })
}

func (m model) checkHealth() tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return healthMsg{m.opt.Backend.Health(ctx)}
	}
}

// readStats samples CPU and memory after delay. The next reading is only
// scheduled when this one is back, so the sampler is never used twice at once.
func (m model) readStats(delay time.Duration) tea.Cmd {
	if m.opt.Stats == nil {
		return nil
	}
	stats, power, gpus := m.opt.Stats, m.opt.Power, m.opt.GPUs
	backend := m.opt.Backend
	return func() tea.Msg {
		time.Sleep(delay)
		s, err := stats(backend.Status().PID)
		msg := statsMsg{sample: s, err: err, power: sysstat.Power{Percent: -1}}
		if power != nil {
			msg.power = power()
		}
		if gpus != nil {
			msg.gpus = gpus()
		}
		return msg
	}
}

func (m model) use(c Choice) tea.Cmd {
	return func() tea.Msg { return startedMsg{m.opt.Backend.Use(c)} }
}

func waitDownload(ch chan tea.Msg) tea.Cmd {
	return func() tea.Msg { return <-ch }
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		return m, nil
	case tickMsg:
		m.status = m.opt.Backend.Status()
		return m, tick()
	case healthTickMsg:
		return m, tea.Batch(m.checkHealth(), healthTick())
	case healthMsg:
		m.opt.State.SetHealth(msg.err)
		return m, nil
	case analysisMsg:
		m.analysis = msg.a
		return m, nil
	case gpuMemMsg:
		m.gpuMemName, m.gpuMem = msg.name, msg.bytes
		return m, nil
	case statsMsg:
		m.power, m.gpus = msg.power, msg.gpus
		if msg.err != nil {
			m.statsErr = msg.err.Error()
		} else {
			m.stats, m.statsErr = &msg.sample, ""
		}
		return m, m.readStats(2 * time.Second)
	case startedMsg:
		m.starting = false
		m.startErr = ""
		if msg.err != nil {
			m.startErr = msg.err.Error()
		}
		m.status = m.opt.Backend.Status()
		return m, m.checkHealth()
	case reportMsg:
		if msg.err != nil {
			m.notice, m.noticeErr = "report failed: "+msg.err.Error(), true
		} else {
			m.notice, m.noticeErr = "report saved (send this file when asking for help): "+msg.path, false
		}
		return m, nil
	case testDoneMsg:
		m.testing = false
		switch {
		case msg.err != nil:
			m.notice, m.noticeErr = "test failed: "+msg.err.Error(), true
		case msg.res.Warning != "":
			m.notice, m.noticeErr = fmt.Sprintf("test image saved, but %s: %s", msg.res.Warning, msg.res.Path), true
		default:
			m.notice, m.noticeErr = fmt.Sprintf("test image saved (%dx%d, %s): %s",
				msg.res.Width, msg.res.Height, roundDur(time.Duration(msg.res.GenMs)*time.Millisecond), msg.res.Path), false
		}
		return m, nil
	case dlProgressMsg:
		if m.dl != nil {
			m.dl.done, m.dl.total = msg.done, msg.total
			m.dl.speed.add(time.Now(), msg.done)
			return m, waitDownload(m.dl.events)
		}
		return m, nil
	case dlStatusMsg:
		if m.dl != nil {
			m.dl.status = msg.text
			return m, waitDownload(m.dl.events)
		}
		return m, nil
	case dlDoneMsg:
		m.dl = nil
		if msg.err != nil && !msg.canceled {
			m.opt.Backend.RecordFailure(diag.KindDownload, msg.err)
		}
		if msg.canceled {
			m.note, m.noteErr = "Download stopped; choose it again to resume.", false
			m.buildItems("")
		} else if msg.err != nil {
			m.note, m.noteErr = "Download failed: "+msg.err.Error(), true
			m.buildItems("")
		} else if filepath.Base(filepath.Dir(msg.path)) == LoRAsDir {
			m.note, m.noteErr = "Saved "+msg.path+". Turn it on with w (LoRAs); it applies from the next generation.", false
			m.buildItems(msg.path)
		} else if filepath.Base(filepath.Dir(msg.path)) == UpscalersDir {
			m.note, m.noteErr = "Saved "+msg.path+". "+upscalerNote, false
			m.buildItems(msg.path)
		} else {
			m.getView = false // back to the models, on the new one
			m.note, m.noteErr = "Saved "+msg.path+". Press Enter to start it.", false
			m.buildItems(msg.path)
		}
		return m, nil
	case tea.MouseWheelMsg:
		return m.wheel(msg)
	case tapPressMsg:
		return m.pressedOn(msg)
	case tapReleaseMsg:
		return m.releasedOn(msg)
	case tea.PasteMsg:
		if m.input != inputNone {
			m.inputText += strings.TrimSpace(strings.ReplaceAll(msg.Content, "\n", ""))
		}
		return m, nil
	case tea.KeyPressMsg:
		if msg.String() == "ctrl+c" {
			if m.dl != nil {
				m.dl.cancel()
			}
			return m, tea.Quit
		}
		if m.modeMenu {
			return m.modeMenuKey(msg)
		}
		if m.loras != nil {
			return m.loraMenuKey(msg)
		}
		if m.menu != nil {
			return m.menuKey(msg)
		}
		if m.screen == screenPicker {
			return m.pickerKey(msg)
		}
		return m.runKey(msg)
	}
	return m, nil
}

// buildItems rescans the models and selects the one at selectPath, if given.
func (m *model) buildItems(selectPath string) {
	dirs := append([]string(nil), m.opt.ModelDirs...)
	if m.opt.DownloadDir != "" {
		dirs = append(dirs, m.opt.DownloadDir)
	}
	var items []item
	found := false
	for _, f := range FindModels(dirs) {
		items = append(items, item{kind: itemLocal, path: f.Path, size: f.Size, ready: m.opt.SDServer != "", family: modelFamilyOf(f.Path)})
		found = found || f.Path == selectPath
	}
	// A model opened by path from elsewhere (the last model) is not in the
	// folders: list it first while the file exists, so it can be selected,
	// and keep it there when the list is built again (Back, a rescan).
	if !found && selectPath != "" && !isAddon(selectPath) {
		m.extraModel = selectPath
	}
	if extra := m.extraModel; extra != "" && !slices.ContainsFunc(items, func(it item) bool { return it.path == extra }) {
		if st, err := os.Stat(extra); err == nil && st.Mode().IsRegular() {
			items = append([]item{{kind: itemLocal, path: extra, size: st.Size(), ready: m.opt.SDServer != "", family: modelFamilyOf(extra)}}, items...)
		}
	}
	if m.getView {
		items = m.getItems(dirs)
	} else {
		if len(m.getItems(dirs)) > 0 { // offered only with something to show
			items = append(items, item{kind: itemGet})
		}
		if m.opt.SDServer != "" {
			items = append(items, item{kind: itemPath})
		}
		items = append(items, item{kind: itemFake})
	}
	m.items = items

	m.cursor = 0
	for i, it := range items {
		if selectPath != "" && it.path == selectPath {
			m.cursor = i
			return
		}
	}
	// With no local models, start on "Get…" (or the first download there).
	if selectPath == "" && (len(items) == 0 || items[0].kind != itemLocal) {
		for i, it := range items {
			if it.kind == itemCatalog || it.kind == itemGet {
				m.cursor = i
				return
			}
		}
	}
}

// getItems lists what the picker's "Get" list offers: models to download,
// a pasted link, and the upscalers and LoRAs, installed and to download.
func (m *model) getItems(dirs []string) []item {
	var items []item
	if m.canDownload() {
		for _, c := range Catalog {
			if _, err := os.Stat(filepath.Join(m.opt.DownloadDir, c.File)); err == nil {
				continue // already in the local list
			}
			items = append(items, item{kind: itemCatalog, cat: c})
		}
		items = append(items, item{kind: itemLink})
	}
	// Upscalers: clients choose one when they upscale; the picker shows what
	// is installed and offers the ones sd-server can run.
	if m.opt.SDServer != "" {
		for _, f := range FindUpscalers(dirs) {
			items = append(items, item{kind: itemUpscaler, path: f.Path, size: f.Size})
		}
		if m.canDownloadUpscalers() {
			for _, c := range UpscalerCatalog {
				if _, err := os.Stat(filepath.Join(m.opt.DownloadDir, UpscalersDir, c.File)); err == nil {
					continue // listed as installed
				}
				items = append(items, item{kind: itemUpscalerCatalog, cat: c})
			}
		}
		// LoRAs: chosen with w, since clients cannot choose them.
		_, loras := FindLoRAs(dirs)
		for _, f := range loras {
			items = append(items, item{kind: itemLoRA, path: f.Path, size: f.Size, family: loraFamilyOf(f.Path)})
		}
		if m.opt.DownloadDir != "" && m.opt.DownloadLoRA != nil {
			for _, c := range LoRACatalog {
				if _, err := os.Stat(filepath.Join(m.opt.DownloadDir, LoRAsDir, c.File)); err == nil {
					continue // listed as installed
				}
				items = append(items, item{kind: itemLoRACatalog, cat: c})
			}
		}
	}
	return items
}

// isAddon reports whether path is a LoRA or an upscaler, not a model.
func isAddon(path string) bool {
	dir := filepath.Base(filepath.Dir(path))
	return dir == LoRAsDir || dir == UpscalersDir
}

// selectKind moves the cursor to the first item of kind k, if any.
func (m *model) selectKind(k itemKind) {
	for i, it := range m.items {
		if it.kind == k {
			m.cursor = i
			return
		}
	}
}

func (m model) canDownload() bool { return m.opt.DownloadDir != "" && m.opt.Download != nil }

func (m model) canDownloadUpscalers() bool {
	return m.opt.DownloadDir != "" && m.opt.DownloadUpscaler != nil
}

func (m model) pickerKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if m.confirmReset {
		m.confirmReset = false
		switch msg.String() {
		case "y": // only an explicit yes: Enter, or a tap on a row, must not reset
			err := m.opt.Backend.ResetSettings()
			m.status = m.opt.Backend.Status()
			m.note, m.noteErr = "Settings reset: normal GPU mode, no LoRAs, no last model.", false
			if err != nil {
				m.note, m.noteErr = "Settings reset for this run only; they could not be saved, so they come back at the next start: "+err.Error(), true
			}
		}
		return m, nil
	}
	key := msg.String()
	if m.input != inputNone {
		return m.inputKey(msg)
	}
	if m.dl != nil {
		if key == "esc" || key == "q" {
			m.dl.cancel()
		}
		return m, nil
	}
	switch key {
	case "up", "k":
		if len(m.items) > 0 {
			m.cursor = (m.cursor - 1 + len(m.items)) % len(m.items)
		}
	case "down", "j", "tab":
		if len(m.items) > 0 {
			m.cursor = (m.cursor + 1) % len(m.items)
		}
	case "r":
		m.buildItems("")
		m.note = ""
	case "x":
		m.confirmReset = true
		return m, nil
	case "?":
		return m.openMenu(), nil
	case "g":
		if !m.getView {
			for i, it := range m.items {
				if it.kind == itemGet {
					m.cursor = i
					return m.choose()
				}
			}
		}
	case "w":
		return m.openLoRAMenu(), nil
	case "s":
		return m.openModeMenu(), nil
	case "esc":
		if m.getView { // back from the "Get" list to the models
			m.getView, m.note = false, ""
			m.buildItems("")
			m.selectKind(itemGet) // where the Get list was opened
			return m, nil
		}
		if m.canBack {
			m.screen = screenRun
		}
	case "q":
		if m.canBack {
			m.screen, m.confirmQuit = screenRun, true
			return m, nil
		}
		return m, tea.Quit
	case "enter", "space":
		return m.choose()
	}
	return m, nil
}

func (m model) choose() (tea.Model, tea.Cmd) {
	if m.cursor >= len(m.items) {
		return m, nil
	}
	it := m.items[m.cursor]
	m.note = ""
	switch it.kind {
	case itemGet:
		m.getView = true
		m.buildItems("")
		return m, nil
	case itemLocal:
		if !it.ready {
			m.note, m.noteErr = "sd-server was not found, so models cannot run. Choose the fake engine, or see README.md.", true
			return m, nil
		}
		return m.start(Choice{ModelPath: it.path})
	case itemCatalog:
		return m.startDownload(m.opt.Download, it.cat.URL, it.cat.File, it.cat.Name)
	case itemUpscaler:
		m.note, m.noteErr = upscalerNote, false
	case itemUpscalerCatalog:
		return m.startDownload(m.opt.DownloadUpscaler, it.cat.URL, it.cat.File, it.cat.Name)
	case itemLoRA:
		return m.openLoRAMenu(), nil
	case itemLoRACatalog:
		return m.startDownload(m.opt.DownloadLoRA, it.cat.URL, it.cat.File, it.cat.Name)
	case itemLink:
		m.input, m.inputText = inputLink, ""
	case itemPath:
		m.input, m.inputText = inputPath, ""
	case itemFake:
		return m.start(Choice{Fake: true})
	}
	return m, nil
}

func (m model) inputKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.input, m.inputText = inputNone, ""
		m.confirmPath, m.pathWarn = "", nil
	case "enter":
		text := strings.Trim(strings.TrimSpace(m.inputText), `"'`)
		kind := m.input
		m.input, m.inputText = inputNone, ""
		if text == "" {
			return m, nil
		}
		if kind == inputLink {
			return m.startDownload(m.opt.Download, text, "", text)
		}
		if st, err := os.Stat(text); err != nil || st.IsDir() {
			m.note, m.noteErr = "Not a file: "+text, true
			return m, nil
		}
		abs, _ := filepath.Abs(text)
		// Warn about active LoRAs that do not fit, as the list does, and
		// start only on a second Enter with the same path.
		if warn := m.loraMismatchLines(item{kind: itemLocal, path: abs, family: modelFamilyOf(abs)}); len(warn) > 0 && m.confirmPath != abs {
			m.confirmPath = abs
			m.input, m.inputText = inputPath, text
			m.note, m.noteErr = "Press Enter again to start it anyway.", true
			m.pathWarn = warn
			return m, nil
		}
		m.confirmPath, m.pathWarn = "", nil
		return m.start(Choice{ModelPath: abs})
	case "backspace":
		if r := []rune(m.inputText); len(r) > 0 {
			m.inputText = string(r[:len(r)-1])
		}
	case "ctrl+u":
		m.inputText = ""
	default:
		if msg.Text != "" && msg.Mod&(tea.ModCtrl|tea.ModAlt) == 0 {
			m.inputText += msg.Text
		}
	}
	return m, nil
}

func (m model) start(c Choice) (tea.Model, tea.Cmd) {
	m.screen, m.starting, m.startErr, m.canBack = screenRun, true, "", true
	m.notice, m.logScroll = "", 0
	m.opt.State.SetHealth(fmt.Errorf("starting"))
	return m, m.use(c)
}

// upscalerNote explains how an installed upscaler is used.
const upscalerNote = "Clients pick an upscaler when they upscale an image, from the list dreambridge offers. New ones are offered from the next model start."

func (m model) startDownload(fetch DownloadFunc, rawURL, fileName, name string) (tea.Model, tea.Cmd) {
	ctx, cancel := context.WithCancel(context.Background())
	events := make(chan tea.Msg, 16)
	m.dl = &download{name: name, total: -1, start: time.Now(), cancel: cancel, events: events}
	m.note = ""
	// The downloader resumes by itself after a dropped or stalled
	// connection; its status says so under the progress bar.
	ctx = dl.WithStatus(ctx, func(s string) { events <- dlStatusMsg{s} })
	go func() {
		path, err := fetch(ctx, rawURL, fileName, func(done, total int64) {
			select {
			case events <- dlProgressMsg{done, total}:
			default: // the UI is behind; the next update carries the new numbers
			}
		})
		canceled := ctx.Err() != nil && err != nil
		if canceled {
			err = fmt.Errorf("stopped; choose it again to resume")
		}
		events <- dlDoneMsg{path, err, canceled}
	}()
	return m, waitDownload(events)
}

func (m model) runKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if m.confirmQuit {
		switch key {
		case "y", "enter", "q":
			return m, tea.Quit
		default:
			m.confirmQuit = false
		}
		return m, nil
	}
	page := max(m.height/2, 1)
	if m.showAnalysis || m.showFails {
		// The scroll keys move through the view; End goes to its last page.
		off := &m.failScroll
		body := func() []string { return m.failureLines(m.opt.Backend.Failures(), m.width) }
		if m.showAnalysis {
			off, body = &m.anaScroll, func() []string { return m.analysisLines(m.width) }
		}
		moved := true
		switch key {
		case "up", "k":
			*off--
		case "down", "j":
			*off++
		case "pgup":
			*off -= page
		case "pgdown":
			*off += page
		case "home", "g":
			*off = 0
		case "end", "G":
			*off = 1 << 30
		default:
			moved = false
		}
		if moved {
			*off = max(min(*off, m.scrollMax(body())), 0)
			return m, nil
		}
	}
	switch key {
	case "q":
		m.confirmQuit = true
	case "t":
		if m.testing {
			m.notice, m.noticeErr = "a test is already running", false
			return m, nil
		}
		if s := m.opt.State.snapshot(); s.busy {
			m.notice, m.noticeErr = "busy with a generation; try again when it is done", true
			return m, nil
		}
		m.testing, m.notice, m.noticeErr = true, "generating a test image…", false
		backend := m.opt.Backend
		return m, func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
			defer cancel()
			res, err := backend.SelfTest(ctx)
			return testDoneMsg{res, err}
		}
	case "d":
		m.notice, m.noticeErr = "writing a diagnostics report…", false
		backend, extra := m.opt.Backend, m.reportSections()
		return m, func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			path, err := backend.Report(ctx, extra)
			return reportMsg{path, err}
		}
	case "o":
		dir := m.status.OutputsDir
		if dir == "" {
			dir = m.opt.Backend.Status().OutputsDir
		}
		if m.opt.OpenFolder != nil {
			if err := m.opt.OpenFolder(dir); err != nil {
				m.notice, m.noticeErr = "cannot open "+dir+": "+err.Error(), true
			} else {
				m.notice, m.noticeErr = "opened "+dir, false
			}
		}
	case "m":
		m.screen, m.note = screenPicker, ""
		m.buildItems("")
	case "?":
		return m.openMenu(), nil
	case "w":
		return m.openLoRAMenu(), nil
	case "s":
		return m.openModeMenu(), nil
	case "l":
		m.logFull, m.showFails, m.showAnalysis = !m.logFull, false, false
	case "f":
		m.showFails, m.logFull, m.showAnalysis, m.failScroll = !m.showFails, false, false, 0
	case "a":
		if m.opt.Analyze == nil {
			return m, nil
		}
		m.showAnalysis, m.showFails, m.logFull, m.anaScroll = !m.showAnalysis, false, false, 0
		if m.showAnalysis {
			return m, m.analyze()
		}
	case "esc":
		m.showFails, m.logFull, m.showAnalysis = false, false, false
	case "up", "k":
		m.logScroll++
	case "down", "j":
		m.logScroll = max(m.logScroll-1, 0)
	case "pgup":
		m.logScroll += page
	case "pgdown":
		m.logScroll = max(m.logScroll-page, 0)
	case "home", "g":
		m.logScroll = maxLogLines
	case "end", "G":
		m.logScroll = 0
	}
	return m, nil
}

// reportSections adds what only the UI knows to a diagnostics report.
func (m model) reportSections() []diag.Section {
	s := m.opt.State.snapshot()
	dash := []string{fmt.Sprintf("generations: %d done, %d failed", s.done, s.failed)}
	if !s.lastDone.IsZero() {
		t := s.lastTiming
		last := fmt.Sprintf("last: %s, %d steps, %s (queue %s, engine %s, progress %s, encode %s, send %s)",
			s.lastSize, s.lastSteps, roundDur(s.lastTook), roundDur(t.Queue), roundDur(t.Engine), roundDur(t.Progress), roundDur(t.Encode), roundDur(t.Send))
		if s.lastErr != "" {
			last += ", failed: " + s.lastErr
		}
		dash = append(dash, last)
	}
	if s.selected != "" {
		dash = append(dash, "client selected: "+s.selected)
	}
	if s.warning != "" {
		dash = append(dash, "settings warning: "+s.warning)
	}
	if m.gpuMem > 0 {
		dash = append(dash, fmt.Sprintf("gpu memory for models: %s (%s)", gb(m.gpuMem), m.gpuMemName))
	} else if m.opt.GPUMemory != nil {
		dash = append(dash, "gpu memory for models: unknown")
	}
	if m.stats != nil {
		dash = append(dash, fmt.Sprintf("cpu %.0f%%, memory %s / %s, sd-server %s", m.stats.CPU, gb(m.stats.MemUsed), gb(m.stats.MemTotal), gb(m.stats.ProcRSS)))
	}
	var devices []string
	for _, c := range s.clients {
		devices = append(devices, fmt.Sprintf("%s: control %s, generation %s", c.ip, fmtTime(c.control), fmtTime(c.generation)))
	}
	return []diag.Section{
		{Title: "Dashboard", Lines: dash},
		{Title: "Other devices", Lines: devices},
		{Title: "Recent requests", Lines: lastN(s.requests, 30)},
	}
}

func fmtTime(t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	return t.Format("15:04:05")
}

// modeNote explains what switching the GPU mode did.
func modeNote(m GPUMode, when string) string {
	return "GPU mode " + m.Label() + " for " + when + ": " + m.Explain() + "."
}

// openModeMenu opens the GPU mode menu on the mode for the next start.
func (m model) openModeMenu() model {
	m.modeMenu = true
	m.opt.Backend.DetectIGPU() // not done at start in CPU only mode
	next := m.opt.Backend.Status().ModeNext
	m.modeCursor = 0
	for i, mode := range AllModes {
		if mode == next {
			m.modeCursor = i
		}
	}
	return m
}

// modeAvailable reports whether a mode can be chosen on this computer.
func (m model) modeAvailable(mode GPUMode) bool {
	return mode != ModeIGPU || m.opt.Backend.Status().IGPU != ""
}

func (m model) modeMenuKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	move := func(step int) {
		for i := 0; i < len(AllModes); i++ {
			m.modeCursor = (m.modeCursor + step + len(AllModes)) % len(AllModes)
			if m.modeAvailable(AllModes[m.modeCursor]) {
				return
			}
		}
	}
	switch msg.String() {
	case "up", "k":
		move(-1)
	case "down", "j", "tab":
		move(1)
	case "esc", "s", "q":
		m.modeMenu = false
	case "enter", "space":
		mode := AllModes[m.modeCursor]
		if !m.modeAvailable(mode) {
			return m, nil
		}
		m.modeMenu = false
		return m.chooseMode(mode)
	}
	return m, nil
}

// chooseMode applies a mode: for the next start from the picker, and by
// restarting a running sd-server from the dashboard.
func (m model) chooseMode(mode GPUMode) (tea.Model, tea.Cmd) {
	m.opt.Backend.SetMode(mode)
	m.status = m.opt.Backend.Status() // marks and labels follow at once, not at the next tick
	if m.screen == screenPicker {
		m.note, m.noteErr = modeNote(mode, "the next model you start"), false
		return m, nil
	}
	if m.status.Engine != "sd-server" || m.status.PID == 0 {
		m.notice, m.noticeErr = modeNote(mode, "the next sd-server model"), false
		return m, nil
	}
	m.notice, m.noticeErr = modeNote(mode, "now: restarting the model"), false
	m.starting = true
	backend := m.opt.Backend
	return m, func() tea.Msg { return startedMsg{backend.Restart()} }
}

// readGPUMemory reads the GPU's memory for the fit marks in the background.
func (m model) readGPUMemory() tea.Cmd {
	if m.opt.GPUMemory == nil {
		return nil
	}
	read := m.opt.GPUMemory
	return func() tea.Msg {
		name, bytes := read()
		return gpuMemMsg{name, bytes}
	}
}

// fits reports whether a catalog model fits the GPU's memory, and whether
// that is known. It is not known in CPU only mode (no GPU memory used) or
// integrated GPU mode (the marks are for the default GPU).
//
// It reads the status the tick keeps (m.status), not Backend.Status():
// the picker asks for every row on every redraw, and Status scans the
// network interfaces, which made the arrow keys lag on Windows.
func (m model) fits(c CatalogModel) (fits, known bool) {
	if m.gpuMem == 0 || c.GPUNeed <= 0 {
		return false, false
	}
	switch m.status.ModeNext {
	case ModeCPU, ModeIGPU:
		return false, false
	}
	return uint64(c.GPUNeed) <= m.gpuMem, true
}

// analyze reads the logs in the background.
func (m model) analyze() tea.Cmd {
	if m.opt.Analyze == nil {
		return nil
	}
	analyze := m.opt.Analyze
	return func() tea.Msg { return analysisMsg{analyze()} }
}

// liveFindings are warning signs in the current readings.
func (m model) liveFindings() []diag.Finding {
	var out []diag.Finding
	for _, g := range m.gpus {
		if g.TempC >= 85 {
			out = append(out, diag.Finding{Severity: diag.SevWarn, Text: fmt.Sprintf("%s is hot: %.0f °C.", g.Name, g.TempC),
				Hint: "Overheating can crash the computer: clean the vents, use a flat hard surface, or a lower-power mode."})
		}
		if g.MemTotal > 0 && float64(g.MemUsed) >= 0.95*float64(g.MemTotal) {
			out = append(out, diag.Finding{Severity: diag.SevWarn, Text: fmt.Sprintf("%s's memory is nearly full: %s of %s.", g.Name, gb(g.MemUsed), gb(g.MemTotal)),
				Hint: "Use a smaller image size or model, or safe mode."})
		}
	}
	if s := m.stats; s != nil && s.MemTotal > 0 && float64(s.MemUsed) >= 0.95*float64(s.MemTotal) {
		out = append(out, diag.Finding{Severity: diag.SevWarn, Text: fmt.Sprintf("The computer's memory is nearly full: %s of %s.", gb(s.MemUsed), gb(s.MemTotal)),
			Hint: "Close other programs, or use a smaller model."})
	}
	if m.power.Known && m.power.OnBattery && m.status.Engine == "sd-server" {
		out = append(out, diag.Finding{Severity: diag.SevWarn, Text: "Running on battery.",
			Hint: "Plug in the charger: a GPU at full load can draw more power than the battery gives."})
	}
	return out
}
