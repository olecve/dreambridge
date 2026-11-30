package modelinfo

import (
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// writeSafetensors writes a header-only safetensors file: the family is
// read from the header, so no tensor data is needed.
func writeSafetensors(t *testing.T, name string, tensors map[string][]int64, meta map[string]string) string {
	t.Helper()
	h := map[string]any{}
	for k, shape := range tensors {
		h[k] = map[string]any{"dtype": "F16", "shape": shape, "data_offsets": []int{0, 0}}
	}
	if meta != nil {
		h["__metadata__"] = meta
	}
	raw, _ := json.Marshal(h)
	path := filepath.Join(t.TempDir(), name)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	binary.Write(f, binary.LittleEndian, uint64(len(raw)))
	f.Write(raw)
	return path
}

func TestModelFamilyFromCrossAttention(t *testing.T) {
	for _, c := range []struct {
		name    string
		context int64
		want    Family
	}{
		{"my-model.safetensors", 768, SD15},
		{"realistic.safetensors", 2048, SDXL}, // no "xl" in the name: the header tells
		{"sd21.safetensors", 1024, SD2},
		{"sdxs-512.safetensors", 768, SDXS},
	} {
		path := writeSafetensors(t, c.name, map[string][]int64{
			"model.diffusion_model.input_blocks.1.1.transformer_blocks.0.attn2.to_k.weight": {320, c.context},
			"model.diffusion_model.input_blocks.1.1.transformer_blocks.0.attn1.to_k.weight": {320, 320},
		}, nil)
		if got := ModelFamily(path); got != c.want {
			t.Errorf("%s with context %d: %q, want %q", c.name, c.context, got, c.want)
		}
	}
}

func TestLoRAFamily(t *testing.T) {
	cases := []struct {
		name    string
		tensors map[string][]int64
		meta    map[string]string
		want    Family
	}{
		{"kohya-sd15.safetensors", map[string][]int64{
			"lora_unet_down_blocks_0_attentions_0_transformer_blocks_0_attn2_to_k.lora_down.weight": {8, 768},
		}, nil, SD15},
		{"kohya-sdxl.safetensors", map[string][]int64{
			"lora_unet_input_blocks_4_1_transformer_blocks_0_attn2_to_k.lora_down.weight": {16, 2048},
		}, nil, SDXL},
		{"diffusers-sdxl.safetensors", map[string][]int64{
			"unet.down_blocks.1.attentions.0.transformer_blocks.0.attn2.to_k.lora_A.weight": {64, 2048},
		}, nil, SDXL},
		{"meta-only.safetensors", map[string][]int64{"x": {1}}, map[string]string{"ss_base_model_version": "sdxl_base_v1-0"}, SDXL},
		{"meta-sd15.safetensors", map[string][]int64{"x": {1}}, map[string]string{"modelspec.architecture": "stable-diffusion-v1/lora"}, SD15},
		{"te2-unet.safetensors", map[string][]int64{
			"lora_te2_text_model_encoder_layers_0_mlp_fc1.lora_down.weight": {8, 1280},
			"lora_unet_output_blocks_0_1_proj_in.lora_down.weight":          {8, 1280},
		}, nil, SDXL},
		{"sd3.safetensors", map[string][]int64{
			"text_encoder_2.text_model.encoder.layers.0.mlp.fc1.lora_A.weight": {8, 1280},
			"transformer.transformer_blocks.0.attn.to_k.lora_A.weight":         {8, 1536},
		}, nil, Unknown}, // a second text encoder, but no UNet: not SDXL
	}
	for _, c := range cases {
		path := writeSafetensors(t, c.name, c.tensors, c.meta)
		if got := LoRAFamily(path); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestFamilyFromNameWithoutAHeader(t *testing.T) {
	for name, want := range map[string]Family{
		"sd_xl_base_1.0.safetensors":          SDXL, // not a real file: no header to read
		"DreamShaperXL_Lightning.safetensors": SDXL,
		"sdxs-512-tinySDdistilled_Q8_0.gguf":  SDXS,
		"v1-5-pruned-emaonly-fp16.ckpt":       SD15,
		"Public-Prompts-Pixel-Model.ckpt":     Unknown,
		"CyberRealisticXLPlay_V10.0.ckpt":     SDXL,
	} {
		if got := ModelFamily(filepath.Join(t.TempDir(), name)); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
}

func TestFits(t *testing.T) {
	if f, ok := Fits(SDXL, SDXL); !ok || !f {
		t.Fatal("SDXL LoRA on SDXL")
	}
	if f, ok := Fits(SD15, SDXL); !ok || f {
		t.Fatal("SD 1.5 LoRA on SDXL")
	}
	if _, ok := Fits(Unknown, SDXL); ok {
		t.Fatal("unknown LoRA family")
	}
}

func TestAPipeIsNotRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pipe.safetensors")
	if err := mkfifo(path); err != nil {
		t.Skip("no named pipes here:", err)
	}
	done := make(chan Family, 1)
	go func() { done <- ModelFamily(path) }()
	select {
	case f := <-done:
		if f != Unknown {
			t.Fatalf("family %q for a pipe", f)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("reading a named pipe blocked")
	}
}

func TestLoRAShapesWinOverCheckpointNames(t *testing.T) {
	// Trained on an SD 1.5 checkpoint with "V20" in its name.
	path := writeSafetensors(t, "rv.safetensors", map[string][]int64{
		"lora_unet_down_blocks_0_attentions_0_transformer_blocks_0_attn2_to_k.lora_down.weight": {8, 768},
	}, map[string]string{"ss_sd_model_name": "realisticVisionV20_v20.safetensors"})
	if got := LoRAFamily(path); got != SD15 {
		t.Fatalf("family %q, want SD 1.5", got)
	}
	// Without shapes, a checkpoint name alone is not evidence.
	path = writeSafetensors(t, "name-only.safetensors", map[string][]int64{"x": {1}},
		map[string]string{"ss_sd_model_name": "realisticVisionV20_v20.safetensors"})
	if got := LoRAFamily(path); got != Unknown {
		t.Fatalf("family %q from a checkpoint name", got)
	}
}
