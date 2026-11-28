package tui

// GPUMode is how much sd-server uses the GPU.
type GPUMode string

const (
	// ModeNormal runs everything on the GPU: fastest.
	ModeNormal GPUMode = "normal"
	// ModeSafe decodes images on the CPU, in tiles, which removes the
	// GPU's biggest load spike.
	ModeSafe GPUMode = "safe"
	// ModeIGPU runs on the computer's integrated (built-in) GPU instead of
	// the dedicated one: far less power, still much faster than the CPU.
	ModeIGPU GPUMode = "igpu"
	// ModeCPU does not use the GPU at all: slow, but it works when the GPU
	// crashes the computer, and it shows whether the GPU is the cause.
	ModeCPU GPUMode = "cpu"
)

// AllModes lists the modes in order of GPU load, as the mode menu shows them.
var AllModes = []GPUMode{ModeNormal, ModeSafe, ModeIGPU, ModeCPU}

// Next is the following mode in order of GPU load. Without an
// integrated GPU (hasIGPU false) that step is skipped.
func (m GPUMode) Next(hasIGPU bool) GPUMode {
	switch m {
	case ModeNormal:
		return ModeSafe
	case ModeSafe:
		if hasIGPU {
			return ModeIGPU
		}
		return ModeCPU
	case ModeIGPU:
		return ModeCPU
	default:
		return ModeNormal
	}
}

// Label is the mode's short name for the screen.
func (m GPUMode) Label() string {
	switch m {
	case ModeSafe:
		return "safe mode"
	case ModeIGPU:
		return "integrated GPU"
	case ModeCPU:
		return "CPU only"
	default:
		return "normal"
	}
}

// Explain says what the mode does, in one line.
func (m GPUMode) Explain() string {
	switch m {
	case ModeSafe:
		return "images are decoded on the CPU, in tiles, which is gentler on the GPU"
	case ModeIGPU:
		return "runs on the built-in GPU instead of the dedicated one: far less power, still much faster than the CPU"
	case ModeCPU:
		return "the GPU is not used at all; slow (minutes per SD 1.5 image), but it shows whether the GPU causes crashes"
	default:
		return "everything runs on the GPU, fastest"
	}
}
