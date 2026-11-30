package tui

import "github.com/olecve/dreambridge/internal/modelinfo"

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
	// Family is the model family of a model, or the one a LoRA is for. The
	// picker shows it for downloaded files whose header does not tell
	// (.ckpt, .gguf).
	Family modelinfo.Family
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
		Family:  modelinfo.SDXS,
	},
	{
		Name:    "Stable Diffusion 1.5",
		File:    "v1-5-pruned-emaonly-fp16.safetensors",
		URL:     "https://huggingface.co/Comfy-Org/stable-diffusion-v1-5-archive/resolve/main/v1-5-pruned-emaonly-fp16.safetensors",
		Size:    2132696762,
		Note:    "the classic base model; 512x512, 20 steps, CFG 7",
		GPUNeed: 5 * gib / 2, // 2035 MiB of weights
		Family:  modelinfo.SD15,
	},
	{
		Name:    "CyberRealistic (SD 1.5, final)",
		File:    "CyberRealistic_FINAL_FP16.safetensors",
		URL:     "https://huggingface.co/cyberdelia/CyberRealistic/resolve/main/CyberRealistic_FINAL_FP16.safetensors",
		Size:    2132651162,
		Note:    "photorealistic; 512x768, 25-30 steps, CFG 5",
		GPUNeed: 5 * gib / 2, // an SD 1.5 fp16 file, 2035 MiB of weights
		Family:  modelinfo.SD15,
	},
	{
		Name:    "SDXL base 1.0",
		File:    "sd_xl_base_1.0.safetensors",
		URL:     "https://huggingface.co/stabilityai/stable-diffusion-xl-base-1.0/resolve/main/sd_xl_base_1.0.safetensors",
		Size:    6938078334,
		Note:    "better quality, needs ~8 GB of GPU memory; 1024x1024, 25 steps, CFG 6",
		GPUNeed: 15 * gib / 2, // 6617 MiB of weights, 1024x1024
		Family:  modelinfo.SDXL,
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
		Family:  modelinfo.SD15,
	},
	{
		Name:    "Pixel art sprite sheets (SD 1.5)",
		File:    "PixelartSpritesheet_V.1.ckpt",
		URL:     "https://huggingface.co/Onodofthenorth/SD_PixelArt_SpriteSheet_Generator/resolve/main/PixelartSpritesheet_V.1.ckpt",
		Size:    4265327726,
		Note:    `game character views: "PixelartFSS" front, "PixelartBSS" back, "PixelartLSS" left, "PixelartRSS" right`,
		GPUNeed: 9 * gib / 2, // an SD 1.5 file in fp32: twice the weights
		Family:  modelinfo.SD15,
	},
	{
		Name:    "Openjourney v4 (SD 1.5)",
		File:    "mdjrny-v4.safetensors",
		URL:     "https://huggingface.co/prompthero/openjourney/resolve/main/mdjrny-v4.safetensors",
		Size:    2132625462,
		Note:    `Midjourney-like art; put "mdjrny-v4 style" in the prompt; 512x512`,
		GPUNeed: 5 * gib / 2, // an SD 1.5 fp16 file
		Family:  modelinfo.SD15,
	},
	{
		Name:    "CyberRealistic XL Play v10 (SDXL)",
		File:    "CyberRealisticXLPlay_V10.0_FP16.safetensors",
		URL:     "https://huggingface.co/cyberdelia/CyberRealisticXL/resolve/main/CyberRealisticXLPlay_V10.0_FP16.safetensors",
		Size:    6938041288,
		Note:    "photorealistic SDXL; 1024x1024, 25-30 steps, CFG 7",
		GPUNeed: 15 * gib / 2, // an SDXL fp16 file, like SDXL base
		Family:  modelinfo.SDXL,
	},
	{
		Name:    "DreamShaper XL Lightning (SDXL)",
		File:    "DreamShaperXL_Lightning-SFW.safetensors",
		URL:     "https://huggingface.co/Lykon/dreamshaper-xl-lightning/resolve/main/DreamShaperXL_Lightning-SFW.safetensors",
		Size:    6939220250,
		Note:    "fast all-round SDXL: 4-8 steps, CFG 2; 1024x1024",
		GPUNeed: 15 * gib / 2, // an SDXL fp16 file, like SDXL base
		Family:  modelinfo.SDXL,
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
// folder's "loras" folder. Each works only with its model family, named in
// brackets: SDXL ones for SDXL base, CyberRealistic XL and DreamShaper XL;
// SD 1.5 ones for SD 1.5, CyberRealistic, the pixel art models and
// Openjourney. Sizes checked with curl; all are public on Hugging Face.
var LoRACatalog = []CatalogModel{
	{
		Name:   "Pixel Art XL (LoRA for SDXL)",
		File:   "pixel-art-xl.safetensors",
		URL:    "https://huggingface.co/nerijs/pixel-art-xl/resolve/main/pixel-art-xl.safetensors",
		Size:   170543052,
		Family: modelinfo.SDXL,
		Note:   `SDXL models only; put "pixel art" in the prompt, then downscale 8x (nearest) for pixel-perfect art`,
	},
	{
		Name:   "Pixel Art Redmond (LoRA for SDXL)",
		File:   "PixelArtRedmond-Lite64.safetensors",
		URL:    "https://huggingface.co/artificialguybr/PixelArtRedmond/resolve/main/PixelArtRedmond-Lite64.safetensors",
		Size:   170540052,
		Family: modelinfo.SDXL,
		Note:   `SDXL models; "Pixel Art, PixArFK" in the prompt`,
	},
	{
		Name:   "Stickers Redmond (LoRA for SDXL)",
		File:   "StickersRedmond.safetensors",
		URL:    "https://huggingface.co/artificialguybr/StickersRedmond/resolve/main/StickersRedmond.safetensors",
		Size:   170540036,
		Family: modelinfo.SDXL,
		Note:   `SDXL models; die-cut stickers; "Stickers, sticker" in the prompt`,
	},
	{
		Name:   "3D Render Redmond (LoRA for SDXL)",
		File:   "3DRedmond-3DRenderStyle-3DRenderAF.safetensors",
		URL:    "https://huggingface.co/artificialguybr/3DRedmond-V1/resolve/main/3DRedmond-3DRenderStyle-3DRenderAF.safetensors",
		Size:   170540036,
		Family: modelinfo.SDXL,
		Note:   `SDXL models; 3D render look; "3D Render Style, 3DRenderAF" in the prompt`,
	},
	{
		Name:   "Clay Animation Redmond (LoRA for SDXL)",
		File:   "ClayAnimationRedm.safetensors",
		URL:    "https://huggingface.co/artificialguybr/ClayAnimationRedmond/resolve/main/ClayAnimationRedm.safetensors",
		Size:   170540036,
		Family: modelinfo.SDXL,
		Note:   `SDXL models; claymation; "Clay Animation, Clay" in the prompt`,
	},
	{
		Name:   "Toy Redmond (LoRA for SDXL)",
		File:   "ToyRedmond-FnkRedmAF.safetensors",
		URL:    "https://huggingface.co/artificialguybr/ToyRedmond-ToyLoraForSDXL10/resolve/main/ToyRedmond-FnkRedmAF.safetensors",
		Size:   681232508,
		Family: modelinfo.SDXL,
		Note:   `SDXL models; vinyl toy figures; "FnkRedmAF" in the prompt`,
	},
	{
		Name:   "Icons Redmond (LoRA for SDXL)",
		File:   "IconsRedmondV2-Icons.safetensors",
		URL:    "https://huggingface.co/artificialguybr/IconsRedmond-IconsLoraForSDXL-V2/resolve/main/IconsRedmondV2-Icons.safetensors",
		Size:   170540036,
		Family: modelinfo.SDXL,
		Note:   `SDXL models; app and game icons; "icredm" in the prompt`,
	},
	{
		Name:   "Pixel Art Redmond (LoRA for SD 1.5)",
		File:   "PixelArtRedmond15V-PixelArt-PIXARFK.safetensors",
		URL:    "https://huggingface.co/artificialguybr/pixelartredmond-1-5v-pixel-art-loras-for-sd-1-5/resolve/main/PixelArtRedmond15V-PixelArt-PIXARFK.safetensors",
		Size:   27216848,
		Family: modelinfo.SD15,
		Note:   `SD 1.5 models; "Pixel Art" in the prompt`,
	},
	{
		Name:   "Stickers Redmond (LoRA for SD 1.5)",
		File:   "StickersRedmond15Version-Stickers-Sticker.safetensors",
		URL:    "https://huggingface.co/artificialguybr/stickers-redmond-1-5-version-stickers-lora-for-sd-1-5/resolve/main/StickersRedmond15Version-Stickers-Sticker.safetensors",
		Size:   37862512,
		Family: modelinfo.SD15,
		Note:   `SD 1.5 models; "Stickers" in the prompt`,
	},
	{
		Name:   "Clay Animation Redmond (LoRA for SD 1.5)",
		File:   "ClayAnimationRedmond15-ClayAnimation-Clay.safetensors",
		URL:    "https://huggingface.co/artificialguybr/clayanimationredmond-1-5-version-clay-animation-lora-for-sd-1-5/resolve/main/ClayAnimationRedmond15-ClayAnimation-Clay.safetensors",
		Size:   37862512,
		Family: modelinfo.SD15,
		Note:   `SD 1.5 models; "Clay Animation" in the prompt`,
	},
	{
		Name:   "Icons Redmond (LoRA for SD 1.5)",
		File:   "IconsRedmond15V-Icons.safetensors",
		URL:    "https://huggingface.co/artificialguybr/icons-redmond-1-5v-app-icons-lora-for-sd-liberteredmond-sd-1-5/resolve/main/IconsRedmond15V-Icons.safetensors",
		Size:   27216848,
		Family: modelinfo.SD15,
		Note:   `SD 1.5 models; app and game icons; "icons" in the prompt`,
	},
	{
		Name:   "Storybook Redmond (LoRA for SD 1.5)",
		File:   "StoryBookRedmond15-KidsRedmAF-KidsBook.safetensors",
		URL:    "https://huggingface.co/artificialguybr/storybookredmond-1-5-version-storybook-kids-lora-style-for-sd-1-5/resolve/main/StoryBookRedmond15-KidsRedmAF-KidsBook.safetensors",
		Size:   27216856,
		Family: modelinfo.SD15,
		Note:   `SD 1.5 models; children's book illustration; "KidsRedmAF" in the prompt`,
	},
}
