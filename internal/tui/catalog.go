package tui

// CatalogModel is a model the setup menu offers to download.
type CatalogModel struct {
	Name string
	File string // saved under this name in the models folder
	URL  string
	Size int64 // bytes, for display
	Note string
}

// Catalog is the predefined download list. All files are public on
// Hugging Face and load in stable-diffusion.cpp's sd-server.
var Catalog = []CatalogModel{
	{
		Name: "SDXS-512 (test model)",
		File: "sdxs-512-tinySDdistilled_Q8_0.gguf",
		URL:  "https://huggingface.co/concedo/sdxs-512-tinySDdistilled-GGUF/resolve/main/sdxs-512-tinySDdistilled_Q8_0.gguf",
		Size: 682847200,
		Note: "tiny and fast, low quality; use 1 step, CFG 1",
	},
	{
		Name: "Stable Diffusion 1.5",
		File: "v1-5-pruned-emaonly-fp16.safetensors",
		URL:  "https://huggingface.co/Comfy-Org/stable-diffusion-v1-5-archive/resolve/main/v1-5-pruned-emaonly-fp16.safetensors",
		Size: 2132696762,
		Note: "the classic base model; 512x512, 20 steps, CFG 7",
	},
	{
		Name: "Stable Diffusion 1.5 Q4_0",
		File: "stable-diffusion-v1-5-pruned-emaonly-Q4_0.gguf",
		URL:  "https://huggingface.co/second-state/stable-diffusion-v1-5-GGUF/resolve/main/stable-diffusion-v1-5-pruned-emaonly-Q4_0.gguf",
		Size: 1566768416,
		Note: "quantized, for GPUs with little memory (Intel Macs); 512x512, 20 steps, CFG 7",
	},
	{
		Name: "CyberRealistic (SD 1.5, final)",
		File: "CyberRealistic_FINAL_FP16.safetensors",
		URL:  "https://huggingface.co/cyberdelia/CyberRealistic/resolve/main/CyberRealistic_FINAL_FP16.safetensors",
		Size: 2132651162,
		Note: "photorealistic; 512x768, 25-30 steps, CFG 5",
	},
	{
		Name: "SDXL base 1.0",
		File: "sd_xl_base_1.0.safetensors",
		URL:  "https://huggingface.co/stabilityai/stable-diffusion-xl-base-1.0/resolve/main/sd_xl_base_1.0.safetensors",
		Size: 6938078334,
		Note: "better quality, needs ~8 GB of GPU memory; 1024x1024, 25 steps, CFG 6",
	},
}
