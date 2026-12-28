# apksim (experimental)

apksim, part of the Android CLI, runs an Android app natively on macOS (arm64) or Linux (x86_64) without an emulator.
maestro-runner drives it with the `apksim` driver, and existing flows run unchanged unless they use something listed under
[Limits](#limits).

**Experimental:** the driver talks to apksim's control socket, which is not a documented interface. An Android CLI update can
break it. Tested with Android CLI 1.1.17205650 on macOS.

## Run

Needs the Android CLI and `adb`.

```bash
# 1. Start an instance. --instance is required: the driver uses it to find the control socket.
ANDROID_CLI_APKSIM=1 android apksim -- adbd --port 5584 --headless --instance apksim-5584 &
adb connect 127.0.0.1:5584

# 2. Run flows on it.
maestro-runner --device 127.0.0.1:5584 --app-file app.apk test flows/
```

The driver is picked automatically when the device is apksim (`getprop ro.droidsim` prints `1`; droidsim is apksim's former
name). The other Android drivers need an on-device server that apksim cannot host, so asking for one is an error.

For parallel runs, start one instance per port, each with its own name, and list them:
`--device 127.0.0.1:5584,127.0.0.1:5586`.

`MAESTRO_APKSIM_INSTANCE` names the instance when the device does not report one.

## Limits

These fail with an "unsupported" error. Run such flows on an emulator or a phone:

- `openNotifications`, `setAirplaneMode`, `toggleAirplaneMode`, `addMedia`, `startRecording`
- `openLink` with an `http(s)` URL (it would open on the host). The app's own deep links work.
- XPath, CSS and class-name selectors, and regex lookaround. `assertNotVisible` with one of these passes with a warning.

These behave differently:

- **Permissions** are always granted. `deny` and `unset` are ignored with a warning, and no permission dialog appears.
- **One app per instance**, with no Google Play services, system UI or other apps.
- **Dialogs:** elements under an open dialog are still found, so `assertVisible` on one passes.
- **Keyboard:** there is no soft keyboard, so `hideKeyboard` does nothing.
- **Clipboard:** `copyTextFrom` and `pasteText` work within the flow, but the app cannot read the value.
- **`killApp`** does the same as `stopApp`.
- **`--video` / `--record`** print a warning and the flow runs without a recording.
- **Flutter:** the VM Service fallback is off.
