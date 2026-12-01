# dreambridge

> [!WARNING]
> **This is a personal experiment.** It is not a product, it is not supported, and it may change, break or disappear
> at any time. Nobody should expect anything from it: no fixes, no answers to issues, no releases on any schedule.
> Use it at your own risk.

An image generation HTTP API for your Mac or Windows PC, so a web UI or app can use a desktop GPU.

For now the API is the one the [Local Dream](https://github.com/xororz/local-dream) Android app uses, so the same
client works with both, and the Local Dream app can use `dreambridge` too. The API may drift from it later.

`dreambridge` does not generate images itself. It forwards each request to an **engine**:

| Engine | What it is | Needs |
|---|---|---|
| `fake` | Draws a test pattern. For testing a client with no model. | nothing |
| `sdserver` | [stable-diffusion.cpp](https://github.com/leejet/stable-diffusion.cpp)'s `sd-server` | `sd-server` and a model file |

```
web UI ──HTTP──▶ dreambridge ──HTTP──▶ sd-server ──▶ GPU
                 :8081 :8808           (Metal on macOS, Vulkan on Windows)
```

**Contents:** [Quick test](#quick-test-no-model) · [macOS setup](#macos-setup) · [Windows setup](#windows-setup) ·
[Terminal UI](#terminal-ui) · [Connect your web UI](#connect-your-web-ui) · [Firewall](#firewall) · [Models](#models) ·
[API](#api) · [Flags](#flags) ·
[Development](#development) · [Troubleshooting](#troubleshooting) · [Status](#status)

---

## Quick test (no model)

Needs Go 1.26 or newer.

```sh
git clone https://github.com/olecve/dreambridge && cd dreambridge
make build
./dist/dreambridge            # model picker: choose "Fake engine"
./dist/dreambridge -engine fake   # or skip the menu
```

The [dashboard](#dashboard) shows the addresses to connect to. In another terminal:

```sh
curl -N -X POST localhost:8081/generate -d '{"prompt":"a knight","steps":4,"output_format":"png"}'
```

You get four `progress` events, then a `complete` event with a base64 PNG.

---

## macOS setup

These steps are for Apple Silicon Macs. For an Intel Mac, see [docs/intel-mac.md](docs/intel-mac.md);
the [release page](https://github.com/olecve/dreambridge/releases) has a separate Intel package.
To build everything from source with Homebrew, see [docs/build-macos.md](docs/build-macos.md).

### 1. Install tools

```sh
brew install go cmake ninja   # ninja is optional, it makes builds faster
```

Xcode is not needed. The Command Line Tools are enough (`xcode-select --install`).

### 2. Get `sd-server`

**Option A: build it (recommended).** About 2 minutes on an M3:

```sh
make sdcpp-macos
```

This clones stable-diffusion.cpp into `third_party/` and builds it with Metal.
The binary is `third_party/stable-diffusion.cpp/build/bin/sd-server`.
Use `SDCPP_REF=<tag or commit> make sdcpp-macos` to pin a version.

**Option B: download a prebuilt build.** The [releases page](https://github.com/leejet/stable-diffusion.cpp/releases)
has a `...-bin-Darwin-macOS-...-arm64.zip` with `sd-server` and `libstable-diffusion.dylib`. Keep both files in the
same folder. macOS may block a downloaded binary; allow it in System Settings → Privacy & Security, or run
`xattr -d com.apple.quarantine sd-server libstable-diffusion.dylib`.

### 3. Get a model

See [Models](#models). The smallest working test model is 683 MB:

```sh
mkdir -p models
curl -L -o models/sdxs-512-q8.gguf \
  https://huggingface.co/concedo/sdxs-512-tinySDdistilled-GGUF/resolve/main/sdxs-512-tinySDdistilled_Q8_0.gguf
```

### 4. Run

```sh
make build
./dist/dreambridge
```

The model picker finds `sd-server` in `third_party/` and the models in `models/`. Pick the model with the arrow keys and Enter.
To skip the menu, name the model:

```sh
./dist/dreambridge -model models/sdxs-512-q8.gguf
```

- `dreambridge` starts `sd-server` itself. Arguments after `--` go to `sd-server`, for example `-- --vae-tiling`.
- The ports open right away. `GET /health` returns 503 until the model is loaded, then 200.
- `Ctrl+C` stops both `dreambridge` and `sd-server`.

Check it:

```sh
curl -s localhost:8081/health -w '%{http_code}\n'
curl -N -X POST localhost:8081/generate -d '{"prompt":"a red fox in snow","steps":1,"cfg":1,"output_format":"png"}'
```

---

## Windows setup

For a Windows PC with an AMD, Intel or NVIDIA GPU.
To build from source with Scoop, see [docs/build-windows.md](docs/build-windows.md).
`sd-server` uses Vulkan, which works on all three GPU brands with a normal driver.

### 1. Get `dreambridge.exe`

Build it on any machine with Go. Cross-compiling needs no extra tools:

```sh
make windows   # creates dist/windows-amd64/dreambridge.exe
```

Copy `dreambridge.exe` to the PC, for example to `C:\dreambridge\`.
The [release page](https://github.com/olecve/dreambridge/releases) also has a ready-made zip with
`dreambridge.exe` and `sd-server.exe` together; with it, skip step 2.

### 2. Get `sd-server.exe`

1. Open the [stable-diffusion.cpp releases page](https://github.com/leejet/stable-diffusion.cpp/releases).
2. Download `sd-master-<commit>-bin-win-vulkan-x64.zip` (about 31 MB).
3. Unzip **all** files into `C:\dreambridge\sdcpp\`. `sd-server.exe` needs the `.dll` files next to it.

```powershell
Expand-Archive .\sd-master-*-bin-win-vulkan-x64.zip -DestinationPath C:\dreambridge\sdcpp
```

There is also a `win-rocm` build for AMD GPUs. Vulkan is the safer choice for older Radeon cards (RDNA2, such as the RX 6000 series),
which ROCm on Windows may not support.

### 3. Get a model

Download a model into `C:\dreambridge\models\` (see [Models](#models)), or copy the files from your Mac:

```powershell
mkdir C:\dreambridge\models
curl.exe -L -o C:\dreambridge\models\sdxs-512-q8.gguf https://huggingface.co/concedo/sdxs-512-tinySDdistilled-GGUF/resolve/main/sdxs-512-tinySDdistilled_Q8_0.gguf
```

### 4. Run

The folder now looks like this:

```
C:\dreambridge\
  dreambridge.exe
  sdcpp\sd-server.exe  (and its .dll files)
  models\sdxs-512-q8.gguf
```

**Double-click `dreambridge.exe`.** The model picker finds `sd-server.exe` and the models; choose one with the arrow
keys and press Enter. Windows Firewall may ask about network access: allow it on private networks (see [Firewall](#firewall)).

Or start it from PowerShell with the model named, which skips the menu:

```powershell
cd C:\dreambridge
.\dreambridge.exe -model C:\dreambridge\models\sdxs-512-q8.gguf
```

Check it in a second PowerShell window:

```powershell
curl.exe -s http://localhost:8081/health
curl.exe -N -X POST http://localhost:8081/generate -d '{\"prompt\":\"a red fox in snow\",\"steps\":1,\"cfg\":1}'
```

---

## Update

A release package updates itself to the newest release with a script in its folder. Stop dreambridge first (`q`):
a running program is not replaced.

- **Windows:** double-click `update.bat`.
- **macOS:** run `./update.sh` in Terminal.

The script shows the installed and the newest version and asks before it downloads anything (`-y` on macOS or
`-Yes` on Windows skips the question). It checks the zip against the release's `SHA256SUMS`, then replaces the
program files only: `dreambridge`, the `sdcpp` folder, the start scripts and the READMEs. Your `models`, `logs`,
`outputs` and `settings.json` stay. The replaced files are kept in `.update/previous/` until the next update, so an
update can be undone by moving them back. On macOS a stopped download resumes when you run the script again.
Releases are pre-releases for now, and the script takes the newest of them.

## Terminal UI

`dreambridge` has a terminal UI, built with [Bubble Tea](https://github.com/charmbracelet/bubbletea). It works in the
macOS Terminal, iTerm2, Windows Terminal, PowerShell and the classic Windows console. (Git Bash/mintty is not a real
console; use one of the others there.)

### Choose a model

Started with no flags (or by double-click), it opens the model picker:

```
dreambridge v0.0.13  Choose a model

GPU mode: normal  (s: change it if the computer or the graphics driver crashes under load)

Models on this computer
› sdxs-512-tinySDdistilled_Q8_0.gguf          651 MB  SD 1.5
  CyberRealisticXLPlay_V10.safetensors       6.46 GB  SDXL

More
  ⬇ Get models, LoRAs and upscalers…
  Open a model file…
  Fake engine
  C:\dreambridge\models\sdxs-512-tinySDdistilled_Q8_0.gguf

 ↑  up   ↓  down   enter  choose   ?  menu   q  quit
```

The picker is for choosing a model. The line under the list tells more about the selected row: its folder, or what a
download is good for.

- **Models on this computer:** model files found in `models` folders next to `dreambridge`, in the current folder and
  in your home folder, each with its family (SD 1.5, SDXL…). `sd-server` is looked for in a `sdcpp` folder next to
  `dreambridge` (or in `third_party/` of a source checkout).
- **Get models, LoRAs and upscalers** (or `g`): a second list with the models to download, a **Paste a link…** entry,
  and the upscalers and LoRAs, installed or to download. See [Download models](#download-models). The download runs
  there with a progress bar; `esc` stops it and choosing it again resumes. `esc` goes back to the models.
- **Open a model file:** type or paste a path, or drag a file into the window.
- **Fake engine:** test images with no model, to check that a client can connect.
- **Menu** (`?`): GPU mode, LoRAs, Get, Rescan the model folders, Reset settings.

With `-model` or `-engine` on the command line, the picker is skipped.

### Dashboard

```
dreambridge v0.0.3  ● ready  engine: sd-server  model: sdxs-512-tinySDdistilled_Q8_0.gguf
CPU █░░░░░░░░░  13%   Memory ████████░░ 13.4 GB / 16.0 GB   sd-server 0.7 GB · 0% CPU
───────────────────────────────────────────────────────────────────────────────
Connect a client to:
  192.168.1.20    control :8808   generation :8081
  localhost       control :8808   generation :8081
Client selected: sdxs-512-tinySDdistilled_Q8_0 512x512  at 12:23:52
───────────────────────────────────────────────────────────────────────────────
Now   idle, waiting for requests
Last  512x512, 1 steps, 0.4s  (first step 310ms)
Total 3 done, 0 failed
Test  test image saved (512x512, 0.4s): C:\dreambridge\outputs\test-20261128-122354-seed42.png
───────────────────────────────────────────────────────────────────────────────
Requests
  12:23:54  192.168.1.31    POST /generate  200  0.4s
───────────────────────────────────────────────────────────────────────────────
Log  full log: C:\Users\you\AppData\Local\dreambridge\dreambridge-20261128-122349.log
  ...
 t  test image   m  change model   ?  menu   q  quit
```

### Saved settings

Your choices in the terminal UI survive a restart: the **GPU mode**, the **active LoRAs** with their weights, and
the **last model** you started (the picker starts with it selected; it does not start by itself). They are saved in
`settings.json` next to the `logs` folder, only when you change them. A mode flag (`-safe`, `-cpu-only`, `-igpu`)
and the automatic safe mode after a crash apply to that run only and are not saved. To go back to the defaults
(normal GPU mode, no LoRAs, no last model), choose **Reset settings** in the picker's menu (`?`, or press `x`) and confirm, or start with
`-reset-settings`.
The diagnostics report shows the file and what it holds.

**Touchscreen and mouse** (for example a handheld PC without a keyboard): tap a key in the key bar to press it; the
bar keeps only the main keys, and `?` opens the menu with all the others. It wraps onto more lines on a narrow screen,
so every key stays reachable. In a list (the picker, the menu, the LoRA menu, the GPU mode menu), the first tap on a row selects it and a tap on the selected row chooses it, like Enter. Swipe or turn
the mouse wheel to move through lists and scroll the log. Typing a path or a link needs the on-screen keyboard
(Windows: the touch keyboard button in the taskbar). Mouse input stops a plain drag from selecting text in the
terminal; hold Shift to select, or start with `-no-mouse`. On a handheld, the buttons can also be mapped to keys
(for example the D-pad to the arrow keys, A to Enter, B to Esc).

The key bar shows the main keys: `t`, `m`, `?` and `q`. **`?` opens the menu** with every other action of the screen
and its key: GPU mode, LoRAs, change model, test image, open the outputs folder, and **Diagnostics** (full log,
failures, analysis, report). Choose one with the arrow keys and Enter, a tap, or its key. All the keys below also
work without the menu.

| Key | Action |
|---|---|
| `?` | The **menu**; `esc` closes it |
| `w` | **LoRAs:** turn LoRAs on or off and set their weights (see [LoRAs](#loras)) |
| `s` | **GPU mode** menu: normal, safe, integrated GPU, CPU only; choosing one restarts the model (see [Safe mode and CPU only](#safe-mode-and-cpu-only)) |
| `t` | **Test:** generate one image through dreambridge's own API and save it in the `outputs` folder (see below) |
| `d` | Write a **diagnostics report** into the `outputs` folder (see [Diagnostics report](#diagnostics-report)) |
| `o` | Open the `outputs` folder, which also has a copy of every generated image in `images/` (see below) |
| `m` | Back to the model picker, to switch models. The ports stay open, so clients do not need to reconnect |
| `l` | Show the log full screen, or the dashboard again |
| `f` | Show recent failures with their likely cause and sd-server's last output (see [When something fails](#when-something-fails)) |
| `a` | **Analysis:** what looks suspicious in the current readings and in the logs of the last runs (see [Log analysis](#log-analysis)) |
| `↑` `↓` `PgUp` `PgDn` `Home` `End` | Scroll the log. `End` follows new lines again |
| `q` | Quit, after a confirmation. `Ctrl+C` quits at once |

- **Engine status:** `● starting`, `● checking`, `● not ready` (with the reason, for example while the model loads),
  `● ready`, `● generating`, or `● failed` when `sd-server` cannot start.
- **CPU and memory** of the whole computer, and of `sd-server` itself (its memory is roughly the model's size).
  `sd-server`'s CPU is in % of one core, so it goes above 100 % when it uses several cores. The bars turn yellow at
  60 % and red at 85 %. GPU use is not shown; on Apple Silicon, GPU memory is part of the memory figure.
- **GPU:** one line per GPU with its load, memory in use, and where the system reports them, temperature and power, for example
  `GPU AMD Radeon RX 7600 97% · 6.1/8.0 GB · 81 °C · 92 W`. Windows reports load and memory (the same counters as
  Task Manager); temperature and power come from LibreHardwareMonitor when it runs (see below); Linux reports all
  four for AMD GPUs; macOS reports load.
- **GPU temperature and power on Windows:** Windows does not report them itself. Install the free
  [LibreHardwareMonitor](https://github.com/LibreHardwareMonitor/LibreHardwareMonitor), start it, and turn on
  **Options → Remote Web Server → Run** (port 8085). dreambridge then reads its sensors and shows each GPU's
  temperature and power; without it, nothing changes.
- **Power:** `AC` or `battery 85%` on laptops. On battery, while a model runs, a warning asks to plug in the charger:
  a GPU at full load can draw more power than the battery gives, which can crash the computer.
- **Requests** shows who calls `dreambridge`, by IP. Frequent `/health` and `/status` polls are hidden.
- **The full log**, including `sd-server`'s output, is written to a file per run, `dreambridge-<date>-<time>.log`,
  in a **`logs` folder next to `dreambridge`**. If that folder cannot be written (for example under Program Files),
  the logs go to `~/Library/Caches/dreambridge/` on macOS, `%LocalAppData%\dreambridge\` on Windows and
  `~/.cache/dreambridge/` on Linux. The last 10 runs are kept, so the log of a run that crashed is still there after a restart. Plain and
  `-test` mode write the same file. Lines are flushed to disk at once for warnings and errors and within a second
  otherwise, and generations log their progress at 25, 50 and 75 % and when the result is sent, so even after the
  whole computer crashed, the log shows how far the last generation got. A `monitor` line with CPU, memory,
  sd-server, power and GPU readings is logged every 5 s during a generation and every 30 s otherwise: the last one
  before a crash shows what the hardware was doing.
- Use `-plain` for normal log lines instead, for example when running as a service. Plain output is also used
  automatically when the output is not a terminal.

### Safe mode and CPU only

Some computers crash, restart, or reset the graphics driver under the GPU's heaviest load, often a laptop on battery,
an outdated driver, an undervolt, or too much heat. The GPU mode sets how much `sd-server` uses the GPU:

| Mode | sd-server options | What it does |
|---|---|---|
| **normal** | – | Everything on the GPU: fastest |
| **safe** | `--vae-tiling --backend vae=cpu` | The last step of each image, decoding it (the VAE, the biggest single burst of GPU work), runs on the CPU in tiles |
| **integrated GPU** | `--backend vulkanN` (the built-in GPU, found with `sd-server --list-devices`) | Runs on the computer's built-in GPU instead of the dedicated one: far less power, still much faster than the CPU. Offered only when the computer has one. dreambridge looks for it when you open the GPU mode menu, not at startup, since the check loads the GPU driver |
| **CPU only** | `--backend cpu --vae-tiling` | The GPU is not used at all. Slow (minutes per SD 1.5 image), but it works when the GPU crashes the computer, and it shows whether the GPU is the cause |

- `s` (or **GPU mode** in the menu, `?`) opens a menu with the four modes and what each does; pick one with the arrow keys and Enter. From the model
  picker it applies to the next model; from the dashboard the running model restarts with it. The integrated GPU is
  shown as not available on computers without one.
- Start in a mode with `-safe`, `-igpu` or `-cpu-only`. Your own sd-server arguments after `--` come after the mode's, so
  they can override them.
- The dashboard header shows `safe mode` or `CPU only` while one is on.
- **After a crash, safe mode turns on by itself.** dreambridge keeps a small marker file while it runs and removes it
  at a clean exit. If the marker is still there at the next start, the previous run ended abruptly (the computer
  crashed or restarted, the power went off, or dreambridge was killed). Then safe mode is on for the new run, unless
  a mode was given on the command line, and the picker, the dashboard and the failure list (`f`) say so, with the
  model and mode that were in use.

dreambridge cannot limit the GPU's power itself; if the computer still crashes, plug in the charger, update the GPU
driver, and check Event Viewer (Windows Logs → System) for "Kernel-Power 41" or a "BugCheck" naming a driver.

### When something fails

dreambridge records every failure: `sd-server` that cannot start or crashes, a failed generation, a failed download.
Each record has the error, the model, the last 30 lines of `sd-server`'s output at that moment, and a **likely
cause** in plain words when the error is a known one, for example:

- the GPU or the computer ran out of memory;
- `sd-server` cannot read the model file (incomplete download, unsupported type, missing text encoder or VAE);
- a library (`.dll`) is missing next to `sd-server.exe`, or the binary is for another CPU (Apple Silicon build on an Intel Mac);
- Vulkan or Metal cannot use the GPU;
- `sd-server` was killed by the system, usually for using too much memory;
- a download needs a login, or the link is a web page.

The dashboard shows the latest failure and its likely cause under the header; `f` lists the recent ones with
`sd-server`'s output. In plain and `-test` mode the failure is logged with the same hint, and `-test` prints the
last `sd-server` output when it fails:

```
Failure (generate): sd-server error (HTTP 400): cannot read model family from 'models/model.gguf'
Likely cause: sd-server could not load this model. The file may be incomplete (download it again), ...
Last sd-server output:
  ...
  [W] unknown format models/model.gguf --- model_loader.cpp:240
```

### Diagnostics report

When something does not work, a report collects everything needed to find out why, in one text file:

- dreambridge's version, the OS, CPU and memory, and the **GPU and driver** (from `system_profiler` on macOS,
  `Win32_VideoController` on Windows, `lspci` on Linux);
- the `sd-server` path and version, the model file and size, its settings and the engine's health;
- the network addresses, listening ports and the devices that connected;
- recent requests and the last generation's timing;
- recent failures with their likely cause and `sd-server`'s output;
- the [log analysis](#log-analysis) of the last runs;
- the last 200 lines of the log.

Your home folder is shown as `~`, and anything that looks like a token or key is masked. Prompts are never logged.

- In the dashboard, press `d`. The file is `outputs/dreambridge-report-<time>.txt`.
- If dreambridge itself does not start, run `dreambridge -report`. It writes the system and `sd-server` parts and
  the log of the last run.

### Log analysis

dreambridge reads the logs of its last 10 runs and points out what looks suspicious:

- a run that **ended abruptly** (the computer restarted or the program was killed), and how far it got: at the start
  of a generation, at step 5 of 20, or while idle. Each run logs `dreambridge stopped` when it ends normally, so a
  log without it ended abruptly. Logs of v0.0.5 and older do not always log their end; their runs show as "end
  unknown" and are not counted;
- the **last readings** before that crash: a hot GPU (85 °C or more), GPU memory or RAM 95 % full, or battery power;
- a **pattern**, for example "3 of the last 4 runs ended abruptly. All of them ran a model on the dedicated GPU, while
  runs on the integrated GPU or CPU only ended cleanly". Only runs with a local model on `sd-server` count,
  and not those whose own arguments after `--` choose `--backend`; this shows a correlation, not a proven cause;
- **errors** from the logs, with their likely cause;
- on Windows, **what Windows recorded** about the crash (see below).

**Windows crash records.** When the whole computer restarts, dreambridge's log only shows that it stopped. Windows
records why in its System event log, and dreambridge reads those records of the last 14 days with the built-in
`wevtutil` tool (no admin rights needed):

| Record | What it means |
|---|---|
| Kernel-Power 41 | Windows restarted without shutting down. Without a stop code: a power cut, a hard reset, a hang, or a blue screen Windows could not save |
| Blue screen (BugCheck 1001, or 41 with a stop code) | Named by its stop code, for example `VIDEO_TDR_FAILURE` (the GPU driver) or `WHEA_UNCORRECTABLE_ERROR` (hardware) |
| WHEA-Logger | The CPU, GPU or PCIe bus reported a hardware error: often unstable power, heat or an undervolt |
| Display 4101 | The GPU driver stopped responding and Windows reset it |
| EventLog 6008 | The previous shutdown was unexpected |

Each run lists the records of its time, and a run that ended abruptly also those of the restart that followed: when
the shutdown time in record 6008 matches the end of its log, or, without that record, when the computer came back
within two hours. The
finding about the crash says what Windows logged and what to try. A list of all crash records of the last 14 days,
also those without dreambridge (for example during a game), follows the runs.

Across crashes, the analysis says when the records of every recorded crash point at the same cause (a hardware error,
the GPU driver, another blue screen, or unclean restarts without a stop code), and counts unexpected restarts while dreambridge was not running:
if those happen too, the computer is the problem, not dreambridge's load.

Where to see it:

- The dashboard shows the most serious finding in one line: `⚠ Analysis: … (a: details)`.
- Press `a` for the analysis screen. It also checks the current readings (a hot GPU, nearly full memory, battery),
  and lists the recent runs. The logs are read again each time it opens.
- `dreambridge -check-logs` prints the same analysis and exits, without starting anything.
- The diagnostics report includes it.

The repository's issue form ("Something does not work") asks for this file, the `-test` result, the computer, the
model and the client.

### Test that it works

The test sends a real `/generate` request to dreambridge itself, the same way a client does, so it checks the HTTP
API, the engine and the model together. It uses a fixed prompt and seed 42, with the model's own settings (for example
1 step and CFG 1 for SDXS, 1024×1024 for SDXL), and saves the result as `outputs/test-<time>-seed42.png`.

- In the dashboard, press `t`. The result line shows the file and the generation time.
- Without the UI, add `-test`: dreambridge starts the model, waits until it is ready, generates one image, prints the
  file and the timing, and exits with code 0 (or 1 on failure):

  ```sh
  ./dreambridge -model models/sdxs-512-tinySDdistilled_Q8_0.gguf -test
  ```

The test also warns when the image is a single color, which usually means a broken model, a wrong VAE, or wrong
settings.

---

## Connect your web UI

Point the web UI at the machine running `dreambridge`, the same way you point it at the phone:

| Port | Use | Flag |
|---|---|---|
| **8081** | Generation: `/generate`, `/health`, `/tokenize`, `/upscale` | `-port` |
| **8808** | Host-mode control: `/info`, `/models`, `/select`, `/status`, `/stop` | `-control-port` (`0` turns it off) |

- **Same machine:** `http://localhost:8081`.
- **Another device on the LAN** (a phone, another PC): use the computer's IP that the dashboard shows,
  for example `http://192.168.1.20:8081`. The Local Dream app, as a client of the same API, takes just the IP and
  uses 8808 and 8081 itself; it always sends generation requests to port 8081, so keep `-port` at 8081 for it.
- **Host mode:** a client that calls `/select` sees `running` in `/status` as soon as `sd-server` has a model.
- **Switching models from the client:** `/models` lists the model in use first, then every other model file in the
  models folders (named by file name, without the extension). Selecting another one with `/select` starts it the way
  the picker would, in the current GPU mode; `/status` says `starting` until it has loaded, or `error` with the
  reason. The dashboard follows. Switching is off without `sd-server`, with an `sd-server` you started yourself
  (`-sd-url`), and with `-model-id`. Anyone who can reach the control port can switch models.
- Set what the catalog shows for the model in use with `-model-id`, `-model-name`, `-model-size`, `-sdxl` and the
  `-default-*` flags.

`dreambridge` listens on all network interfaces. There is no authentication, so run it only on a network you trust. Use `-local-only` to accept connections from this computer only.

### Firewall

Other devices can only connect when the computer's firewall lets them in. Both ports are TCP: 8081 and 8808.

- **macOS:** when asked "Do you want the application dreambridge to accept incoming network connections?", click Allow.
  If you missed it: System Settings → Network → Firewall → Options, add `dreambridge` and set it to allow.
- **Windows:** when Windows Defender Firewall asks, allow access on **private** networks. If you missed it:
  Windows Security → Firewall & network protection → Allow an app through firewall → add `dreambridge.exe`.
  Make sure your Wi-Fi is set to a private network, not public.

To check from the other device, open `http://<computer IP>:8808/info` in its browser. You should see
`{"app":"localdream",...}`.

The dashboard shows which devices have reached dreambridge, by IP, and when they last used the control and the
generation port ("Connected devices: …"); plain mode logs "new device connected". If the phone's attempts never show
up there while `localhost` works, the request does not reach the computer: check the IP, the firewall, and that both
devices are on the same network (some guest Wi-Fi networks block devices from seeing each other).

---

## Models

`sd-server` loads standard model files: `.safetensors`, `.ckpt` and `.gguf`.

### Download models

**⬇ Get models, LoRAs and upscalers…** in the model picker (or `g`) lists predefined models under **Models to
download**, all public files on Hugging Face, and a **Paste a link…** entry: SDXS-512, Stable Diffusion 1.5, CyberRealistic, SDXL base 1.0, and these non-anime styles:

| Model | Size | Use |
|---|---|---|
| Pixel art: sprites and scenes (SD 1.5) | 2.1 GB | Put `pixelsprite` (sprites) or `16bitscene` (scenes) in the prompt. Not pixel-perfect: a pixelate filter afterwards cleans it up |
| Pixel art sprite sheets (SD 1.5) | 4.3 GB | Game character views: `PixelartFSS` front, `PixelartBSS` back, `PixelartLSS` left, `PixelartRSS` right. Stored in fp32, so it needs about 4.5 GB of GPU memory |
| Openjourney v4 (SD 1.5) | 2.1 GB | Midjourney-like art; put `mdjrny-v4 style` in the prompt |
| CyberRealistic XL Play v10 (SDXL) | 6.9 GB | Photorealistic SDXL; 25–30 steps, CFG 7 |
| DreamShaper XL Lightning (SDXL) | 6.9 GB | Fast all-round SDXL: 4–8 steps, CFG 2 (its catalog defaults are 6 steps, CFG 2) |

These four have not been tried in a real `sd-server` yet; tell us if one does not load. For a ZX Spectrum or other
retro look, generate with a pixel art model and reduce the result to that machine's palette afterwards.

- Choose a predefined model, or **Paste a link…** and paste (Ctrl+V, Cmd+V, or right-click in the Windows console).
- **Links that work:** a direct file link; a Hugging Face file page (`.../blob/main/file.safetensors` is turned into
  the download link); a Civitai download link, or a Civitai page link that names a version (`?modelVersionId=...`).
- **Logins:** some files need an account. Set `HF_TOKEN` (Hugging Face) or `CIVITAI_TOKEN` (Civitai) before starting
  `dreambridge`, for example `set CIVITAI_TOKEN=...` in the Windows console or `export CIVITAI_TOKEN=...` on macOS.
- Files go to the first `models` folder found, or a new `models` folder next to `dreambridge`.
- The download shows a progress bar with the current speed (of the last few seconds). `esc` stops it; choosing the
  same download again resumes it from where it stopped.
- **Unstable connections** (Wi-Fi on a laptop or handheld): a download whose connection drops, or stalls with no data
  for 30 seconds, resumes by itself from where it stopped, up to five times with pauses of 2 to 30 seconds; the line
  under the progress bar says so ("connection stalled …; resuming in 4s (2/5)"). Only a lasting problem stops it. If
  it keeps happening, turn off power saving for the Wi-Fi adapter and keep the computer from sleeping.
- When it finishes, the picker goes back to the models, with the new one selected; press Enter to start it.
- **Fits this GPU?** The picker marks each predefined model `✓ fits` or `too big for this GPU`, and on a model that
  does not fit, says how much GPU memory it needs. The GPU's memory comes from `system_profiler` on a Mac (an Intel
  Mac's VRAM; two thirds of the RAM on Apple Silicon, about what Metal gives one program), the dedicated memory on
  Windows, and the `amdgpu` driver on Linux. A model's need is its weights, read from the file's tensor table, plus
  working memory: about 1 GB for SDXS, 2.5 GB for SD 1.5, 7.5 GB for SDXL. There are no marks when the memory is not
  known (a PC with only an integrated GPU, which also uses shared memory, or with two dedicated GPUs, where only
  sd-server knows which one it uses), in CPU only mode, or in integrated GPU mode. The diagnostics report shows the
  value as `gpu memory for models`.

### LoRAs

A LoRA is a small add-on file (usually 10–300 MB) that teaches a model a style, a character or a concept, for example
pixel art, without replacing the model. It is applied on top of the model at a chosen weight.

- **Where they go:** a `loras` folder inside a models folder, for example `models/loras/` (subfolders are fine). The
  picker's Get list (`g`) shows them in their own **LoRAs** group and offers some to download, each named with its model family:

  | For | LoRAs to download (trigger words in the prompt) |
  |---|---|
  | SDXL models (CyberRealistic XL, DreamShaper XL, SDXL base) | Pixel Art XL (`pixel art`), Pixel Art Redmond (`Pixel Art, PixArFK`), Stickers (`Stickers, sticker`), 3D Render (`3D Render Style, 3DRenderAF`), Clay Animation (`Clay Animation, Clay`), Toy (`FnkRedmAF`), Icons (`icredm`) |
  | SD 1.5 models (SD 1.5, CyberRealistic, the pixel art models, Openjourney) | Pixel Art (`Pixel Art`), Stickers (`Stickers`), Clay Animation (`Clay Animation`), Icons (`icons`), Storybook (`KidsRedmAF`) |

- **Choosing them:** the API has no LoRA field, so clients cannot choose LoRAs; press `w` (in the picker or on the dashboard), or
  choose **LoRAs** in the menu (`?`). Enter or Space turns a LoRA on (at weight 0.8) or off; ← and → change its weight in steps of 0.1. Active LoRAs apply to every
  generation from the next one, and the dashboard shows them. They stay chosen while dreambridge runs, also across
  model switches, but not after a restart.
- **Matching the model:** a LoRA works only with its model family: SD 1.5 LoRAs with SD 1.5 models, SDXL LoRAs (like
  Pixel Art XL) with SDXL models. A mismatch fails the generation or gives garbage. dreambridge shows the families:
  the picker lists each model's family ("SDXL · …") and the family each LoRA is for ("for SD 1.5 models"); the
  dashboard shows the running model's family; the LoRA menu marks each LoRA ✓ (fits) or ⚠ (another family), and
  warns when you turn on one that does not fit; the picker warns before you start a model that an active LoRA does not
  fit. A LoRA known to be for another family is **not sent** with generations (the dashboard shows it as "not
  applied"), so no generation runs with a mismatch; it applies again with a model it fits. "Known" means both
  families come from the files' headers or the download list: a family guessed from a file name only gives a "may
  not fit" warning, and the LoRA is still sent, so a guess never drops a LoRA that works. The family comes from the file's header (the width of the text
  embeddings the model attends to: 768 for SD 1.5, 2048 for SDXL, or the base model a LoRA's trainer recorded), else
  from the catalog entry the file came from, else from its name; otherwise it shows as "type unknown".
- **Did it work?** With LoRAs on, each generation logs `loras sent` with its request ID and the LoRAs and weights
  sent (or `none` when all were left out). After a generation the dashboard shows what `sd-server` reported for
  each LoRA: `✓ applied 722/722`, or a warning when it applied none of a LoRA's parts or skipped some (usually
  another model family). The diagnostics report has the same numbers. If a LoRA is applied but changes little, add
  its trigger word and raise its weight.
- **Trigger words:** many LoRAs need a word in the prompt, given on their download page (Pixel Art XL: `pixel art`).
- **Weight:** 0.6–1.0 is usual. Lower is subtler; above 1 often overdoes it. Several LoRAs can be on at once, but
  their effects add up, so lower each one.
- **How it works:** `sd-server` ignores `<lora:…>` tags in the prompt, so dreambridge sends the chosen LoRAs in the
  request and starts `sd-server` with `--lora-model-dir` over the LoRA folder (the first models folder that has one).

### Upscalers

A client sends an image to `/upscale` and gets it back 4× larger. The upscaler is a separate,
small model; the client chooses which one each time, from the list dreambridge offers.

- **Where they go:** an `upscalers` folder inside a models folder, for example `models/upscalers/`. The picker's Get list
  (`g`) shows them in their own **Upscalers** group and does not offer them as diffusion models. A link there must point to a
  file inside the same models folder: `sd-server` loads upscalers only from there, so other links are not listed.
- **Download:** the Upscalers group offers three that `sd-server` runs (each checked in a real `sd-server`):

  | Upscaler | Size | Good for |
  |---|---|---|
  | RealESRGAN x4plus anime 6B | 18 MB | Anime and illustrations |
  | 4x-UltraSharp | 67 MB | Sharp detail in photos and art |
  | RealESRGAN x4plus | 67 MB | General photos |

- **Which files work:** `sd-server` runs 4× ESRGAN models (`.pth` or `.safetensors`) and MoSR models. Others do not
  load, for example RealESRGAN x2plus or the 4x-UltraSharpV2 models. The failure then says so.
- **Only 4×:** the result is always 4× the input; a client makes smaller sizes by shrinking it.
  `sd-server` makes at most 64 megapixels, so the input may have at most 4,194,304 pixels (for example 2048×2048 or
  1024×4096). Upscaling an upscaled image again therefore works from 512×512 (to 2048, then 8192), not from 1024×1024;
  it is slow, needs a lot of memory, and mostly sharpens the first pass's artifacts.
- **How it works:** `sd-server` has no upscale endpoint, so dreambridge sends a small job to its DGL API (load the
  upscaler, upscale the image, return a PNG) and starts `sd-server` with `--model-dir` over the folders that hold the
  upscalers, since those jobs load models only from there. Upscalers are found when a model starts: after downloading
  one, start the model again to offer it. With an `sd-server` you started yourself (`-sd-url`), upscaling is off.

### Good starting points

| Model | Size | Settings | Notes |
|---|---|---|---|
| [SDXS-512 Q8_0](https://huggingface.co/concedo/sdxs-512-tinySDdistilled-GGUF) | 683 MB | `steps 1`, `cfg 1` | Smallest. Very fast, low quality. Good for checking the setup |
| [SD 1.5 fp16](https://huggingface.co/Comfy-Org/stable-diffusion-v1-5-archive) (`v1-5-pruned-emaonly-fp16.safetensors`) | 2.1 GB | 20 steps, cfg 7, 512×512 | The same family the phone runs, so timings are comparable |
| SDXL fine-tunes | ~6.5 GB | 20–30 steps, cfg 5–7, 1024×1024 | Better quality. Tight on 8 GB GPUs |
| FLUX.2 Klein, Qwen Image, Z-Image | varies | see the stable-diffusion.cpp docs | Need extra files (text encoder, VAE) passed as more `sd-server` arguments |

For models that need several files, pass them after `--` the way the
[stable-diffusion.cpp model docs](https://github.com/leejet/stable-diffusion.cpp/tree/master/docs/models) describe,
for example `-- --diffusion-model ... --vae ... --llm ...`.

**Important for 1-step models:** the web UI sends its own `steps` and `cfg`. For SDXS, set the UI to 1 step and CFG 1,
or the image comes out wrong. The `-default-steps` and `-default-cfg` flags only change what `/models` suggests.

### What to use on this computer

Starting points by computer, worked out from the models' sizes. Two findings come from real hardware so far: SD 1.5
fp16 does not fit an Intel Mac's Iris Plus GPU (CPU only works but is very slow), and a gaming laptop that restarted
under load on its dedicated GPU ran fine on its integrated GPU and CPU only.

| Computer | GPU memory | Model | GPU mode |
|---|---|---|---|
| Apple Silicon Mac, 8 GB | shared with RAM | SD 1.5 fp16 | normal |
| Apple Silicon Mac, 16 GB or more | shared with RAM | SDXL, or SD 1.5 | normal |
| Intel Mac with Iris or UHD graphics | about 1.5 GB | SDXS; SD 1.5 only with CPU only (very slow) | normal for SDXS |
| Intel Mac with an AMD GPU | 4–8 GB | SD 1.5 fp16 (Metal on AMD GPUs is not tested) | normal |
| Windows or Linux, GPU with 8 GB or more | 8 GB+ | SD 1.5, SDXL | normal; safe if the computer restarts |
| Windows or Linux, GPU with 4–6 GB | 4–6 GB | SD 1.5 fp16 | safe |
| Only an integrated GPU | shared with RAM | SD 1.5 fp16, or SDXS if it does not fit | integrated GPU on a PC, normal on a Mac |
| No usable GPU | – | SDXS (1 step, CFG 1) | CPU only |

- The model picker marks which predefined models fit this computer's GPU (see [Download models](#download-models)).
- A model that does not fit fails with an error such as `cannot make enough memory available` or `out of memory`;
  the failure's likely cause says so. Choose a smaller model from the list rather than CPU only, which is very slow.
- If the whole computer restarts or the screen goes black during a generation, see
  [Safe mode and CPU only](#safe-mode-and-cpu-only) and [Log analysis](#log-analysis).

---

## API

For now the API is compatible with Local Dream's backend (`app/src/main/cpp/src/main.cpp` and `RequestParser.hpp` in
the Local Dream repo), so clients of either work with both. It may drift from it later.

### `POST /generate`

JSON body:

| Field | Default | Notes |
|---|---|---|
| `prompt` | required | |
| `negative_prompt` | `""` | |
| `steps` | 20 | 1–150 |
| `cfg` | 7.5 | |
| `seed` | random | Unsigned 32-bit. Negative means random |
| `width`, `height` | 512 | 64–4096, multiples of 8. `size` sets both |
| `scheduler` | `dpm` | `dpm`, `euler_a`, `euler`, `lcm`, `dpm_sde`, each optionally with `_karras` |
| `image` | – | img2img source: base64 PNG/JPEG, `data:` prefix allowed. Resized to `width`×`height` |
| `mask` | – | Inpainting mask, same format. White marks the area to repaint. Needs `image` |
| `denoise_strength` | 0.6 | 0–1, for img2img |
| `show_diffusion_process` | false | Ask for preview images in `progress` events |
| `show_diffusion_stride` | 1 | One preview every N steps |
| `preview_format`, `output_format` | `raw` | `raw`, `png` or `jpeg` |

Response: a `text/event-stream`:

```
event: progress
data: {"type":"progress","step":1,"total_steps":20}

event: complete
data: {"type":"complete","image":"<base64>","format":"png","seed":42,"width":512,"height":512,
       "channels":3,"generation_time_ms":5123,"first_step_time_ms":310}
```

- On failure during generation, the stream ends with `event: error` and `{"type":"error","message":"..."}`.
- An invalid request gets HTTP 400 with `{"error":{"message":"...","type":"request_error"}}` before any stream starts.
- `raw` means base64 of packed RGB bytes, `width × height × 3`.
- Closing the connection cancels the generation, and `dreambridge` interrupts `sd-server`.
- For SDXL models the canvas is always 1024×1024, whatever `width`,
  `height` or `size` say, and `aspect_ratio` (for example `16:9`) shapes it: the longest side stays 1024, the other
  is scaled and aligned down to a multiple of 8 (16:9 gives 1024×576). For other models `aspect_ratio` is ignored.
- `ultrafix` and `reference_images` are not supported yet and return 400. Other unknown fields are ignored.

### Other routes

| Route | Notes |
|---|---|
| `GET /health` | 200 when ready. 503 with a reason, for example when `sd-server` has no model |
| `POST /tokenize` | `{"prompt":"..."}` → `{"count":N,"max_length":0,"overflow_offset":-1}`. The count is an estimate; the real CLIP tokenizer splits rare words into more tokens. `max_length` 0 means no limit (clients show it as `N/∞`): `sd-server` splits a long prompt into 75-token chunks instead of cutting it at 77 |
| `POST /upscale` | Raw RGB body plus `X-Image-Width`, `X-Image-Height`, `X-Upscaler-Path` headers → 4× JPEG. With `sdserver`, `X-Upscaler-Path` must be one of the upscalers in `/models` (see [Upscalers](#upscalers)); without any, it returns 501 |
| `GET /info`, `GET /models`, `POST /select`, `GET /status`, `POST /stop` | Host-mode control port, compatible with Local Dream's `RemoteProtocol.kt`. `/select` of another listed model switches to it |

All routes answer CORS preflights, so a browser page on another origin can call them.

### Scheduler mapping

| API scheduler | sd-server sampler |
|---|---|
| `dpm` | `dpm++2m` |
| `euler_a` | `euler_a` |
| `euler` | `euler` |
| `lcm` | `lcm` |
| `dpm_sde` | `dpm++2m_sde` |
| `*_karras` | same sampler, `karras` schedule |

---

## Flags

Run `dreambridge -h` for the full list.

| Flag | Default | Meaning |
|---|---|---|
| (none) | | In a terminal: the model picker, then the dashboard |
| `-model` | – | Model file. Starts `sd-server` with it; sets `-engine sdserver` |
| `-test` | off | Generate one test image into `outputs/`, print the result and exit (see [Test that it works](#test-that-it-works)) |
| `-check-logs` | off | Print the [log analysis](#log-analysis) of the last runs and exit |
| `-report` | off | Write a diagnostics report into `outputs/` and exit, without starting anything (see [Diagnostics report](#diagnostics-report)) |
| `-save-images` | on | Save a copy of every generated image as `outputs/images/<date>/<time>-<request id>-seed<seed>.png`, and of every upscaled image as `…-<request id>-upscaled.jpg` (the JPEG the client got), as a backup when a client loses the connection or does not show the result. The request ID matches the log. Prompts are not saved. Nothing is deleted, so clean the folder now and then. It is a best effort: when four copies are still being written (a slow or full disk), a new one is skipped with a warning in the log, and the client still gets its result. `-save-images=false` turns it off |
| `-engine` | `fake` | `fake` or `sdserver` |
| `-local-only` | off | Listen on `127.0.0.1` only, so other devices cannot connect |
| `-host` | all interfaces | Listen address |
| `-port` | 8081 | Generation port |
| `-control-port` | 8808 | Control port; `0` turns it off |
| `-reset-settings` | off | Reset the saved settings (GPU mode, LoRAs, last model) to the defaults, then start as usual (see [Saved settings](#saved-settings)) |
| `-no-mouse` | off | No mouse or touch input in the terminal UI, so a plain drag selects text |
| `-plain` | off | Plain log lines instead of the terminal UI |
| `-safe` | off | Safe mode: image decoding on the CPU, in tiles, gentler on the GPU (see [Safe mode and CPU only](#safe-mode-and-cpu-only)) |
| `-igpu` | off | Integrated GPU: run on the built-in GPU instead of the dedicated one |
| `-cpu-only` | off | CPU only: do not use the GPU at all; slow, but works when the GPU crashes the computer |
| `-sd-url` | `http://127.0.0.1:1234` | Where `sd-server` listens |
| `-sd-server-bin` | found automatically | The `sd-server` to start. Arguments after `--` go to it |
| `-fake-step-delay` | 100ms | Time per step for the `fake` engine |
| `-model-id`, `-model-name`, `-model-size`, `-sdxl` | model file name, 512 | What `/models` shows. Names with `sdxl` set SDXL and 1024 |
| `-default-steps`, `-default-cfg`, `-default-scheduler` | 20, 7, `dpm` | Defaults shown in `/models`. Names with `sdxs` default to 1 step, CFG 1 |
| `-version` | | Print the version |

---

## Development

Build guides: [macOS (Homebrew)](docs/build-macos.md) · [Intel Mac](docs/intel-mac.md) · [Windows (Scoop)](docs/build-windows.md).

```sh
make test      # go vet + tests with the race detector
make build     # dist/dreambridge for this machine
make windows   # dist/windows-amd64/dreambridge.exe
make macos     # dist/darwin-arm64/dreambridge
make linux     # dist/linux-amd64/dreambridge
```

The terminal UI uses [Bubble Tea](https://github.com/charmbracelet/bubbletea) and Lip Gloss; everything else
uses only the Go standard library. All of it is pure Go, so cross-compiling needs no C compiler.

| Path | What |
|---|---|
| `cmd/dreambridge` | Flags, the bridge (both ports, switching models, starting `sd-server`), plain and `-test` modes |
| `internal/server` | The HTTP API (currently Local Dream compatible): request parsing, event stream, control port, events for the dashboard |
| `internal/tui` | The Bubble Tea terminal UI: model picker (with the download catalog) and dashboard |
| `internal/selftest` | The test generation behind `t` and `-test` |
| `internal/diag` | Failure records, sd-server output tail, and hints for known errors |
| `internal/sysstat` | CPU and memory readings for the dashboard: `/proc` on Linux, `kernel32` on Windows, `sysctl`/`vm_stat`/`ps` on macOS |
| `internal/download` | Model downloads: link normalizing (Hugging Face, Civitai), resume, progress |
| `internal/engine` | The `Engine` interface, the `fake` engine and the `sdserver` engine |
| `internal/imageutil` | Raw RGB, PNG and JPEG encoding, resizing |
| `scripts/build-sdcpp-macos.sh` | Builds stable-diffusion.cpp with Metal |
| `scripts/package.sh` | Builds the release zips (`make package`) |
| `scripts/update.sh`, `update.ps1`, `update.bat` | The update scripts in the packages (see [Update](#update)); `scripts/update_test.go` runs them against a fake GitHub |

To add an engine (for example ComfyUI), implement `engine.Engine` and add it to the `-engine` switch in `cmd/dreambridge/main.go`.

### CI/CD

GitHub Actions, in `.github/workflows/`:

| Workflow | When | What |
|---|---|---|
| `ci.yml` | every push to `main`, every pull request | Tests on Linux (with the race detector) and Windows, a `gofmt` check, then `dreambridge` binaries for Windows, macOS (arm64, Intel) and Linux (amd64, arm64) as workflow artifacts, kept 14 days |
| `release.yml` | a pushed `v*` tag, or by hand | On a macOS runner: builds `sd-server` for Apple Silicon and Intel, then the three packages with `scripts/package.sh`. A tag publishes them as a GitHub pre-release; a manual run only keeps them as artifacts |

To publish a release:

```sh
git tag -a v0.2.0 -m "dreambridge v0.2.0"
git push origin v0.2.0
```

The stable-diffusion.cpp version is set once, in `SDCPP_RELEASE` in `release.yml`. The macOS builds are compiled from
that tag and the Windows build is downloaded from it, so all packages use the same engine.

---

## Troubleshooting

| Problem | Fix |
|---|---|
| `/health` returns 503 "no models loaded" | Start with a model: pick one in the model picker, or pass `-model path/to/model`. Check the `sd-server` lines in the log for load errors |
| `/health` returns 503 "not reachable" | `sd-server` is not running, or `-sd-url` points to the wrong port |
| `sd-server exited` right after start | Run `sd-server` alone with the same arguments to see its error. On Windows, check that all `.dll` files are next to `sd-server.exe` |
| Garbage image with SDXS | Use 1 step and CFG 1. Press `t` in the dashboard to compare with a known-good test image |
| Web UI or phone on another device cannot connect | Use the IP the dashboard shows, not `localhost`. Allow `dreambridge` in the [firewall](#firewall). Check that `-local-only` is not set. Both devices must be on the same network |
| "address already in use" at start | Another `dreambridge`, or another program, uses port 8081 or 8808. Close it, or use `-port` / `-control-port` |
| Download fails with "needs a login" | Set `HF_TOKEN` or `CIVITAI_TOKEN` (see [Download models](#download-models)) |
| Download fails with "returned a web page" | The link is a page, not a file. Copy the file's download link instead |
| The picker says "sd-server not found" | Put the stable-diffusion.cpp files in a `sdcpp` folder next to `dreambridge`, or pass `-sd-server-bin` |
| Out of memory with SDXL | Use a quantized `.gguf` model, or add `sd-server` options from its docs (for example `--vae-tiling`) after `--` |
| macOS: "cannot be opened because the developer cannot be verified" | Only for downloaded builds. Run `xattr -d com.apple.quarantine <file>` |

---

## Status

Tested:

- Unit and HTTP tests for every package, with the race detector.
- The `fake` engine end to end with `curl`, including the control port.
- The terminal UI on macOS: picker, dashboard, test image (`t`) and quit, replayed through a terminal emulator.
- `-test` with the fake engine, and with a broken model file (it reports `sd-server`'s error).
- The Intel macOS package under Rosetta on Apple Silicon (both `sd-server` builds start).
- The `sdserver` engine with the macOS Metal build of `sd-server` and no model: the health and error paths work.
- The Windows `.exe` cross-compiles.

Not tested yet:

- Generating a real image through `sd-server`.
- Running on Windows, including the dashboard in the Windows console.
- A phone or another computer connecting over the LAN.
- The Intel package on a real Intel Mac, and whether Metal works there.
- `sd-server` preview images in `progress` events (only tested against a mock).

Not implemented: `ultrafix`, `reference_images` (FLUX.2 Klein / Qwen Image editing).

## License

[MIT](LICENSE). Local Dream itself is CC BY-NC 4.0; `dreambridge` contains no Local Dream code, only a compatible
implementation of its HTTP API. The release packages include stable-diffusion.cpp and ggml binaries, which are MIT
licensed; their license files are in each package's `sdcpp` folder.
