package tui

// CatalogModel is a model the setup menu offers to download.
type CatalogModel struct {
	Name string
	File string // saved under this name in the models folder
	URL  string
	Size int64 // bytes, for display
	Note string
	// GPUNeed is about how much GPU memory the model needs at its usual
	// image size, in bytes: its weights (from the file's tensor table)
	// plus working memory. 0 means not known.
	GPUNeed int64
}

const gib = 1 << 30

// Catalog is the predefined download list. All files are public on
// Hugging Face and load in stable-diffusion.cpp's sd-server.
var Catalog = []CatalogModel{
	{
		Name:    "SDXS-512 (test model)",
		File:    "sdxs-512-tinySDdistilled_Q8_0.gguf",
		URL:     "https://huggingface.co/concedo/sdxs-512-tinySDdistilled-GGUF/resolve/main/sdxs-512-tinySDdistilled_Q8_0.gguf",
		Size:    682847200,
		Note:    "tiny and fast, low quality; use 1 step, CFG 1",
		GPUNeed: gib, // 652 MiB of weights
	},
	{
		Name:    "Stable Diffusion 1.5",
		File:    "v1-5-pruned-emaonly-fp16.safetensors",
		URL:     "https://huggingface.co/Comfy-Org/stable-diffusion-v1-5-archive/resolve/main/v1-5-pruned-emaonly-fp16.safetensors",
		Size:    2132696762,
		Note:    "the classic base model; 512x512, 20 steps, CFG 7",
		GPUNeed: 5 * gib / 2, // 2035 MiB of weights
	},
	{
		Name:    "CyberRealistic (SD 1.5, final)",
		File:    "CyberRealistic_FINAL_FP16.safetensors",
		URL:     "https://huggingface.co/cyberdelia/CyberRealistic/resolve/main/CyberRealistic_FINAL_FP16.safetensors",
		Size:    2132651162,
		Note:    "photorealistic; 512x768, 25-30 steps, CFG 5",
		GPUNeed: 5 * gib / 2, // an SD 1.5 fp16 file, 2035 MiB of weights
	},
	{
		Name:    "SDXL base 1.0",
		File:    "sd_xl_base_1.0.safetensors",
		URL:     "https://huggingface.co/stabilityai/stable-diffusion-xl-base-1.0/resolve/main/sd_xl_base_1.0.safetensors",
		Size:    6938078334,
		Note:    "better quality, needs ~8 GB of GPU memory; 1024x1024, 25 steps, CFG 6",
		GPUNeed: 15 * gib / 2, // 6617 MiB of weights, 1024x1024
	},
	// The entries below have no tensor table read yet (no download was
	// allowed to check them); their GPUNeed follows their architecture
	// and file size, like the SD 1.5 and SDXL entries above.
	{
		Name:    "Pixel art: sprites and scenes (SD 1.5)",
		File:    "Public-Prompts-Pixel-Model.ckpt",
		URL:     "https://huggingface.co/PublicPrompts/All-In-One-Pixel-Model/resolve/main/Public-Prompts-Pixel-Model.ckpt",
		Size:    2132856622,
		Note:    `pixel art; put "pixelsprite" (sprites) or "16bitscene" (scenes) in the prompt; 512x512`,
		GPUNeed: 5 * gib / 2, // an SD 1.5 fp16 file
	},
	{
		Name:    "Pixel art sprite sheets (SD 1.5)",
		File:    "PixelartSpritesheet_V.1.ckpt",
		URL:     "https://huggingface.co/Onodofthenorth/SD_PixelArt_SpriteSheet_Generator/resolve/main/PixelartSpritesheet_V.1.ckpt",
		Size:    4265327726,
		Note:    `game character views: "PixelartFSS" front, "PixelartBSS" back, "PixelartLSS" left, "PixelartRSS" right`,
		GPUNeed: 9 * gib / 2, // an SD 1.5 file in fp32: twice the weights
	},
	{
		Name:    "Openjourney v4 (SD 1.5)",
		File:    "mdjrny-v4.safetensors",
		URL:     "https://huggingface.co/prompthero/openjourney/resolve/main/mdjrny-v4.safetensors",
		Size:    2132625462,
		Note:    `Midjourney-like art; put "mdjrny-v4 style" in the prompt; 512x512`,
		GPUNeed: 5 * gib / 2, // an SD 1.5 fp16 file
	},
	{
		Name:    "CyberRealistic XL Play v10 (SDXL)",
		File:    "CyberRealisticXLPlay_V10.0_FP16.safetensors",
		URL:     "https://huggingface.co/cyberdelia/CyberRealisticXL/resolve/main/CyberRealisticXLPlay_V10.0_FP16.safetensors",
		Size:    6938041288,
		Note:    "photorealistic SDXL; 1024x1024, 25-30 steps, CFG 7",
		GPUNeed: 15 * gib / 2, // an SDXL fp16 file, like SDXL base
	},
	{
		Name:    "DreamShaper XL Lightning (SDXL)",
		File:    "DreamShaperXL_Lightning-SFW.safetensors",
		URL:     "https://huggingface.co/Lykon/dreamshaper-xl-lightning/resolve/main/DreamShaperXL_Lightning-SFW.safetensors",
		Size:    6939220250,
		Note:    "fast all-round SDXL: 4-8 steps, CFG 2; 1024x1024",
		GPUNeed: 15 * gib / 2, // an SDXL fp16 file, like SDXL base
	},
}

// UpscalerCatalog are upscalers the picker offers to download into the
// models folder's "upscalers" folder. sd-server runs 4x ESRGAN (and MoSR)
// models; check that a new entry loads in a real sd-server first, since
// RealESRGAN x2plus and the UltraSharpV2 models do not.
var UpscalerCatalog = []CatalogModel{
	{
		Name: "RealESRGAN x4plus anime 6B",
		File: "RealESRGAN_x4plus_anime_6B.pth",
		URL:  "https://github.com/xinntao/Real-ESRGAN/releases/download/v0.2.2.4/RealESRGAN_x4plus_anime_6B.pth",
		Size: 17938799,
		Note: "4x, anime and illustrations; Local Dream's anime upscaler",
	},
	{
		Name: "4x-UltraSharp",
		File: "4x-UltraSharp.pth",
		URL:  "https://huggingface.co/Kim2091/UltraSharp/resolve/main/4x-UltraSharp.pth",
		Size: 66961958,
		Note: "4x, sharp detail for photos and art; an earlier version of Local Dream's realistic one",
	},
	{
		Name: "RealESRGAN x4plus",
		File: "RealESRGAN_x4plus.pth",
		URL:  "https://github.com/xinntao/Real-ESRGAN/releases/download/v0.1.0/RealESRGAN_x4plus.pth",
		Size: 67040989,
		Note: "4x, general photos",
	},
}

// LoRACatalog are LoRAs the picker offers to download into the models
// folder's "loras" folder. Each works only with its model family.
var LoRACatalog = []CatalogModel{
	{
		Name: "Pixel Art XL (LoRA for SDXL)",
		File: "pixel-art-xl.safetensors",
		URL:  "https://huggingface.co/nerijs/pixel-art-xl/resolve/main/pixel-art-xl.safetensors",
		Size: 170543052,
		Note: `SDXL models only; put "pixel art" in the prompt, then downscale 8x (nearest) for pixel-perfect art`,
	},
}
