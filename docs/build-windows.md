# Build on Windows (Scoop)

The [release page](https://github.com/olecve/dreambridge/releases) has a ready-to-run Windows zip.
Build from source when you want the latest code.

All commands are for PowerShell.

## 1. Install tools

With [Scoop](https://scoop.sh):

```powershell
# Install Scoop, if you don't have it yet
Set-ExecutionPolicy -ExecutionPolicy RemoteSigned -Scope CurrentUser
Invoke-RestMethod -Uri https://get.scoop.sh | Invoke-Expression

scoop install git go gh
gh auth login                   # the repository is private
```

Go 1.25 needs Windows 10 or newer.

## 2. Build dreambridge

The Makefile uses Unix shell syntax, so on Windows run the Go commands directly:

```powershell
gh repo clone olecve/dreambridge
cd dreambridge
go vet ./...
go test ./...
go build -o dist\dreambridge.exe .\cmd\dreambridge
```

`go test -race` needs a C compiler on Windows, so it is left out here. The race tests run on macOS and Linux.

## 3. Get sd-server

**Recommended: use the official Vulkan build.** It works with AMD, Intel and NVIDIA GPUs.

```powershell
$tag = "master-1141-e637c7b"    # or a newer release from the releases page
$zip = "sd-master-$($tag.Split('-')[-1])-bin-win-vulkan-x64.zip"
mkdir third_party\sdcpp -Force | Out-Null
curl.exe -L -o "third_party\$zip" "https://github.com/leejet/stable-diffusion.cpp/releases/download/$tag/$zip"
Expand-Archive "third_party\$zip" -DestinationPath third_party\sdcpp -Force
```

The binary is `third_party\sdcpp\sd-server.exe`. Keep all the `.dll` files next to it.

**Optional: build sd-server from source.** This is not tested. You need:

- Visual Studio Build Tools with the "Desktop development with C++" workload
- The [Vulkan SDK](https://vulkan.lunarg.com/sdk/home#windows) from LunarG
- CMake and Ninja: `scoop install cmake ninja`

Then, in an "x64 Native Tools Command Prompt for VS":

```bat
git clone --depth 1 https://github.com/leejet/stable-diffusion.cpp third_party\stable-diffusion.cpp
cd third_party\stable-diffusion.cpp
git submodule update --init --depth 1 ggml thirdparty/libwebp thirdparty/libwebm examples/server/frontend
cmake -B build -G Ninja -DCMAKE_BUILD_TYPE=Release -DSD_VULKAN=ON
cmake --build build
```

The binary is then `third_party\stable-diffusion.cpp\build\bin\sd-server.exe`.

## 4. Run

Test without a model first:

```powershell
.\dist\dreambridge.exe -engine fake
```

Then with a model (the [Models](../README.md#models) section of the README has download links):

```powershell
.\dist\dreambridge.exe -engine sdserver `
  -sd-server-bin .\third_party\sdcpp\sd-server.exe `
  -- -m C:\dreambridge\models\sdxs.gguf
```

For SDXS, set the web UI to 1 step and CFG 1.
Other devices on the network can connect by default. Allow `dreambridge.exe` when Windows Firewall asks
(see [Firewall](../README.md#firewall)). Running `.\dist\dreambridge.exe` with no flags opens the setup menu.
