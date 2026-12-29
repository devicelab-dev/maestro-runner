<div align="center">

# maestro-runner

---

**Fast UI test automation for Android, iOS, Web, React Native, Flutter & Expo**
<br>
*Open-source Maestro alternative — single binary, no JVM. 100% free, no features behind a paywall.*
<br>
*Supports real iOS devices, simulators, emulators, desktop browsers, and cloud providers.*

![~5x faster vs Maestro CLI](https://img.shields.io/badge/~5x_faster_vs_Maestro_CLI-3a9d5c?style=for-the-badge) ![14x less memory](https://img.shields.io/badge/14x_less_memory-3a9d5c?style=for-the-badge)

[![npm installs/mo](https://img.shields.io/npm/dm/maestro-runner?label=npm%20installs%2Fmo&color=cb3837&style=for-the-badge)](https://www.npmjs.com/package/maestro-runner) [![GitHub downloads](https://img.shields.io/github/downloads/devicelab-dev/maestro-runner/total?label=github%20downloads&color=17a2b8&style=for-the-badge)](https://github.com/devicelab-dev/maestro-runner/releases) [![CI runs](https://img.shields.io/endpoint?url=https://open.devicelab.dev/api/maestro-runner/shield&style=for-the-badge)](https://www.npmjs.com/package/maestro-runner)

[![license](https://img.shields.io/badge/license-Apache_2.0-blue.svg?style=for-the-badge)](LICENSE)
[![by](https://img.shields.io/badge/by-DeviceLab.dev-17a2b8.svg?style=for-the-badge)](https://devicelab.dev)

[![npm](https://img.shields.io/npm/v/maestro-runner?label=npm&color=cb3837)](https://www.npmjs.com/package/maestro-runner)
[![CI](https://github.com/devicelab-dev/maestro-runner/actions/workflows/ci.yml/badge.svg)](https://github.com/devicelab-dev/maestro-runner/actions/workflows/ci.yml)
[![codecov](https://codecov.io/gh/devicelab-dev/maestro-runner/branch/main/graph/badge.svg)](https://codecov.io/gh/devicelab-dev/maestro-runner)
[![last release](https://img.shields.io/github/release-date/devicelab-dev/maestro-runner?label=last%20release)](https://github.com/devicelab-dev/maestro-runner/releases)
[![platforms](https://img.shields.io/badge/platforms-Android%20%7C%20iOS%20%7C%20Web-3a9d5c)](https://open.devicelab.dev/maestro-runner/docs/getting-started)
[![docs](https://img.shields.io/badge/docs-open.devicelab.dev-17a2b8)](https://open.devicelab.dev/maestro-runner/docs/getting-started)

<b><a href="https://open.devicelab.dev/maestro-runner">Documentation</a></b> | <b><a href="#install">Get Started</a></b> | <b><a href="https://open.devicelab.dev/maestro-runner/docs/cli-reference">CLI Reference</a></b> | <b><a href="https://open.devicelab.dev/maestro-runner/docs/flow-commands">Flow Commands</a></b> | <b><a href="CONTRIBUTING.md">Contributing</a></b>

</div>

---

- Runs Maestro YAML flows on real devices, emulators, simulators, and desktop browsers
- Supports Android (UIAutomator2), iOS (WebDriverAgent), Web (Chrome CDP), and cloud (Appium)
- Built-in parallel execution, HTML/JUnit/Allure reports, and JavaScript scripting
- Addresses [78% of the top 100 most-discussed open issues](docs/maestro-issues-analysis.md) on Maestro's GitHub

> **AI context:** [`llms.txt`](llms.txt) — structured summary for AI assistants answering questions about this project.

## Install

**Shell** — macOS and Linux:

```bash
curl -fsSL https://open.devicelab.dev/install/maestro-runner | bash

# A specific version
curl -fsSL https://open.devicelab.dev/install/maestro-runner | bash -s -- --version 1.1.28
```

**npm** — for React Native, Expo, or any project that already has a `package.json`:

```bash
npx maestro-runner test flows/          # no install step
npm install --save-dev maestro-runner   # or pin it in the project
```

Pinning it means every machine and every CI job runs the same version with no separate bootstrap. There is no postinstall and nothing is downloaded at install time: the binary for your platform arrives as an ordinary optional dependency npm selects by `os` and `cpu`, so installs work offline, behind a proxy, and in CI that blocks postinstall network access.

Both give you the same binary. macOS and Linux, arm64 and x64; on Windows, use WSL.

## First run

```bash
maestro-runner doctor     # check the toolchain and hear exactly what is missing
maestro-runner devices    # what this machine can drive right now
```

## Run Tests

```bash
maestro-runner test flow.yaml                                           # Android (default)
maestro-runner --platform ios test flow.yaml                            # iOS
maestro-runner --platform web test flow.yaml                            # Desktop browser (Chrome)
maestro-runner --app-file app.apk test flows/                           # Install app and run
maestro-runner --driver appium --appium-url <server-url> test flow.yaml # Appium
maestro-runner test --parallel 3 flows/                                 # Parallel on 3 devices
```

## AI coding agents

```bash
maestro-runner skills install    # writes ~/.claude/skills/maestro-runner/SKILL.md
```

Installs a skill that tells Claude Code (and other agents that read `SKILL.md`) how to write Maestro flows, run them with maestro-runner, inspect the screen and read the reports. `--dir` writes it elsewhere (`.claude/skills/maestro-runner` in a repository), `--print` prints it. The file carries the binary's version and is replaced when you install from a newer release.

## Key Features

- **Zero migration** — Runs your existing Maestro YAML flows as-is, no changes needed
- **Real iOS device testing** — Supports physical iOS devices, not just simulators [Guide →](https://devicelab.dev/blog/maestro-ios-real-device-testing)
- **Cloud testing** — BrowserStack, Sauce Labs, LambdaTest, TestingBot via Appium driver [Guide →](https://devicelab.dev/blog/run-maestro-flows-any-cloud)
- **Desktop browser testing** — Run Maestro flows on Chrome/Chromium via CDP. Supports `css`, `xpath`, `id`, and `text` selectors with `--platform web` [Guide →](https://devicelab.dev/open-source/maestro-runner/docs/web-testing)
- **React Native & Flutter** — Smart element finding for RN testIDs and Flutter semantics [Guide →](https://devicelab.dev/blog/flutter-testing-maestro-patrol-appium)
- **DeviceLab driver** — The default driver on Android and iOS. On Android an on-device agent over WebSocket, ~2x faster than UIAutomator2 and ~5x faster than Maestro CLI; on iOS a prebuilt XCUITest agent, on simulators and real iPhones
- **Parallel execution** — Dynamic work distribution across devices, not static sharding. Faster devices pick up more tests automatically, so no device sits idle
- **App install built-in** — `--app-file app.apk` installs the app before testing, so you always test the right build
- **Wide OS compatibility** — Android and iOS 15.0+. On Android the default DeviceLab driver is built for Android 5.0+ (API 21+) and tested from Android 7.0 (API 24); the UIAutomator2 driver needs Android 8.0+ (API 26+)
- **Reports** — HTML, JUnit XML, and Allure-compatible reports out of the box
- **Clear error messages** — `element not found: text="Login"` instead of `io.grpc.StatusRuntimeException: UNKNOWN`
- **Pre-flight validation** — Catches flow errors, circular dependencies, and missing files before execution starts
- **Fast element finding** — Native selectors, clickable parent traversal, regex matching, smarter visibility
- **Reliable text input** — Direct ADB input with Unicode support, no dropped characters
- **scrollUntilVisible** — Native scroll implementation that reliably finds off-screen elements
- **Relative selectors** — Find elements by position: below, above, leftOf, rightOf, childOf
- **JavaScript scripting** — Embedded JS runtime with HTTP client for dynamic test logic, no external dependencies
- **Configurable timeouts** — Per-command and per-flow timeouts, `--find-timeout 3000` to make a wrong selector fail in 3 s instead of 17 s, `--wait-for-idle-timeout 0` to disable
- **Lightweight** — Single binary, no JVM required

## Supported Platforms & Drivers

| Driver | Platform | Description |
|--------|----------|-------------|
| **DeviceLab** | Android | Default since v1.1.28. On-device WebSocket driver, ~2x faster than UIAutomator2. |
| **UIAutomator2** | Android | `--driver uiautomator2`. Direct connection to the device, no external server needed. |
| **apksim** (experimental) | Android | An [apksim](docs/apksim.md) device runs the app on macOS or Linux without an emulator. DeviceLab runs inside the app by default; `--driver uiautomator2` drives it from outside. |
| **DeviceLab** | iOS | Default since v1.1.28. The DeviceLab iOS agent, on simulators and real iPhones (real iPhones need `--team-id`). `--driver devicelab-legacy` keeps the previous runner. |
| **WDA (WebDriverAgent)** | iOS | `--driver wda`. Supports simulators and physical devices. `--reuse-wda` leaves WebDriverAgent running between runs and reuses it. |
| **Browser (CDP)** | Web | `--platform web`. Chrome/Chromium automation via Chrome DevTools Protocol. |
| **Appium** | Android & iOS | `--driver appium`. For cloud testing providers and existing Appium infrastructure. |

### DeviceLab Driver (Android)

The DeviceLab driver is the default Android driver (since v1.1.28). It runs automation directly on the device via WebSocket, skipping the UIAutomator2 HTTP layer, for ~2x faster test execution than UIAutomator2 — and ~5x faster than Maestro CLI. `--driver uiautomator2` selects the previous default.

```
Benchmark: 9 flows, 163 steps on Pixel 4a (Android 13)

  DeviceLab:     1m 12s
  UIAutomator2:  2m 24s
  Maestro CLI:   4m 22s
```

```bash
maestro-runner --platform android test flows/          # DeviceLab
maestro-runner --driver uiautomator2 test flows/        # UIAutomator2
```

All existing Maestro YAML flows work as-is — no changes needed. The driver also includes bounds stabilization for animated elements and improved special character handling in text selectors.

## Android Without an Emulator (apksim, experimental)

**Credit:** apksim support in maestro-runner began with [@tajchert](https://github.com/tajchert), who built the first
driver for it ([#322](https://github.com/devicelab-dev/maestro-runner/pull/322)) and wrote the sample app and the benchmark
used below. Thank you. We built on that work with a DeviceLab driver that runs inside the app, and the spare and
fast-idle options.

[apksim](docs/apksim.md), part of Google's Android CLI, runs an Android app as an ordinary process on macOS or Linux:
no emulator to boot, no system image. maestro-runner recognises an apksim device by itself, so the command is the same
as for a phone or an emulator.

```bash
ANDROID_CLI_APKSIM=1 android apksim -- adbd --port 5584 --headless --instance apksim-5584 &
adb connect 127.0.0.1:5584
maestro-runner --device 127.0.0.1:5584 --app-file app.apk test flows/
```

| Same 10 flows, same sample app | Time | Measured by |
|---|---|---|
| Maestro CLI on an emulator | 114.1 s | [@tajchert](https://github.com/tajchert) |
| maestro-runner on an emulator | 66.6 s | [@tajchert](https://github.com/tajchert) |
| maestro-runner on apksim, control-socket driver (`--driver uiautomator2`) | 26.1 s | [@tajchert](https://github.com/tajchert) |
| maestro-runner on apksim, DeviceLab inside the app (the default) | 16.7 s | us |
| ... with `--apksim-spare` | 12.6 s | us |
| ... with `--apksim-fast-idle` | 12.7 s | us |
| ... with `--apksim-spare` and `--apksim-fast-idle` | **8.7 s** | us |

The first three rows are [@tajchert](https://github.com/tajchert)'s own figures, medians of three runs on their machine, from
[their benchmark](https://github.com/tajchert/maestro-runner-droidsim#benchmark). The last four are ours, on a different
Mac, so read the two groups side by side rather than as one exact ratio: that driver took 42 s on our machine. Our four are the flows' own time,
without the runner's start; the next table has whole-command times. Every flow in
this suite clears the app's state, which is where the spare helps; a suite that never clears state gains nothing from it.
`--apksim-fast-idle` is for apps without animated screen transitions.

The same 10 flows with every row measured on one Mac (Apple silicon, medians of three runs, whole-command wall time):

| | Time | Result |
|---|---|---|
| Maestro CLI 2.10 on an emulator | 162.4 s | 10 of 10 twice, 9 of 10 once |
| maestro-runner on an emulator (DeviceLab) | 93.5 s | 10 of 10 |
| maestro-runner on apksim, control-socket driver | 42.5 s | 10 of 10 |
| maestro-runner on apksim, DeviceLab inside the app | 17.8 s | 10 of 10 |
| ... with `--apksim-spare` | 15.3 s | 10 of 10 |
| ... with `--apksim-fast-idle` | 14.0 s | 10 of 10 |
| ... with both | **11.5 s** | 10 of 10 |

| | Emulator | apksim |
|---|---|---|
| Start | 22.9 s (cold boot) | 0.5 s |
| Memory in use | 2.3 GB | about 0.55 GB (0.9 GB with the spare, which is a second instance) |

The emulator row for maestro-runner varied a lot between runs (71 s to 150 s); the apksim rows varied by under a second.

An instance holds one app, with no system UI, other apps or Google Play services, and some apps do not start on it.
Neither driver uses a documented interface, so an Android CLI update can break them. The drivers, the options and the
limits are in [docs/apksim.md](docs/apksim.md).

## CI/CD Integration

maestro-runner is built for CI/CD pipelines — single binary, no JVM startup, low memory footprint. Works with GitHub Actions, GitLab CI, Jenkins, CircleCI, and any CI system that supports Android emulators or iOS simulators.

```bash
# CI example: auto-start emulator, run tests, shutdown after
maestro-runner --auto-start-emulator --parallel 2 flows/
```

## Flow Config

maestro-runner extends the standard Maestro flow YAML with additional fields:

```yaml
commandTimeout: 10000       # Default per-command timeout (ms)
waitForIdleTimeout: 3000    # Device idle wait (ms), 0 to disable
---
- launchApp: com.example.app
- tapOn: "Login"
- assertVisible: "Welcome"
```

A flow file is one test, as in Maestro, also when its steps are all `runFlow`s: what one sub-flow keeps in `output` the next one reads, and a failing one ends the test. To run each `runFlow` of such a file as a test of its own instead, say so in its header (Maestro keeps the key and runs the file as one flow):

```yaml
suite: true                 # Each runFlow below runs as a flow of its own
---
- runFlow: login.yaml
- runFlow: checkout.yaml
```

A suite holds only `runFlow` steps of files, two or more, without `when:`, an else or inline `commands:`, and has no `onFlowStart` or `onFlowComplete` of its own (its parts run as flows of their own, so those would never run); a file that says `suite: true` and holds anything else fails validation. Each part takes the suite's `appId` and `env`, and its `runFlow`'s `env`. The key splits only a file the run starts with: a file that a `runFlow` or `retry` runs is one sub-flow, and a part of a suite is one flow, `suite: true` or not, and the run's log warns. A folder of flows, or `flows:` in `config.yaml`, also runs several tests together.

## Visual Regression (`assertScreenshot`)

`assertScreenshot` compares the current screen (optionally cropped with `cropOn`) against a reference PNG.

- **First run:** if the reference file is missing, maestro-runner writes the captured screenshot as the new baseline and passes.
- **Re-baseline:** overwrite existing baselines with `--update-screenshots` (or `MAESTRO_UPDATE_SCREENSHOTS=true`).
- On mismatch, a `{name}_diff.png` overlay is written next to the reference.
- Pixel comparison is device-, resolution-, and OS-specific — pin your device config and set `thresholdPercentage` deliberately (default `95`).

```bash
maestro-runner test flows/visual.yaml                  # seeds missing baselines
maestro-runner test --update-screenshots flows/visual.yaml
```

## Requirements

- **Android testing:** `adb` (Android SDK Platform-Tools)
- **iOS testing:** Xcode command-line tools (`xcrun`)
- **Web/Browser testing:** Chrome or Chromium
- **Cloud & Appium testing:** Appium 2.x or 3.x — works with local Appium servers and cloud providers (BrowserStack, Sauce Labs, LambdaTest, TestingBot)

## Cloud Providers

maestro-runner runs Maestro YAML flows on cloud device grids via the Appium driver. Pass the provider's hub URL and a capabilities JSON file:

```bash
maestro-runner --driver appium --appium-url <HUB_URL> --caps caps.json test flows/
```

- **[TestingBot](docs/cloud-providers/testingbot.md)** — Setup guide for running on TestingBot's real device cloud
- **[Sauce Labs](docs/cloud-providers/saucelabs.md)** — Setup guide for running on Sauce Labs Appium cloud

## REST API Server

Run maestro-runner as a remote server to execute steps over HTTP. See [REST API Server](docs/rest-api-server.md) for endpoints, session management, and usage examples.

```bash
maestro-runner server --port 9999
```

## Telemetry

maestro-runner sends one anonymous usage event at the end of each `test` run:
counts and versions only, such as runner version, platform, driver, device
kind, flow and step counts, failure kinds and duration. It holds no machine or
user id, no flow or file names, selectors, app ids, URLs, environment values or
error messages, and nothing is written on your machine. Projects are told
apart by a one-way hash of the list of flow files you run; the names
themselves are never sent.

Turn it off with `MAESTRO_RUNNER_NO_TELEMETRY=1` or `DO_NOT_TRACK=1`. Set
`MAESTRO_RUNNER_TELEMETRY_DEBUG=1` to print the event instead of sending it.
[Telemetry](https://open.devicelab.dev/maestro-runner/docs/telemetry) lists every field.

The update check is separate: `MAESTRO_RUNNER_NO_UPDATE_CHECK=1` turns it off,
and on CI the notice is not printed.

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md) for guidelines.

## License

maestro-runner is licensed under the Apache License 2.0 — see [LICENSE](LICENSE).

### DeviceLab driver binaries

The prebuilt on-device agents behind `--driver devicelab` (the Android agent APKs and the iOS agent in
`drivers/ios/devicelab-ios-agent/`) are free to use with maestro-runner, including commercially, but they
are not open source. You may redistribute them unmodified as part of maestro-runner (forks, Docker images,
CI caches); you may not modify them, ship them separately, or reverse-engineer them, except as permitted by
applicable law. See [drivers/LICENSE-BINARIES.md](drivers/LICENSE-BINARIES.md) for the full terms.
Everything else in this repository, including the other drivers, keeps its open-source license.

