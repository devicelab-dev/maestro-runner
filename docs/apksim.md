# apksim (experimental)

**Credit:** apksim support in maestro-runner began with [@tajchert](https://github.com/tajchert), who built the first
driver for it ([#322](https://github.com/devicelab-dev/maestro-runner/pull/322)) and wrote the sample app and the benchmark
used below. Thank you. We built on that work with a DeviceLab driver that runs inside the app, and the spare and
fast-idle options.

apksim, part of the Android CLI, runs an Android app natively on macOS (arm64) or Linux (x86_64) without an emulator.
maestro-runner drives it with one of two drivers, and existing flows run unchanged unless they use something listed under
[Limits](#limits).

| `--driver` | How it works | Use it for |
|---|---|---|
| not set, or `devicelab` | The DeviceLab agent runs inside the app's process and reads the real accessibility tree | The default. Compose test tags, React Native `testID`s and Flutter semantics are visible |
| `uiautomator2` | The UIAutomator2 driver over apksim's control socket, from outside the app | Apps the in-app agent cannot run in, and flows that must survive an app crash |

`--driver apksim` is the earlier name of the `uiautomator2` choice and still works.

**Experimental:** neither driver uses a documented interface. The control socket and the calls the in-app agent makes
into apksim can change with an Android CLI update. Tested with Android CLI 1.1.17205650 on macOS.

## Run

Needs the Android CLI and `adb`.

```bash
# 1. Start an instance. --instance is required: the driver uses it to find the control socket.
ANDROID_CLI_APKSIM=1 android apksim -- adbd --port 5584 --headless --instance apksim-5584 &
adb connect 127.0.0.1:5584

# 2. Run flows on it.
maestro-runner --device 127.0.0.1:5584 --app-file app.apk test flows/
```

apksim is detected by the runner (`getprop ro.droidsim` prints `1`; droidsim is apksim's former name), so the same command
works on a phone, an emulator and apksim.

The default driver needs the app id before it starts, which it takes from the flow's `appId`. It installs a copy of the
agent pointed at that app, once per instance and app; nothing has to be built or signed by hand.

Two options make the default driver faster. Both are off unless asked for:

| Flag | What it does | Cost |
|---|---|---|
| `--apksim-spare` | Keeps a second instance standing by with the app installed and its data clean. A `launchApp` or `clearState` that clears state switches to it at once, and the instance left behind is cleared in the background. Flows that never clear state gain nothing from it | The memory of a second instance, and a few seconds at the start. Anything set outside the app's data (rotation, mock location) may not follow the switch |
| `--apksim-fast-idle` | The idle check no longer waits for animations that leave the screen's elements unchanged | A tap can land in the middle of a screen transition. Use it only for apps without animated transitions |

The spare is started the way the instance itself was (same profile and options), which the runner reads from the process
list, so the instance must have been started with `android apksim -- adbd --instance NAME`.

## How fast it is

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

For parallel runs, start one instance per port, each with its own name, and list them:
`--device 127.0.0.1:5584,127.0.0.1:5586`.

`MAESTRO_APKSIM_INSTANCE` names the instance when the device does not report one.

## What has been run on it

With the default driver, on macOS, against the same build on an Android emulator:

| App | apksim | Emulator |
|---|---|---|
| A React Native app, 4 login flows | 4 of 4, 22 s | 4 of 4, 25 s |
| React Native's RNTester, release build | 45 of 48, 296 s | 48 of 51, 478 s |
| React Navigation's example (Expo dev client, repackaged) | 38 of 39, 576 s | 39 of 39, 733 s |
| Flutter demo app, 7 flows | 6 of 7, 85 s | 6 of 7, 105 s |

The flows that fail on apksim in this table fail on the emulator too, except one React Navigation flow that passed when
run alone. Times are the flows' own; an emulator also has to boot, which apksim does not. The RNTester rows count flows
differently (one run of the folder against one run per file), so compare them loosely.

## A React Native app that crashes at start

If the app stops at launch with `SoLoaderDSONotFoundError ... libdl.so`, its APK most likely stores `lib/*.so`
uncompressed. Repackaging it with compressed libraries let the one app we tried start:

```bash
mkdir x && cd x && unzip -q ../app.apk && rm -f META-INF/*.RSA META-INF/*.SF META-INF/MANIFEST.MF
zip -q -r -0 ../repacked-unaligned.apk . -x 'lib/*' && zip -q -r -6 ../repacked-unaligned.apk lib && cd ..
zipalign -f 4 repacked-unaligned.apk repacked.apk
apksigner sign --ks ~/.android/debug.keystore --ks-pass pass:android repacked.apk
```

`zipalign` and `apksigner` come with the Android SDK build tools. This changes how the file is packed, not the app.

## Limits

Both drivers:

- **One app per instance**, with no Google Play services, system UI or other apps. There is no home screen.
- `addMedia`, `startRecording` and `--video` / `--record` are not available.
- **Permissions** are always granted, and no permission dialog appears.
- **Flutter:** the VM Service fallback is off.

Default driver (DeviceLab, inside the app):

- **An app crash ends the agent with it.** The step that was running fails, and the agent starts again with the next
  `launchApp`.
- `launchApp`, `stopApp`, `killApp` and `clearState` end the whole instance process and start it again.
- Some apps do not start under apksim at all, with or without the agent: apps that use JNA or Filament, and React
  Native apps whose APK stores its native libraries uncompressed (debug builds and Expo dev clients, typically). Those
  crash at start with `SoLoaderDSONotFoundError: couldn't find DSO to load: libdl.so`. One such app started after its
  APK was repackaged with the libraries compressed and signed again (see below); a release build of React Native's
  own RNTester ran as it was.
- An app whose pages are drawn by a WebView can stay blank. Use `--driver uiautomator2` for it, or an emulator.
- Waits are shorter for native and Compose apps, where the agent can ask the app when it is idle. React Native and Flutter
  apps keep the usual timed waits.

`--driver uiautomator2` (control socket, outside the app):

These fail with an "unsupported" error. Run such flows with the default driver, on an emulator or on a phone:

- `openNotifications`, `setAirplaneMode`, `toggleAirplaneMode`
- `openLink` with an `http(s)` URL (it would open on the host). The app's own deep links work.
- XPath, CSS and class-name selectors, and regex lookaround. `assertNotVisible` with one of these passes with a warning.

These behave differently:

- **Selectors** see what apksim's view dump holds: Android views. Compose test tags, React Native `testID`s and Flutter
  semantics are not in it.
- **Permissions:** `deny` and `unset` are ignored with a warning.
- **Dialogs:** elements under an open dialog are still found, so `assertVisible` on one passes.
- **Keyboard:** there is no soft keyboard, so `hideKeyboard` does nothing.
- **Clipboard:** `copyTextFrom` and `pasteText` work within the flow, but the app cannot read the value.
- **`killApp`** does the same as `stopApp`.
