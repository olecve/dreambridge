// Package modelinfo tells which model family a model or LoRA file belongs
// to, from the file's header, without loading it. A LoRA works only with
// models of its family, so the terminal UI shows both and warns when they
// do not match.
package modelinfo

import (
	"encoding/binary"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Family is a model family. LoRAs and models of different families do not
// work together.
type Family string

const (
	Unknown Family = ""
	SD15    Family = "SD 1.5"
	SD2     Family = "SD 2.x"
	SDXL    Family = "SDXL"
	SDXS    Family = "SDXS" // a distilled SD 1.5 relative, with its own UNet
)

// maxHeader bounds the safetensors header read. Checkpoints with thousands
// of tensors have headers of a few hundred KB.
const maxHeader = 64 << 20

// header is a safetensors file's JSON header.
type header struct {
	tensors  map[string][]int64 // name: shape
	metadata map[string]string
}

// readHeader reads a safetensors header: 8 bytes of length, then JSON.
func readHeader(path string) (header, bool) {
	// Only regular files (or links to them): opening a named pipe would
	// wait for a writer and freeze the picker.
	if st, err := os.Stat(path); err != nil || !st.Mode().IsRegular() {
		return header{}, false
	}
	f, err := os.Open(path)
	if err != nil {
		return header{}, false
	}
	defer f.Close()
	var n uint64
	if err := binary.Read(f, binary.LittleEndian, &n); err != nil || n == 0 || n > maxHeader {
		return header{}, false
	}
	raw := make([]byte, n)
	if _, err := io.ReadFull(f, raw); err != nil {
		return header{}, false
	}
	var entries map[string]json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return header{}, false
	}
	h := header{tensors: map[string][]int64{}, metadata: map[string]string{}}
	for name, v := range entries {
		if name == "__metadata__" {
			json.Unmarshal(v, &h.metadata)
			continue
		}
		var t struct {
			Shape []int64 `json:"shape"`
		}
		if json.Unmarshal(v, &t) == nil {
			h.tensors[name] = t.Shape
		}
	}
	return h, true
}

// byContext maps the cross-attention context size, the width of the text
// embeddings the UNet attends to, to the family: it is what makes a LoRA
// fit a model.
func byContext(n int64) Family {
	switch n {
	case 768:
		return SD15
	case 1024:
		return SD2
	case 2048:
		return SDXL
	}
	return Unknown
}

// isCrossAttnK reports whether a tensor name is a cross-attention key
// projection (attn2 to_k), in the original, diffusers or kohya naming.
func isCrossAttnK(name string) bool {
	n := strings.ToLower(name)
	return strings.Contains(n, "attn2") && (strings.Contains(n, "to_k") || strings.Contains(n, "k_proj"))
}

// ModelFamily returns the family of a model file: from a safetensors
// header's cross-attention weights, else from its name.
func ModelFamily(path string) Family {
	if f := ModelFamilyFromHeader(path); f != Unknown {
		return f
	}
	return byName(path)
}

// ModelFamilyFromHeader is ModelFamily from the file's header only, without
// the guess from its name: evidence enough to act on, not just to show.
func ModelFamilyFromHeader(path string) Family {
	if strings.EqualFold(filepath.Ext(path), ".safetensors") {
		if h, ok := readHeader(path); ok {
			for name, shape := range h.tensors {
				// model.diffusion_model....attn2.to_k.weight: [out, context]
				if isCrossAttnK(name) && strings.HasSuffix(name, ".weight") && len(shape) == 2 {
					if f := byContext(shape[1]); f != Unknown {
						if f == SD15 && isSDXS(path) {
							return SDXS
						}
						return f
					}
				}
			}
		}
	}
	return Unknown
}

// LoRAFamily returns the family a LoRA file is for: from its
// cross-attention weights, else from the architecture its trainer
// recorded, else from its name.
func LoRAFamily(path string) Family {
	if f := LoRAFamilyFromHeader(path); f != Unknown {
		return f
	}
	return byName(path)
}

// LoRAFamilyFromHeader is LoRAFamily from the file's header only, without
// the guess from its name.
func LoRAFamilyFromHeader(path string) Family {
	if strings.EqualFold(filepath.Ext(path), ".safetensors") {
		if h, ok := readHeader(path); ok {
			for name, shape := range h.tensors {
				// The down (A) matrix of a to_k LoRA: [rank, context].
				n := strings.ToLower(name)
				down := strings.Contains(n, "lora_down") || strings.Contains(n, "lora_a") || strings.Contains(n, "lora.down")
				if isCrossAttnK(name) && down && len(shape) == 2 {
					if f := byContext(shape[1]); f != Unknown {
						return f
					}
				}
			}
			if f := byMetadata(h.metadata); f != Unknown {
				return f
			}
			// A second text encoder and a UNet: SDXL. SD 3 also has a
			// second text encoder, but a transformer instead of a UNet.
			var te2, unet bool
			for name := range h.tensors {
				n := strings.ToLower(name)
				te2 = te2 || strings.Contains(n, "lora_te2_") || strings.Contains(n, "text_encoder_2")
				unet = unet || strings.Contains(n, "lora_unet_") || strings.HasPrefix(n, "unet.")
			}
			if te2 && unet {
				return SDXL
			}
		}
	}
	return Unknown
}

// byMetadata reads the architecture the modelspec standard and kohya's
// trainer record in a LoRA's metadata, like "stable-diffusion-xl-v1-base/lora"
// or "sd_v1". Only these architecture names count: a checkpoint's name,
// like "realisticVisionV20", carries release numbers that look like
// versions.
func byMetadata(meta map[string]string) Family {
	arch := strings.ToLower(meta["modelspec.architecture"])
	switch {
	case strings.HasPrefix(arch, "stable-diffusion-xl"):
		return SDXL
	case strings.HasPrefix(arch, "stable-diffusion-v2"):
		return SD2
	case strings.HasPrefix(arch, "stable-diffusion-v1"):
		return SD15
	}
	base := strings.ToLower(meta["ss_base_model_version"])
	switch {
	case strings.HasPrefix(base, "sdxl"):
		return SDXL
	case strings.HasPrefix(base, "sd_v2"):
		return SD2
	case strings.HasPrefix(base, "sd_v1"):
		return SD15
	}
	return Unknown
}

func isSDXS(path string) bool { return strings.Contains(strings.ToLower(filepath.Base(path)), "sdxs") }

// byName guesses from a file name, for files without a readable header
// (.ckpt, .gguf): "xl" means SDXL ("sd_xl_base", "DreamShaperXL"), unless it
// is SDXS; "1.5", "1-5" or "sd15" mean SD 1.5. Anything else is unknown.
func byName(path string) Family {
	n := strings.ToLower(filepath.Base(path))
	switch {
	case strings.Contains(n, "sdxs"):
		return SDXS
	case strings.Contains(n, "xl"):
		return SDXL
	case strings.Contains(n, "1.5") || strings.Contains(n, "1-5") || strings.Contains(n, "sd15"):
		return SD15
	}
	return Unknown
}

// Fits reports whether a LoRA of family lora works with a model of family
// model, and whether that is known.
func Fits(lora, model Family) (fits, known bool) {
	if lora == Unknown || model == Unknown {
		return false, false
	}
	return lora == model, true
}
