# apksim (experimental)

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
| `--apksim-spare` | Keeps a second instance standing by with the app installed and its data clean. A `launchApp` or `clearState` that clears state switches to it at once, and the instance left behind is cleared in the background | The memory of a second instance, and a few seconds at the start. Anything set outside the app's data (rotation, mock location) may not follow the switch |
| `--apksim-fast-idle` | The idle check no longer waits for animations that leave the screen's elements unchanged | A tap can land in the middle of a screen transition. Use it only for apps without animated transitions |

On the 10-flow sample suite (each flow clears state): 16.7 s, 12.6 s with the spare, 12.7 s with fast idle, 8.7 s with both.

The spare is started the way the instance itself was (same profile and options), which the runner reads from the process
list, so the instance must have been started with `android apksim -- adbd --instance NAME`.

For parallel runs, start one instance per port, each with its own name, and list them:
`--device 127.0.0.1:5584,127.0.0.1:5586`.

`MAESTRO_APKSIM_INSTANCE` names the instance when the device does not report one.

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
- Some apps do not start under apksim at all, with or without the agent: newer React Native apps that load `libdl.so`
  through SoLoader, and apps that use JNA or Filament.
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
