<div align="center">

![XTest Nova logo](pic/logo-96.png)

# XTest Nova

**An intelligent automation tool that runs on the phone**

[![Go](https://img.shields.io/badge/Go-1.25-00ADD8.svg)](https://go.dev/)
[![Java](https://img.shields.io/badge/Java-21-ED8B00.svg)](https://openjdk.org/)
[![scrcpy](https://img.shields.io/badge/scrcpy-4.1-00C853.svg)](https://github.com/Genymobile/scrcpy)
[![License](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

[中文](README.md) · [English](README_en.md)

[Features](#features) · [Architecture](#architecture) · [Quick Start](#quick-start) · [Screenshots](#screenshots) · [Documentation](#documentation)

</div>

## Overview

XTest Nova targets Android apps in general, following Android Monkey's application-independent approach. The caller supplies the target package. The Go explorer and Java Runner choose actions using the observed foreground window, UI hierarchy, action outcomes, and exploration history. Each exploration rule should have a clear trigger that applies across apps. App-specific activities, view IDs, labels, coordinates, and media belong in test inputs or reproduction evidence.

XTest Nova puts exploration, Monkey, record/replay, performance capture, and remote control inside a single Agent on the phone. After you push it to a device, drive it from a browser or the HTTP API. Screenshots, logs, and performance data stay on the device, grouped by target app.

One device, one Agent. Access defaults to a local ADB forward. Direct LAN access requires authentication, as documented below.

## Screenshots

On-device overlay and web console.

<div align="center">

**On-device**

<img src="pic/设备-悬浮窗界面.jpg" alt="On-device overlay" width="360" /> <img src="pic/设备-智能遍历界面.jpg" alt="Exploration settings" width="360" />

**Web console**

Overview

<img src="pic/控制台-运行概览.png" alt="Overview" width="880" />

Apps

<img src="pic/控制台-应用管理.png" alt="Apps" width="880" />

Automation

<img src="pic/控制台-自动化测试.png" alt="Automation" width="880" />

Remote control

<img src="pic/控制台-设备远控.png" alt="Remote control" width="880" />

Performance

<img src="pic/控制台-性能采集.png" alt="Performance" width="880" />

Artifacts

<img src="pic/控制台-测试产物.png" alt="Artifacts" width="880" />

Diagnostics

<img src="pic/控制台-运行诊断.png" alt="Diagnostics" width="880" />

</div>

## Features

**Automation**

- Traversal: start one session for a target app and a duration. It chooses actions from the UI tree, backtracks, recovers popups, and stops when the time is up. The web console asks for the duration and action interval, and offers a 15% low-battery stop checkbox. The command line and overlay can also set the activity scope, control skip list, and target-page replay. A later start conflicts while one is already running.
- Record/replay: record touches, text, and gestures, replay them with normalized coordinates, and report passed / failed / not tested.
- On-device overlay: pick the target app, change parameters, and start or stop a run from the phone without going back to the PC.

**Device, apps, and remote control**

- Install, launch, stop, and uninstall apps, plus upload, download, and browse device files.
- Built-in web console: live screen, mouse / touch, keyboard, rotate, screenshot, and clipboard. Leaving the page disconnects and cleans up.
- Official scrcpy 4.1 video and control channel, shared by the console and automation jobs.

**Performance and artifacts**

- Collect CPU, memory, frame rate, jank, GPU, network, and battery for the target app, and write a session summary.
- Cold-start and warm-start multi-run stats, including P50, P90, and P95.
- Each run is stored under `/sdcard/xtest-nova/<package>/` with events, screenshots, diagnostics, and an evidence index. Stopping a job does not drop artifacts that are still being finalized.

**API and delivery**

- The web console and versioned `/v1/*` APIs are available together, so you can plug Nova into an existing test platform.
- Ship one Agent file per device ABI. On start, it unpacks and installs Runner, Companion, and UiAutomator.
- Listeners default to loopback. LAN access needs a token. High-risk command APIs stay off unless you turn them on.

The full interface list, compatibility scope, and limits are in the [HTTP contract](docs/compliance/http-contract.md) and [compatibility matrix](docs/compliance/compatibility.md).

## Architecture

```text
Browser / API client
        |
        | HTTP / WebSocket (ADB forward by default)
        v
Nova Agent (on device :7912)
  |-- Web console and HTTP API
  |-- Apps, files, performance, record/replay, diagnostics, artifacts
  |-- Monkey / exploration / scrcpy session control
        |
        +-- Runner: exploration and input
        +-- Companion: overlay and on-device settings (:8912)
        +-- UiAutomator: UI tree capture
        +-- scrcpy server 4.1: video and control
```

A release build produces ARM64 and ARMv7 Agents. Deploy only the file that matches the device. The Agent then verifies and installs the rest of the runtime. Sample / fixture apps are not part of the runtime and are never installed automatically.

| Component   | Role                                                            |
|-------------|-----------------------------------------------------------------|
| Agent       | On-device service entry: API, sessions, security, and artifacts |
| Runner      | Exploration, taps, swipes, and keys on the device               |
| Companion   | Overlay, permissions, and on-device parameters                  |
| UiAutomator | UI tree used by exploration and recording                       |

## Quick Start

### Requirements

- Windows PowerShell
- Go 1.25.0
- JDK 21
- Android SDK Platform 36 and Build Tools 36.0.0
- An Android device with USB debugging, plus a working `adb`

Toolchain versions are pinned in [`tools/build-toolchain.psd1`](tools/build-toolchain.psd1). The Gradle Wrapper is in the repo; you do not need a separate Gradle install.

### Build

Development build (Runner and development Agents only; reuses the signed embedded runtime already in the repo):

```powershell
.\build.ps1 -Development
```

A release build needs an out-of-repo signing certificate:

```powershell
$storePassword = Read-Host 'Keystore password' -AsSecureString
$keyPassword = Read-Host 'Key password' -AsSecureString
.\build.ps1 -KeyStore D:\secure\xtest-recovery-signing.jks -KeyAlias xtest-recovery `
  -StorePassword $storePassword -KeyPassword $keyPassword
```

Go Agent only:

```powershell
go test ./agent/...
go run ./agent/cmd/xtest-nova-agent
```

Repo-level build and release checks live in [`scripts/`](scripts/README.md). Device and end-to-end tests live in [`tests/`](tests/README.md).

### Deploy

```powershell
.\deploy.ps1 -Serial <device-serial> -StartServer
```

Run the command once per device. If you omit a local port, ADB assigns a free host port and prints the console URL. Do not forward two devices to the same fixed port.

After deploy, open the printed URL in a desktop browser, for example `http://127.0.0.1:7912/`. The on-device service listens on loopback only, so an `adb forward` is required. `deploy.ps1` sets that up for you.

Common on-device commands. `version`, `server`, and `popup` act on the local process or overlay. Every other command talks to `127.0.0.1:7912` on the device, so run `server -d` first. Put `--json` before the subcommand to print the API JSON with the owner token removed.

```text
# Start in the background, install the runtime, show the overlay, and listen only on 127.0.0.1:7912
adb shell /data/local/tmp/xtest-nova-agent server -d

# Install the same runtime without showing the overlay
adb shell /data/local/tmp/xtest-nova-agent server -d --no-popup

# Stop the Agent. Only --stop matters; -d is ignored. Success when no process exists
adb shell /data/local/tmp/xtest-nova-agent server -d --stop

# Print the binary version. This does not need the server
adb shell /data/local/tmp/xtest-nova-agent version

# Reinstall and show the overlay after it was force-stopped or Companion was removed. A normal server -d does not need this
adb shell /data/local/tmp/xtest-nova-agent popup start
# Package name, install state, and whether the overlay service is running
adb shell /data/local/tmp/xtest-nova-agent popup status
# Uninstall the overlay. Success when it is already absent
adb shell /data/local/tmp/xtest-nova-agent popup uninstall

# Health of 127.0.0.1:7912, device identity, and the foreground package
adb shell /data/local/tmp/xtest-nova-agent doctor
adb shell /data/local/tmp/xtest-nova-agent device
adb shell /data/local/tmp/xtest-nova-agent foreground

# List apps, inspect one package, or launch it through its launcher entry
adb shell /data/local/tmp/xtest-nova-agent apps list
adb shell /data/local/tmp/xtest-nova-agent apps info <package>
adb shell /data/local/tmp/xtest-nova-agent apps launch <package>

# Start a traversal. --package and --duration are required; values under 60 seconds run for 60, and the maximum is 604800
# Omit --engine, or pass exploration, for Go exploration. runner selects the Java Runner
adb shell /data/local/tmp/xtest-nova-agent monkey start --package <package> --duration 60 --engine exploration
# Query the current job. Add --engine runner or --engine exploration to select one; omit it for the current session
adb shell /data/local/tmp/xtest-nova-agent monkey status
# Stop only the current job. The Agent stays up and artifacts stay on disk
adb shell /data/local/tmp/xtest-nova-agent monkey stop
# Print the pass / fail / not-run verdict for this run
adb shell /data/local/tmp/xtest-nova-agent monkey report

# Preview actionable controls without tapping
adb shell /data/local/tmp/xtest-nova-agent explore preview --package <package>
# Without --execute this still only previews. With --execute it runs using the same throttle, render, battery, and activity-scope options as monkey
adb shell /data/local/tmp/xtest-nova-agent explore start --package <package> --duration 60 --execute
adb shell /data/local/tmp/xtest-nova-agent explore status
adb shell /data/local/tmp/xtest-nova-agent explore stop

# Start a recording. --package and --name are required; --task is optional
adb shell /data/local/tmp/xtest-nova-agent record start --package <package> --name <case-name>
adb shell /data/local/tmp/xtest-nova-agent record status
adb shell /data/local/tmp/xtest-nova-agent record stop
# List recorded cases. Add --package <package> to filter
adb shell /data/local/tmp/xtest-nova-agent record cases

# Replay a signed case. It does not start without --execute
adb shell /data/local/tmp/xtest-nova-agent replay start --package <package> --name <case-name> --execute
adb shell /data/local/tmp/xtest-nova-agent replay status
adb shell /data/local/tmp/xtest-nova-agent replay stop

# Collect performance for one app. start accepts only --package
adb shell /data/local/tmp/xtest-nova-agent perf start --package <package>
adb shell /data/local/tmp/xtest-nova-agent perf status
adb shell /data/local/tmp/xtest-nova-agent perf stop

# Write the current screen to a PNG under /data/local/tmp, /sdcard, or /storage/emulated/0
adb shell /data/local/tmp/xtest-nova-agent screenshot /sdcard/xtest-nova-screen.png
# List sessions under /sdcard/xtest-nova. Add --package <package> to filter
adb shell /data/local/tmp/xtest-nova-agent artifacts
# Zip an allowed directory and write the archive to another allowed path
adb shell /data/local/tmp/xtest-nova-agent pull /sdcard/xtest-nova /sdcard/xtest-nova.zip
```

`monkey start` and `explore start --execute` also accept `--throttle <ms>` (default 500; 100–60000 for Go exploration, 50–60000 for `--engine runner`), `--render off|bounded|continuous` (default `bounded`), `--min-battery <percent>` (default 15; `0` disables the low-battery stop), `--activity-mode none|allowlist|blocklist`, `--activities <comma-separated activities>`, `--control-blacklist <comma-separated fragments>`, and `--target-cases <Activity=task/case>` (separate entries with semicolons). `allowlist` and `blocklist` require `--activities`.

`server -d` installs missing components and shows the overlay. If “Display over other apps” is not granted, the system list opens; choose XTest Nova, enable the switch, and the overlay starts without another deploy. OS-family differences are in [overlay permission](docs/reference/overlay-permission.md). To restart, run `--stop` and then `server -d` again. Add `--legacy-unsafe-api` only in a trusted environment that needs the old arbitrary-command API. A LAN listener requires both `--allow-lan` and `--api-token-file`; do not put the token on the command line. `--hierarchy-provider system|shadow|nova` selects the hierarchy source, and the default is `system`.

### Access

Default addresses:

- Agent / web console: `http://127.0.0.1:7912`
- Companion: `http://127.0.0.1:8912`

By default, 7912, 8912, and 7890 bind loopback only and are reached through a trusted `adb forward`. To reach 7912 directly on a LAN, also provide a token file:

```powershell
$tokenPath = Join-Path $HOME '.xtest-nova-api-token'
.\scripts\new-lan-token.ps1 -OutputPath $tokenPath
.\deploy.ps1 -Serial <device-serial> -StartServer -AllowLAN -ApiTokenFile $tokenPath
```

LAN mode opens only 7912 and requires a Bearer token or browser login. 8912 and 7890 stay on loopback. The token must be at least 32 bytes. Do not commit it, and do not put it in a URL. Generation, rotation, and recovery are in the [usage guide](docs/reference/usage.md).

`/shell`, `/shell/background`, and `/term` run arbitrary commands as the device shell, so they are off by default. Turn on `--legacy-unsafe-api` only in a trusted environment when an old client needs them. The flag does not authenticate and does not change listen addresses. Combined with LAN mode, those endpoints still require login. See the [`--legacy-unsafe-api` guide](docs/guides/legacy-unsafe-api.md).

## Documentation

Start here for daily use:

- [Documentation index](docs/README.md)
- [Usage](docs/reference/usage.md)
- [Architecture](docs/reference/architecture.md)
- [Release and rollback](docs/reference/release.md)
- [Exploration API](docs/api/exploration-api.md)
- [Monkey API](docs/api/monkey-api.md)
- [Record/replay API](docs/api/record-replay-api.md)
- [HTTP contract](docs/compliance/http-contract.md)
- [Compatibility matrix](docs/compliance/compatibility.md)

Design notes, implementation plans, and historical validation reports live under `docs/` by topic and are not listed here one by one. Use the [documentation index](docs/README.md) when you need a specific device run or remediation record.

## Acknowledgements

Thanks to [XTest](https://github.com/y-grey/XTest) for the reference and inspiration.

## Version and license

- [Changelog](CHANGELOG.md)
- [Notices](NOTICE.md)
- [Third-party software](THIRD_PARTY_NOTICES.md)
- [MIT License](LICENSE)
