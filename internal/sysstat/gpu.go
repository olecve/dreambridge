package sysstat

import "regexp"

// GPU is one graphics adapter's readings. Unknown values are -1 (or 0 for
// memory), since not every system reports everything.
type GPU struct {
	Name     string
	Busy     float64 // load, 0–100 %, or -1
	MemUsed  uint64  // dedicated memory in use, bytes
	MemTotal uint64  // dedicated memory, bytes; 0 if unknown or shared
	TempC    float64 // temperature in °C, or -1
	PowerW   float64 // power draw in watts, or -1
}

// Known reports whether the adapter has any reading worth showing.
func (g GPU) Known() bool {
	return g.Busy >= 0 || g.MemUsed > 0 || g.TempC >= 0 || g.PowerW >= 0
}

// knownGPUs drops adapters without any reading.
func knownGPUs(gs []GPU) []GPU {
	var out []GPU
	for _, g := range gs {
		if g.Known() {
			out = append(out, g)
		}
	}
	return out
}

// GPUSampler reads GPU load and memory. It keeps state between calls (on
// Windows, an open performance counter query), so create one and reuse it.
// It must not be used from several goroutines at once.
type GPUSampler struct {
	state gpuState
}

// Read returns the current readings of every adapter it can see, or nil
// when the system offers none.
func (s *GPUSampler) Read() []GPU { return s.state.read() }

// Close frees what the sampler holds (on Windows, its counter query). A
// sampler that lives as long as the program need not be closed.
func (s *GPUSampler) Close() { s.state.close() }

// newGPU returns a GPU with every value unknown.
func newGPU(name string) GPU { return GPU{Name: name, Busy: -1, TempC: -1, PowerW: -1} }

// minDedicated is the smallest dedicated memory counted as a GPU's own.
// Integrated GPUs on Windows and Linux report a small reserve (often 512
// MB) as dedicated, but really use shared system memory, so their limit
// is not known.
const minDedicated = 1 << 30

// ModelMemory returns the memory a model can use on the GPU sd-server
// picks by default, and that GPU's name. bytes is 0 when it is not known.
// It may run a system tool, so call it off the UI goroutine.
func ModelMemory() (name string, bytes uint64) { return modelMemory() }

// integratedName matches integrated GPUs, which Windows and Linux report
// with their memory reserve as dedicated memory. The reserve can be set to
// 2 GB or more, but the GPU also uses shared memory, so it is no limit.
// Intel's Arc cards have a model number; the integrated Arc does not.
var integratedName = regexp.MustCompile(`(?i)intel.*(uhd|iris|hd graphics|arc\(tm\) graphics$)|radeon\(tm\) graphics$|radeon graphics$|radeon \d{3}m\b|vega \d+ graphics`)

// defaultGPU returns the dedicated GPU (at least minDedicated) that
// sd-server runs on by default. ggml picks the first dedicated GPU in its
// own device order, which only sd-server can list, so with two or more
// dedicated GPUs the default is not known.
func defaultGPU(gs []GPU) (string, uint64) {
	var found []GPU
	for _, g := range gs {
		if !integratedName.MatchString(g.Name) && g.MemTotal >= minDedicated {
			found = append(found, g)
		}
	}
	if len(found) != 1 {
		return "", 0
	}
	return found[0].Name, found[0].MemTotal
}
