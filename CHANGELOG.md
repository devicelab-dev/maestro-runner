# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### ⚠️ Behaviour changes

- DeviceLab Android and UIAutomator2: `eraseText` presses Delete, as Maestro does, and no longer clears the field.

### Fixed

**DeviceLab Android and UIAutomator2: `eraseText` presses Delete as many times as asked, as Maestro does.** It read the focused field's text and, when asked to erase at least that many characters (50 by default), cleared the field; asked for fewer, it cleared the field and typed back the start of the text. Neither looks at the cursor or the selection. A field that opens with part of its text selected lost the rest too: in a rename dialog that selects a file's name but not its extension, `eraseText` then `inputText: report` renamed `photo.jpg` to `report`, where Maestro gives `report.jpg`. **This changes existing flows:** `eraseText` now erases what is left of the cursor, one key press per character, so a flow that counted on it clearing the whole field with the cursor elsewhere needs the cursor at the end. It also takes longer: the default 50 presses took 0.9 s on a Galaxy phone, where clearing took under 0.1 s. DeviceLab on apksim also sends Delete key events now. Browser mode and the other drivers are unchanged.

## [1.1.32] - 2026-12-29

Android flows can now run without an emulator, on apksim (experimental). A file reached by `runFlow` runs its own hooks and a file made only of `runFlow` steps is one flow, both as in Maestro. The HTML report follows the screen recording. On top of that, a long list of fixes across the Android, iOS and web drivers, many of them from contributors.

### ⚠️ Behaviour changes

Each is described in full further down.

- A file reached by `runFlow` or `retry` runs its own `onFlowStart` and `onFlowComplete` ([#277](https://github.com/devicelab-dev/maestro-runner/pull/277)).
- A flow file made only of `runFlow` steps is one flow; add `suite: true` to keep the split ([#284](https://github.com/devicelab-dev/maestro-runner/pull/284)).
- A `runFlow` or `runScript` skipped by its `when:` is reported as skipped, not passed ([#275](https://github.com/devicelab-dev/maestro-runner/pull/275)).
- `scrollUntilVisible` with a `timeout:` of its own keeps looking until that timeout passes ([#283](https://github.com/devicelab-dev/maestro-runner/pull/283)).
- A written `index: 0` counts matches by position ([#306](https://github.com/devicelab-dev/maestro-runner/issues/306)).
- `childOf` with a nested `containsChild` anchor, or an anchor that is only `containsDescendants`, picks a different element ([#325](https://github.com/devicelab-dev/maestro-runner/pull/325), [#309](https://github.com/devicelab-dev/maestro-runner/issues/309)).
- DeviceLab Android: `leftOf` and `rightOf` pick the nearest element ([#302](https://github.com/devicelab-dev/maestro-runner/pull/302)).
- DeviceLab Android: `hideKeyboard` sends Back to a keyboard that is shown, not Escape ([#303](https://github.com/devicelab-dev/maestro-runner/issues/303)).

### Changed

**A file reached by `runFlow` or `retry` runs its own `onFlowStart` and `onFlowComplete`, as in Maestro ([#277](https://github.com/devicelab-dev/maestro-runner/pull/277)).** Only its `env:` was applied before. Maestro runs a sub-flow's hooks around its commands, so a file written as a shared part (log in, open a screen) can set itself up and clean up after itself. A failing `onFlowStart` skips the file's steps, failing steps still run `onFlowComplete`, and a failing hook fails the `runFlow` (in a `retry`, the attempt). **This changes existing flows:** a `runFlow` of a file that has hooks now runs them.

**A flow file made only of `runFlow` steps is one flow, as in Maestro; `suite: true` splits it ([#284](https://github.com/devicelab-dev/maestro-runner/pull/284), [#278](https://github.com/devicelab-dev/maestro-runner/issues/278)).** Such a file was split into one flow per `runFlow`, each with its own report entry and a fresh `output`. It now runs as written: one flow, one report entry, `output` carried from one `runFlow` to the next. **This changes existing runs:** to keep the split, add `suite: true` to the file's header. The parts then run as separate flows, each with the suite file's `env:` under its own; `--parallel` now splits such a file too and hands the parts out to the devices, where it ran the file as one flow before. A `suite: true` file may hold only `runFlow` steps of files, two or more, without `when:`, `else` or inline commands, and no `onFlowStart` or `onFlowComplete` of its own; anything else fails validation and says why. A `suite: true` file reached by a `runFlow` or `retry` runs as one sub-flow, with a warning in the log.
  ```yaml
  appId: com.example.app
  suite: true
  ---
  - runFlow: login.yaml
  - runFlow: cart.yaml
  ```

**A `runFlow` or `runScript` skipped by its `when:` is reported as skipped, not passed ([#275](https://github.com/devicelab-dev/maestro-runner/pull/275)).** The report could not tell a branch that did not run from one that did. The flow's own status is unchanged: a flow with a skipped step still passes. A step skipped by `platform:` no longer prints ✗ in the console.

**`retryTapIfNoChange: false` reads no hierarchy.** It was treated like `true` for the reads around a tap: two hierarchy reads per tap for nothing. Unset is still off, as in Maestro.

**WDA: `waitToSettleTimeoutMs` compares screenshots, not hierarchies ([#312](https://github.com/devicelab-dev/maestro-runner/pull/312)).** The step read the page source at least twice before the tap and twice after it, and one read takes about two seconds on a real iPhone, so a tap with `waitToSettleTimeoutMs: 500` took some eight seconds. After the tap it now waits, up to the same timeout, for two screenshots in a row to be identical, which is how this driver already settles before a step and how Maestro first checks on iOS. Before the tap the option no longer adds a wait of its own: the driver's settle, up to 3 s after a step that can move the screen, is what remains there. `retryTapIfNoChange: true` still compares hierarchies, and settles on screenshots as well.

**WDA: taps and swipes no longer read the whole app first ([#272](https://github.com/devicelab-dev/maestro-runner/pull/272)).** For a touch at a point, XCTest took a snapshot of the app down to the driver's full depth before sending it, though the touch needs only the app's frame; on a heavy screen that read takes seconds. Coordinate gestures (tap, double tap, long press, swipe, drag) now go out at snapshot depth 1, and the depth is set back for finds and page sources. Measured by the contributor on five real iPhones, a tap went from a median of 0.7 to 1.2 s down to 0.31 to 0.38 s, and on a screen with a long live list from about 4 s to 0.9 s.

**`scrollUntilVisible` with a `timeout:` of its own keeps looking until that timeout passes, as in Maestro ([#283](https://github.com/devicelab-dev/maestro-runner/pull/283)).** The step stopped as soon as the screen no longer moved, so a list that fills late was missed. With its own `timeout:` it now keeps looking after the end of the content and fails only when the timeout passes; on the Android drivers and Appium it is also no longer cut at the default 20 scrolls when no `maxScrolls` is given. **This changes existing flows:** such a step whose element is not there, `optional: true` ones included, now takes the whole timeout. A step without a `timeout:` is unchanged.

### Added

**Experimental: Android flows run on apksim, without an emulator ([#307](https://github.com/devicelab-dev/maestro-runner/issues/307), [#322](https://github.com/devicelab-dev/maestro-runner/pull/322)).** apksim, part of Google's Android CLI, runs an Android app as an ordinary process on macOS (arm64) or Linux (x86_64). The runner recognises an apksim device by itself, so the same command works on a phone, an emulator and apksim, and other devices are unaffected:
  ```bash
  ANDROID_CLI_APKSIM=1 android apksim -- adbd --port 5584 --headless --instance apksim-5584 &
  adb connect 127.0.0.1:5584
  maestro-runner --device 127.0.0.1:5584 --app-file app.apk test flows/
  ```
  There are two drivers for it:
  - **DeviceLab, the default, runs inside the app.** apksim runs one process per instance, the app or an instrumentation, so the agent is started as an instrumentation that targets the app under test: the runner points a bundled copy of the agent at the flow's `appId`, signs it and installs it, with no SDK tools needed. From inside the app the agent reads the real accessibility tree, so Compose test tags, React Native `testID`s and Flutter semantics are found, and for native and Compose apps it asks the app itself when it is idle instead of timing a quiet screen.
  - **`--driver uiautomator2` drives the app from outside**, through apksim's control socket, with apksim's view dump as the hierarchy. It sees Android views only, and it keeps working when the app crashes. `--driver apksim` is the same driver under its first name.

  Two options make the default driver faster, both off unless asked for. `--apksim-spare` keeps a second instance standing by with the app installed and its data clean; a `launchApp` or `clearState` that clears state switches to it at once, and the instance left behind is cleared in the background. It does nothing for flows that never clear state. `--apksim-fast-idle` stops the idle check waiting for animations that leave the screen's elements unchanged; a tap can then land in the middle of a screen transition, so it is for apps without animated transitions. A sample suite of 10 flows that each clear state takes 16.7 s, 12.6 s with the spare, 12.7 s with fast idle and 8.7 s with both; the same suite takes 42 s with `--driver uiautomator2`.

  What to expect: an instance holds one app, with no system UI, other apps or Google Play services, and no screen recording. Some apps do not start under apksim at all. Neither driver uses a documented interface, so an Android CLI update can break them; tested with Android CLI 1.1.17205650 on macOS. Setup and the limits of each driver are in [docs/apksim.md](docs/apksim.md).

**WDA: `--launch-env NAME=value` sets an environment variable for every launch the runner makes ([#323](https://github.com/devicelab-dev/maestro-runner/pull/323)).** It is repeatable, and covers the launch that comes with a new session as well as each `launchApp`, whose own `environment` wins for the same name. An app that iOS starts itself, for an `openLink` or a tap on its icon, does not get it. It is for what a whole run needs and a flow should not carry, such as a library search path on a real iPhone; on a simulator `launchctl setenv` could do it, and a device has no such place.

**`repeat` takes `timeout:` (ms).** Once it has passed, no new round starts; the round running finishes and the step passes. It takes `${...}`. A `while` without `times` or `timeout` still stops at 1000 rounds, and now says so.

**A `timeout` or a scroll `speed` may be a `${...}` expression, as in Maestro ([#279](https://github.com/devicelab-dev/maestro-runner/pull/279)).** `extendedWaitUntil`, `waitForAnimationToEnd` and `scrollUntilVisible` failed validation with one. A value that is not a number fails the step and names what it resolved to.

**`config.yaml`'s `executionOrder` is applied, as in Maestro.** The flows under `flowsOrder` run first, in the order listed, then the rest. A flow is listed by its `name:`, or by its file name without the extension. With `continueOnFailure: false`, the flows listed after one that failed are not run and are reported skipped, with the reason; flows outside the list still run. A listed name that matches no flow prints a warning. With `--parallel` the listed flows are handed out first, so the order is the order they start in. The key was ignored before.
  ```yaml
  executionOrder:
    continueOnFailure: false
    flowsOrder:
      - Sign in
      - onboarding
  ```

**HTML report: the steps follow the screen recording ([#237](https://github.com/devicelab-dev/maestro-runner/issues/237)).** With `--record` (or `--video`), opening a flow's recording puts it beside the steps: the step the video is at is marked as it plays, and each step has its time on the video; a click on it plays the recording from that step. Steps inside `runFlow`, `repeat` and `retry` are included. `report.json` gains `artifacts.videoStartTime` in each flow's file; the times are within about a second, as a recorder takes a moment to produce its first frame. A report made by an older version shows the recording as before.

**The steps inside a `runFlow`, `repeat` or `retry` are in the report as they run ([#276](https://github.com/devicelab-dev/maestro-runner/pull/276)).** They were written only when the outer step ended, so a long `runFlow` showed as one running step until it finished. The flow's file now gains them while the step runs, written at most four times a second, so a large `repeat` takes the same time as before. The finished report is unchanged. A flow whose step crashed keeps the steps written so far, with the nested step that was running ([#287](https://github.com/devicelab-dev/maestro-runner/pull/287)).

**JUnit carries each flow's tags** as `<property name="tags" value="smoke, auth"/>`, as Maestro writes them. `report.json` is unchanged.

### Fixed

**DeviceLab iOS: a real iPhone on iOS 17 or later starts even though Xcode 16 logs "The device is passcode protected" ([#321](https://github.com/devicelab-dev/maestro-runner/pull/321)).** Xcode 16 writes that line (`DTDKRemoteDeviceConnection`, `com.apple.mobile.notification_proxy`) for unlocked iOS 17+ devices while the test session starts normally. The driver read it as a locked phone, stopped xcodebuild and failed the start with "the iPhone is locked", with no retry. The lock messages now count only once xcodebuild has exited. A phone that is really locked still fails the start: xcodebuild exits with the message, prints nothing for the stall window, or the agent does not answer in time.

**WDA: an app that crashes on launch in one flow does not fail the flows after it ([#313](https://github.com/devicelab-dev/maestro-runner/pull/313)).** After four "app is not running" or lost-session errors within six seconds, with no step passing in between, the driver stops the flow with the crash diagnosis. It kept that verdict for as long as it lived, so in a folder run every later flow on the device failed at its first step with the same message. The verdict and the count now end with the flow, so errors in separate flows no longer add up to one. A flow whose own app keeps crashing still stops the same way.

**`childOf` with an anchor that is only `containsDescendants` acts in the nearest container that holds a match ([#309](https://github.com/devicelab-dev/maestro-runner/issues/309)).** `childOf: {containsDescendants: [{text: "B"}]}` matches every element whose bounds hold "B", up to the root, and the anchors were tried in document order, so the root won and the step acted on the first match on the screen: in a list, the first row's button, whichever row held "B". The anchors are now tried from the innermost out, so in a list the step acts in the row that holds "B", which is what Maestro does on such a list. An `index:` on the step now counts inside that row, not over the whole screen. An anchor with an `id`, `text`, size, state or `index:` of its own is unchanged. In the DeviceLab Android, UIAutomator2, Appium and WDA drivers.

**DeviceLab Android: `childOf` around a nested `containsChild` finds the element ([#325](https://github.com/devicelab-dev/maestro-runner/pull/325), [#324](https://github.com/devicelab-dev/maestro-runner/issues/324)).** `childOf: {containsChild: {containsChild: X}}` failed with "no elements match relative criteria" where Maestro finds the row that holds X: an anchor that was itself relative lost its place in the tree, so the middle level picked the element it was given, not the one around it. **This can change existing flows:** such an anchor is now the element its selector matched, as when it is the anchor directly; before, it took the bounds of the nearest clickable element around it, so `below: {text: X, childOf: {id: list}}` now measures from X itself.

**`tapOn` and `tapOnPoint` expand `${...}` in a `point:` ([#320](https://github.com/devicelab-dev/maestro-runner/pull/320), [#319](https://github.com/devicelab-dev/maestro-runner/issues/319)).** `tapOn: {point: ${POINT}}` failed with "expected 'x, y' format, got: ${POINT}": the selector of a `tapOn` was expanded and its `point` was not.

**DeviceLab Android: `scrollUntilVisible` stops when the app is gone and the home screen is in front.** If the app crashed or closed while the step was scrolling, the step kept swiping the launcher until its scrolls or its time ran out, and failed with "Element not found". It now ends at once and says the app left the screen. Another app coming to the front does not end the step, since a flow may have opened it on purpose.

**iOS simulators: `openLink` refuses a link over 2,047 bytes.** `simctl openurl` passes on only that much of a URL and reports success, so a longer deep link opened the app on a cut route and the step passed. The step now fails and gives both sizes. A real iPhone is not affected.

**WDA: a busy app no longer holds a step for the time of a spindump.** When the app is still busy after XCTest's own wait, XCTest takes a spindump of it for its report, and the step in flight does not return until that is done: tens of seconds on a loaded machine. The runner is now started with that turned off. The DeviceLab iOS driver already skipped it.

**A workspace folder with `[`, `*` or `?` in its name runs its flows.** With a `flows:` list in `config.yaml`, the folder's own path was read as part of the pattern, so in a folder such as `tests [v2]` a pattern like `auth/*` matched nothing and the run found no flows. Only the pattern is a pattern now.

**Android: `hideKeyboard` reads the app in front from the current state.** After an app stopped responding, Android's window dump opens with the state saved at that moment, and the step took the focused app from there. It could then treat the keyboard as another app's and send Escape where Back was right. DeviceLab driver.

**Android `--record`: a recording that does not start says why.** The error was "screenrecord did not start" whatever the device had printed, a refused size or `Permission denied` for example. The device's message is now part of it. DeviceLab and UIAutomator2 drivers.

**DeviceLab Android: `hideKeyboard` no longer sends Escape to the app ([#303](https://github.com/devicelab-dev/maestro-runner/issues/303)).** The step sent Escape first, and most keyboards pass that key on to the app, which can act on it: a dialog that closes on Escape closed with the keyboard, and the next step failed. While the keyboard is shown for the focused app the step now sends Back once, which the keyboard takes and the app never sees. Back is still never sent with no keyboard up. Escape is kept only for a keyboard left on screen by another app.

**UIAutomator2 driver: a hidden keyboard no longer blocks taps and asserts on Android 12 and older ([#304](https://github.com/devicelab-dev/maestro-runner/pull/304)).** On some devices (a Xiaomi tablet on Android 8.1, for one) the hidden keyboard window keeps a full-screen frame, and every `tapOn` and `assertVisible` below the status bar failed with "keyboard is covering it". The keyboard's frame is now read as the DeviceLab driver reads it: a hidden window is skipped, and a full-screen frame is cut down by its content insets.

**iOS (DeviceLab): a view the app draws on top of a presented screen is found ([#285](https://github.com/devicelab-dev/maestro-runner/issues/285)).** A sheet built as a plain view and added to the window over a presented view controller was missing from `hierarchy`, and its elements were never found, while `--driver wda` had them. The tree leaves out what is behind a modal view, so a tap cannot land on a button behind a sheet, and a presented screen counts as modal: that also dropped what the app drew over it. The driver now reads that too: when a lookup misses, it asks the agent again for what is drawn on top of the modal view (after the first miss, then at 1, 2, 4 and 8 s of waiting), `assertNotVisible` and `extendedWaitUntil: notVisible` check it once before they pass, and `hierarchy` always shows it. Content behind a modal view is still left out.

**`waitForAnimationToEnd` no longer fails the flow on one failed screenshot ([#305](https://github.com/devicelab-dev/maestro-runner/issues/305)).** The step compares screenshots until the screen stops changing, and a capture can fail while a window is being redrawn, on CI emulators most of all. One such failure ended the step with "Failed to take screenshot". The step now asks again until its timeout, on the DeviceLab Android, UIAutomator2 and WDA drivers. It fails only when not one screenshot could be taken in the whole wait.

**A written `index: 0` counts matches by position, as every other index does ([#306](https://github.com/devicelab-dev/maestro-runner/issues/306)).** With `index: 0` the lookup took the path meant for a selector with no index, which on Android prefers a clickable match: with a label above a button of the same text, `index: 0` and `index: 1` both tapped the button. As in Maestro, any written index now drops the clickable preference and counts matches from the top of the screen, on the DeviceLab Android, UIAutomator2, WDA and Appium drivers. **Behaviour change:** a flow that writes `index: 0` and relied on the clickable match now gets the first match by position; remove the `index` to keep the old pick.

**DeviceLab Android: a check right after leaving Chrome looks in the app too.** With `assertVisible`, `assertNotVisible` or `extendedWaitUntil` as the first step after Back from Chrome, the step asked the page whose connection had just closed: the visible checks failed at once with `EOF`, and `assertNotVisible` passed whatever the app showed. They now look in the app, in the time the step has left. With the browser still in front, a page that does not answer a visible check is asked again until the step's time is up.

**DeviceLab Android: the driver starts on Android 8.1 and older ([#301](https://github.com/devicelab-dev/maestro-runner/issues/301)).** It was started with `am instrument --no-hidden-api-checks`, an option that exists only from Android 9 (API 28), so on an older device the start failed with `Unknown option: --no-hidden-api-checks` before the first step. The option is now left out below API 28.

**A flow that fails in `onFlowStart` shows why in the report ([#299](https://github.com/devicelab-dev/maestro-runner/issues/299)).** The hook's steps were never written into the flow's detail, so `report.html` showed only the flow's first command, not run, with no error and no screenshot. The steps `onFlowStart` and `onFlowComplete` ran are now listed in `report.html` and Allure as a group before and after the flow's commands, each with its status, error and screenshot; JUnit attaches the failing hook step's screenshot. In `flows/flow-NNN.json` they are two new lists, `onFlowStart` and `onFlowComplete`, beside `commands`, whose entries and indexes are unchanged. After a failed `onFlowStart` the flow's own commands are `skipped`, not `pending`.

**DeviceLab Android: `copyTextFrom` copies the content-desc of an element that has no text.** The step passed but copied an empty string, so labels that Compose and React Native apps expose only as a content-desc could not be copied. ([#300](https://github.com/devicelab-dev/maestro-runner/issues/300))

**DeviceLab Android: `leftOf` and `rightOf` pick the nearest element, not the one with the smallest horizontal gap ([#302](https://github.com/devicelab-dev/maestro-runner/pull/302)).** They ranked matches by the gap along x alone, so a control in another row that started nearer won over the one beside the anchor: `{rightOf: "Sound"}` on a dialog's first row tapped the navigation bar's Home button instead of the switch in the label's row. They now rank by the distance between centres, as Maestro and the iOS driver do. `below` and `above` are unchanged.

**DeviceLab Android: a step right after leaving Chrome looks in the app, not on the dead CDP connection ([#295](https://github.com/devicelab-dev/maestro-runner/pull/295)).** When the app opened Chrome and the flow went back to the app, the runner could notice Chrome's DevTools socket only after the Back, take the next step into browser mode and lose the socket at once. `tapOn`, `inputText` and `eraseText` then kept polling the closed connection until the timeout (`Element not found: CDP connection dead`) while the element was on the app's screen. They now go back to the app's lookup, in the time the step has left. While the browser socket is still there they stay on CDP as before.

**DeviceLab: `longPressOn` and `doubleTapOn` with only a `point:` press that place on the screen, as `tapOn`'s `point:` does ([#288](https://github.com/devicelab-dev/maestro-runner/pull/288)).** The point was read only as a place inside an element a selector found, so with no selector DeviceLab Android failed with `Element not found: no selector specified`, and DeviceLab iOS pressed the middle of whichever element a selector-less lookup found first (a status-bar clock, a widget) while the step passed. A `point:` next to a selector is unchanged: still a place inside that element.

**DeviceLab iOS: running tests no longer fills the iPhone's storage ([#298](https://github.com/devicelab-dev/maestro-runner/pull/298)).** The agent is one test that runs until the run stops it, and Xcode was recording the screen for all of it and never cleaning the recording up: about 150 MB of System Data per minute of testing on a real iPhone, until installs failed with "No space left on device". The agent now starts with screenshots instead of a recording and keeps no attachments, on real devices, simulators and `--driver devicelab-legacy`. Space already lost was only freed by erasing the iPhone in the report we have.

**DeviceLab Android: in Chrome, `assertVisible`, `assertNotVisible`, `tapOn` and the other finds also see Chrome's own UI ([#296](https://github.com/devicelab-dev/maestro-runner/pull/296)).** With Chrome in front every find went to the page over CDP, so the address bar (`com.android.chrome:id/url_bar`), the tab switcher and the menu were never found: `assertVisible` on the address bar failed on every page. Once the page has answered for a second, without a break, that it does not hold a text or id selector, the selector is looked up on the screen, outside the `android.webkit.WebView` that holds the page and the frames around it, so a page text is not matched twice. While the page cannot be asked (still loading or `about:blank`, CDP not answering) the step waits for it, so `tapOn: {id: content}` does not tap the `android:id/content` frame, and a page that draws its own `Home` link a moment after it loaded is not answered for by Chrome's Home button. `assertNotVisible` passes only when the element is gone from both. CSS, relative and index selectors stay on the page.

**`appId: ${X}` can use an `X` from the flow's own `env:`.** The appId was expanded before the flow's `env:` was applied, so it read "undefined"; only `-e` worked.

**Android (DeviceLab driver): typing into a form no longer waits on a field that already has focus.** A tap on a text field waited 300 ms for the screen to change when only the focus had moved, and the `inputText` after it waited 1.5 s when the keyboard had pushed the form up, because the focused field was no longer where it was tapped. Both waits now end as soon as the tapped field has focus; a field that kept focus because the tap did nothing is still not typed into. Nine login and checkout flows on a Samsung M16 went from 118 s to 97 s. The DEBUG log also shows where `launchApp` and `waitForAnimationToEnd` spend their time.

**Android: adb calls time out instead of hanging the run.** A call to adb that never answered (a device dropping off USB, a stuck `adbd`) hung the whole run. Calls now stop after 60 s with an error naming the adb command; installs, push and pull get 10 minutes. The two adb calls made while picking a device (`adb devices`, `get-state`) stop after 30 s.

**DeviceLab iOS: `all: allow` and `all: deny` also set each permission by name.** A simulator on iOS 27 stores `all` without applying it: the app still reads every permission as not asked, so it prompts (and `all: deny` denied nothing). The named calls go out together with `all`, so a launch waits no longer; a permission the simulator refuses is skipped. `all: unset` is unchanged.

**DeviceLab iOS on a real iPhone: signing accepts a team profile with a legacy App ID prefix ([#293](https://github.com/devicelab-dev/maestro-runner/issues/293)).** Older Apple Developer teams have a wildcard App ID whose prefix is not the Team ID, and Xcode picks that profile for the agent. maestro-runner expected `<team id>.<bundle id>` and stopped with `provisioning profile "iOS Team Provisioning Profile: *" is for "AAAAAAAAAA.*", not BBBBBBBBBB.dev.devicelab.agent...`, though iOS runs what such a profile signs. The App ID is now matched against the profile's own prefix, and `--team-id` against the profile's team. Since 1.1.29.

**Web: a page that stops answering fails its step instead of hanging the run ([#294](https://github.com/devicelab-dev/maestro-runner/issues/294)).** A step's timeout was only checked between lookup attempts, and most calls to the page had no time limit, so one call that got no reply held the step for good: a `tapOn` with a 17 s timeout ran until the CI job was killed. Every call to the page now has a limit: what is left of the step's timeout while an element is looked up, and 60 s for a call that had none. A lookup that ends this way says `the page stopped answering` and names the call. A flow's own `evalBrowserScript` keeps waiting as long as its script does.

**DeviceLab iOS: tapping a notification banner on the home screen opens it ([#292](https://github.com/devicelab-dev/maestro-runner/issues/292)).** A tap near the top of the screen first swiped a notification banner away, so a banner sliding in over the app did not swallow a tap meant for the element under it. With the app closed that also removed the banner a flow was tapping: `tapOn: "<notification text>"` passed, the banner was gone and the tap landed on the home screen. On the home screen the banner now stays and takes the tap. With an app in front it is still cleared, as before.

**DeviceLab iOS simulators: starting the agent brings back the app that was in front ([#274](https://github.com/devicelab-dev/maestro-runner/pull/274), [#273](https://github.com/devicelab-dev/maestro-runner/issues/273)).** A fresh agent start sent the app that was in front to the background, so a `hierarchy` or a step that did not launch an app saw the wrong screen. The driver now reads which app is in front before it launches the agent and launches that app again once the agent answers: the same process on the same page, in about a quarter of a second. A re-attach to a running agent changes nothing.

**DeviceLab Android, browser mode: connecting to Chrome closes only the tabs the runner opened ([#281](https://github.com/devicelab-dev/maestro-runner/pull/281)).** Every connect to Chrome's DevTools closed every tab but the one the runner keeps, so on a phone a person also uses, the first connect closed all of their open tabs. The tabs Chrome lists at the runner's first look are now never closed; the runner's own extra tabs are still closed, so the ones `openLink` opens do not pile up.

**DeviceLab iOS: back-to-back airplane mode steps each bring the app back ([#252](https://github.com/devicelab-dev/maestro-runner/issues/252)).** The next step started while Settings was still in front, so only the first toggle returned to the app. The step now waits up to 3 s for the app to be in front again. An airplane mode step's outcome ("already enabled", …) now shows in the console and the reports.

### Contributors

[@luka-vladika-happening-xyz](https://github.com/luka-vladika-happening-xyz)
1. A `runFlow`'s or a `retry`'s file runs its own hooks ([#277](https://github.com/devicelab-dev/maestro-runner/pull/277))
2. A file made only of `runFlow` steps is one flow, and `suite: true` splits it ([#284](https://github.com/devicelab-dev/maestro-runner/pull/284), [#286](https://github.com/devicelab-dev/maestro-runner/pull/286), [#278](https://github.com/devicelab-dev/maestro-runner/issues/278))
3. A step skipped by its `when:` is reported skipped ([#275](https://github.com/devicelab-dev/maestro-runner/pull/275))
4. The steps inside a `runFlow` are in the report as they run, also after a crash ([#276](https://github.com/devicelab-dev/maestro-runner/pull/276), [#287](https://github.com/devicelab-dev/maestro-runner/pull/287))
5. A `timeout` or a scroll `speed` may be a `${...}` expression ([#279](https://github.com/devicelab-dev/maestro-runner/pull/279))
6. `scrollUntilVisible` with its own `timeout:` looks until it passes ([#283](https://github.com/devicelab-dev/maestro-runner/pull/283))
7. WDA coordinate gestures at snapshot depth 1 ([#272](https://github.com/devicelab-dev/maestro-runner/pull/272))
8. DeviceLab iOS: the agent's start brings back the app in front ([#274](https://github.com/devicelab-dev/maestro-runner/pull/274), [#273](https://github.com/devicelab-dev/maestro-runner/issues/273))
9. DeviceLab Android: connecting to Chrome leaves the tabs that were open before ([#281](https://github.com/devicelab-dev/maestro-runner/pull/281))

[@losey-kim](https://github.com/losey-kim)
1. DeviceLab Android: in Chrome, finds also see Chrome's own UI ([#296](https://github.com/devicelab-dev/maestro-runner/pull/296))
2. DeviceLab Android: a step right after leaving Chrome looks in the app ([#295](https://github.com/devicelab-dev/maestro-runner/pull/295))
3. `longPressOn` and `doubleTapOn` with only a `point:` ([#288](https://github.com/devicelab-dev/maestro-runner/pull/288))
4. DeviceLab Android: `leftOf` and `rightOf` pick the nearest element ([#302](https://github.com/devicelab-dev/maestro-runner/pull/302))

[@tajchert](https://github.com/tajchert)
1. The first apksim driver, over apksim's control socket ([#322](https://github.com/devicelab-dev/maestro-runner/pull/322))

[@bulatgaleev](https://github.com/bulatgaleev)
1. WDA: `--launch-env NAME=value` ([#323](https://github.com/devicelab-dev/maestro-runner/pull/323))
2. WDA: `waitToSettleTimeoutMs` compares screenshots ([#312](https://github.com/devicelab-dev/maestro-runner/pull/312))
3. WDA: a crash loop ends with the flow it happened in ([#313](https://github.com/devicelab-dev/maestro-runner/pull/313))

[@synology-davidlo](https://github.com/synology-davidlo)
1. `tapOn` expands `${...}` in a `point:` ([#320](https://github.com/devicelab-dev/maestro-runner/pull/320), [#319](https://github.com/devicelab-dev/maestro-runner/issues/319))
2. DeviceLab Android: a nested `containsChild` anchor keeps its place in the tree ([#325](https://github.com/devicelab-dev/maestro-runner/pull/325), [#324](https://github.com/devicelab-dev/maestro-runner/issues/324))
3. Reported `childOf` with only `containsDescendants` acting on the first row of a list ([#309](https://github.com/devicelab-dev/maestro-runner/issues/309))

[@Jackson-park](https://github.com/Jackson-park)
1. DeviceLab iOS: a passcode warning from a running xcodebuild does not fail the start ([#321](https://github.com/devicelab-dev/maestro-runner/pull/321))

[@Atsushi570](https://github.com/Atsushi570)
1. DeviceLab iOS: the agent's screen recording no longer fills the iPhone ([#298](https://github.com/devicelab-dev/maestro-runner/pull/298))

[@darkmanno6](https://github.com/darkmanno6)
1. UIAutomator2: a hidden keyboard no longer blocks taps on Android 12 and older ([#304](https://github.com/devicelab-dev/maestro-runner/pull/304))

[@pranayairan](https://github.com/pranayairan)
1. Asked for apksim support ([#307](https://github.com/devicelab-dev/maestro-runner/issues/307))

[@kernoeb](https://github.com/kernoeb)
1. Reported the driver not starting on Android 8.1 and older ([#301](https://github.com/devicelab-dev/maestro-runner/issues/301)) and `hideKeyboard` sending Escape to the app ([#303](https://github.com/devicelab-dev/maestro-runner/issues/303))

[@ahmedu007](https://github.com/ahmedu007)
1. Reported `waitForAnimationToEnd` failing on one failed screenshot ([#305](https://github.com/devicelab-dev/maestro-runner/issues/305)) and `index: 0` skipping the position order ([#306](https://github.com/devicelab-dev/maestro-runner/issues/306))

[@jack6231](https://github.com/jack6231)
1. Reported DeviceLab iOS missing a view drawn over a presented screen ([#285](https://github.com/devicelab-dev/maestro-runner/issues/285))

[@phazei](https://github.com/phazei)
1. Reported a flow failing in `onFlowStart` with no reason in the report ([#299](https://github.com/devicelab-dev/maestro-runner/issues/299))

[@reeco-rgb](https://github.com/reeco-rgb)
1. Reported `copyTextFrom` copying an empty string from a content-desc ([#300](https://github.com/devicelab-dev/maestro-runner/issues/300))

[@REW1L](https://github.com/REW1L)
1. Reported a web step hanging on a page that stops answering ([#294](https://github.com/devicelab-dev/maestro-runner/issues/294))

[@VladyslavDmitriiev](https://github.com/VladyslavDmitriiev)
1. Reported signing refusing a team profile with a legacy App ID prefix ([#293](https://github.com/devicelab-dev/maestro-runner/issues/293))

[@turbogerald](https://github.com/turbogerald)
1. Reported a tap on a notification banner dismissing it ([#292](https://github.com/devicelab-dev/maestro-runner/issues/292))

[@georgetarazi-swipejobs](https://github.com/georgetarazi-swipejobs)
1. Reported back-to-back airplane mode steps on DeviceLab iOS ([#252](https://github.com/devicelab-dev/maestro-runner/issues/252))

[@kartikprakash1](https://github.com/kartikprakash1)
1. Asked for the recording beside the flow's steps ([#237](https://github.com/devicelab-dev/maestro-runner/issues/237))

## [1.1.31] - 2026-11-11

A fix release for 1.1.30, whose GitHub release was withdrawn. Everything listed under 1.1.30 below ships in 1.1.31. On top of it: WDA answers the permission prompts a flow does not tap (a 1.1.30 regression), taps after a check wait for the screen to settle, WDA page-source lookups on real iPhones are much faster, and a few smaller fixes.

### Changed

**WDA: page-source lookups are much faster on real iPhones ([#266](https://github.com/devicelab-dev/maestro-runner/pull/266)).** A lookup that falls back to the page source (a selector not on screen yet, an optional step, `when: visible`, relative selectors, `index:`, `copyTextFrom`) now asks for it without the `visible` and `accessible` attributes, which WebDriverAgent computes for every element with an accessibility call each and the matcher never reads: on a heavy screen a page source went from about 25 s to 2.4 s. The report and the `hierarchy` command still get every attribute.

**WDA: `--wait-for-idle-timeout` above 0 no longer sends settings WebDriverAgent ignores ([#267](https://github.com/devicelab-dev/maestro-runner/issues/267)).** The value never changed anything on WDA: WebDriverAgent reads `shouldWaitForQuiescence` only when a session starts, takes `waitForIdleTimeout` in seconds, and every `launchApp` set it back to 0. On WDA only `0` has an effect, turning off the settle before each action, and the flag's help now says so.

### Fixed

**WDA: a flow that taps one permission prompt's button still gets the other prompts answered ([#264](https://github.com/devicelab-dev/maestro-runner/issues/264), [#265](https://github.com/devicelab-dev/maestro-runner/pull/265)).** Since 1.1.30, a flow that taps a prompt's button itself (`tapOn: "Ask App Not to Track"`) turned off WDA's automatic answer for the whole session, so a later prompt the flow never meant to answer (notifications) stayed up over the app and every later step failed behind it. A lookup that finds nothing now answers such a prompt as WDA would have (`Allow…`, or `Don't Allow…` with `permissions: {all: deny}`) and looks again. The prompts the flow taps are still left to it, and a flow with `acceptAlert` or `dismissAlert` is unchanged.

**WDA: `kAXErrorServerNotFound` fails the step at once and says what it is ([#268](https://github.com/devicelab-dev/maestro-runner/issues/268)).** On real iPhones, after a `clearState` reinstall, the app sometimes runs without its accessibility server, and every page source fails with this error. A lookup polled to its timeout, each poll a page source of 8 to 10 s, and failed with "not visible within 30s", which read like a slow screen. The condition does not clear within a flow, so the step now fails at the first such read with "the app's accessibility server is not running (kAXErrorServerNotFound): WDA can reach the device but not the app; a relaunch does not help, restarting the device does".

**WDA: a tap after a check waits for the screen to settle ([#269](https://github.com/devicelab-dev/maestro-runner/pull/269)).** The driver settles before an action when the step before it may have moved the screen, but any other step cleared that, so a check or a script between two taps made the second tap skip it. When a tap opened a sheet, the check passed while the sheet was still sliding up (WebDriverAgent reports its final frame), and the next tap on the sheet went out mid-slide and was lost. A step that neither acts nor moves the screen (an assert, a script, a condition) now leaves it as it was.

**WDA: `eraseText` on a simulator no longer hides the keyboard for the rest of the run ([#270](https://github.com/devicelab-dev/maestro-runner/pull/270)).** WebDriverAgent cleared a field with a hardware keyboard's Clear key. On a simulator iOS then took a hardware keyboard as attached and kept the software keyboard off screen whenever a field had focus, so anything an app shows with the keyboard never appeared. On a simulator the field is now cleared with typed backspaces, as Maestro does; a real iPhone keeps the Clear key.

**DeviceLab iOS: `launchApp` with `stopApp: false` keeps the running app ([#261](https://github.com/devicelab-dev/maestro-runner/pull/261)).** The launch applied the default permissions first, and iOS kills an app whose permissions change, so the app restarted and lost its state. With `stopApp: false`, permissions and `clearKeychain` are no longer applied (a log line says so when the flow gives them).

**DeviceLab iOS: `hideKeyboard` no longer swipes on the keyboard while it is still sliding in.** The iOS agent took the screen size from the keyboard's frame. Right after a field took focus, that frame still lay below the screen, so the dismiss swipes started at the centre of a screen twice as tall: on the keys, where they dismiss nothing. Since 1.1.30 fails the step when the keyboard stays up ([#259](https://github.com/devicelab-dev/maestro-runner/issues/259)), flows that passed in 1.1.29 failed there (React Native's RNTester `text.yml` on iOS 27, 4 of 6 runs). The agent now reads the screen size from the app, waits for the keyboard to stop moving, and never starts the swipes below the keyboard.

### Contributors

[@luka-vladika-happening-xyz](https://github.com/luka-vladika-happening-xyz)
1. WDA answers the permission prompts a flow does not tap ([#264](https://github.com/devicelab-dev/maestro-runner/issues/264), [#265](https://github.com/devicelab-dev/maestro-runner/pull/265))
2. WDA lookups read the page source without `visible` and `accessible` ([#266](https://github.com/devicelab-dev/maestro-runner/pull/266))
3. WDA settles before a tap that follows a check ([#269](https://github.com/devicelab-dev/maestro-runner/pull/269))
4. WDA `eraseText` on a simulator keeps the keyboard on screen ([#270](https://github.com/devicelab-dev/maestro-runner/pull/270))
5. Reported `--wait-for-idle-timeout` doing nothing on WDA ([#267](https://github.com/devicelab-dev/maestro-runner/issues/267)) and `kAXErrorServerNotFound` ([#268](https://github.com/devicelab-dev/maestro-runner/issues/268))

[@benalbrecht](https://github.com/benalbrecht)
1. DeviceLab iOS `launchApp` with `stopApp: false` keeps the running app ([#261](https://github.com/devicelab-dev/maestro-runner/pull/261))

[@emil-doychev-bijenkorf](https://github.com/emil-doychev-bijenkorf)
1. Reported `copyTextFrom` ignoring a `childOf` anchor's index on 1.1.29 ([#262](https://github.com/devicelab-dev/maestro-runner/issues/262)), fixed by #241 in 1.1.30

## [1.1.30] - 2026-11-02

This release closes more gaps with Maestro: `index:` counts matches by their position on screen, a long press holds 3 s on every driver, a `${…}` that throws fails its step, and DeviceLab iOS `hideKeyboard` fails when the keyboard stays up. WDA can see and tap system permission prompts, can drive a WebDriverAgent that is already running (`--wda-url`) or keep one between runs (`--reuse-wda`), and reads typed text back to retype dropped characters. New options: `--pause-on-failure`, `--find-timeout` and `inputText` `retype: false`. The DeviceLab agents on Android and iOS now listen on loopback only and answer only the run that started them. Contributors sent 23 pull requests and many precise bug reports, credited at the end.

### ⚠️ Behaviour changes

**DeviceLab iOS: `hideKeyboard` fails when the keyboard is still up after its dismiss swipes, as in Maestro ([#259](https://github.com/devicelab-dev/maestro-runner/issues/259)).** Since 1.1.28 the step passed with the keyboard still up, so the flow failed later, on a tap the keyboard covered or a wait for it to go, with nothing pointing at `hideKeyboard`. Maestro has failed the step since 2.2. The swipes close the keyboard over a scroll view that dismisses it on drag; on other screens (a React Native `ScrollView` without `keyboardDismissMode`) use `pressKey: Enter` on a field whose return key closes the keyboard, or tap a label. WDA's `hideKeyboard` presses return and is unchanged. Reported by @georgetarazi-swipejobs.

**A `${…}` whose JavaScript throws fails its step, even with `optional: true`, as in Maestro.** The expression was left in the step as literal text, so `inputText` typed `${output.user.email}`, a selector searched for it, a `when:` read it as false, and `env:` passed it on; the flow then failed somewhere else, or passed with the wrong input. The step now fails with the JavaScript error and does not run. This covers step fields, selectors, `runFlow`'s `when:` and `env:`, and `repeat`'s `while:` and `times:`. A name that was never declared still reads as `undefined`. ([#250](https://github.com/devicelab-dev/maestro-runner/pull/250))

**DeviceLab Android: `inputText` types short text into an empty field key by key, as Maestro does.** Text of up to 8 ASCII characters goes in as key events, so apps that react to each keystroke see every one: a one-time-code box that moves to the next box, a PIN, an input mask. The field was set in one call, which such apps saw as a single change. Longer or non-ASCII text is still set in one call, and a field that already holds text is still typed into at the cursor. When the app moves focus while the text goes in, the first field is no longer read back and retyped.

**A long press with no duration holds 3 s on every driver, as Maestro's does on Android, iOS and web.** DeviceLab Android, UIAutomator2, Appium and DeviceLab iOS held 1 s, the old DeviceLab iOS driver 0.8 s and the browser driver 1 s (`longPressOn`, and `tapOn` or `tapOnPoint` with `longPress`). WDA already held 3 s. A flow that gives `duration:` is unchanged, except on DeviceLab iOS, which raised any duration under 1 s to 1 s: `duration: 500` now holds 500 ms.

**A run cancelled before its flows finish reports `failed`, not `passed`.** Its flows were marked skipped, and a run of skipped flows counted as passed: a run cancelled before any flow started reported `passed`, with `report.json` left at `running` and those flows at `pending`, and one cancelled inside a flow had `report.json` say `passed`. Those flows stay skipped, a flow the run never reached now reads skipped with `run cancelled` in `report.json` too, and the run's `status` is `failed` unless every flow passed. `report.json` keeps its fields; only that value changes. This applies to runs driven through the executor with a cancellable context. Ctrl-C on `maestro-runner test` already exits with code 1, and still does.

**`index:` counts matches by their position on screen, top to bottom then left to right, as Maestro does (DeviceLab Android, UIAutomator2, Appium, WDA, DeviceLab iOS).** Clickable matches were put first before the index was applied, so `below: "Connections", text: ".+", index: 0` on Android's Settings tapped a navigation-bar button (clickable, matched by its content-desc) instead of the summary line under "Connections", and left the app; `copyTextFrom` with that selector copied an empty string. Maestro puts clickable matches first only when there is no index, and with one sorts by position. Now so do these drivers, for plain and relative selectors, and a negative index counts from the bottom-right. A flow whose index relied on clickable matches coming first may now pick a different element. A selector without `index:` is unchanged. DeviceLab iOS counted its matches in the order of the accessibility tree, where a tab bar comes before the content above it; it now counts by position too. ([#254](https://github.com/devicelab-dev/maestro-runner/issues/254))

**`tapOn` with `text:` or `id:` and an `index:` taps that match on DeviceLab Android, and with an index, a match that contains another match is not counted, as in Maestro (DeviceLab Android, UIAutomator2, Appium, WDA).** DeviceLab Android sent such a tap to its agent, which tapped the first match whatever the index, so `index: 1` tapped the same element as `index: 0` and an index past the last match passed. It now picks by position and fails an index with no match ("no element at index 5: 2 match(es)"). A container whose description matches the text of a label inside it, such as YouTube's "Home" tab around the "Home" label, used to count as a match of its own, so `index: 1` picked that label instead of the next "Home" on screen. Maestro keeps only the innermost match there, and now so do these drivers when an index is given; without one, nothing changes. On a Pixel with 3-button navigation, `tapOn: {text: "Home", index: 1}` in YouTube taps the navigation bar's Home button, as in Maestro 2.10. Reported by [@losey-kim](https://github.com/losey-kim). ([#260](https://github.com/devicelab-dev/maestro-runner/issues/260))

**DeviceLab Android: `setOrientation: PORTRAIT` and `LANDSCAPE` turn the screen.** They passed without doing anything: the on-device agent answered the request and left the display as it was. Every orientation is now set over adb as Maestro does, with `LANDSCAPE` turning the same way as `LANDSCAPE_LEFT`, and the step waits for the display to turn. A flow that ran in portrait after one of these steps now runs in landscape. Reported in [#256](https://github.com/devicelab-dev/maestro-runner/issues/256).

**WDA: `hideKeyboard` drags the keyboard away instead of pressing return, as Maestro does.** Return submitted the form or closed the screen the keyboard belonged to, so a `hideKeyboard` between two fields could send a half-filled form. The driver now makes Maestro's two short drags (up 3% of the screen in 50 ms, then left), which a scroll view turns into a dismissal, and stops as soon as the keyboard is gone. They start at the point nearest the centre of the screen, above the keyboard, that no control covers (8 pt clearance), inside a scroll view when the screen has one: Maestro starts them at the exact centre, where a checkbox or a React Native `Pressable` takes the drag as a tap. With no such point, or a keyboard that will not go (a screen with no scroll view), the keyboard stays up and the step passes, as in Maestro and DeviceLab iOS. A flow that relied on `hideKeyboard` to submit needs `pressKey: Enter` instead.

**WDA: a flow that answers permission prompts itself keeps WDA from answering them first ([#248](https://github.com/devicelab-dev/maestro-runner/issues/248)).** With `acceptAlert`, `dismissAlert`, or a `tapOn` naming "Allow…", "Don't Allow…" or "Ask App Not…" among a flow's own or inline steps, `launchApp` no longer turns on WDA's automatic answer for that flow, so any other prompt in it waits for a step too. Steps in a `runFlow: file:` are not looked at.

### Added
- **`maestro-runner hierarchy` shows what Android toggles, sliders and panes announce (DeviceLab Android).** The tree and `--compact` now carry a node's `state` ("ON", "96%", from Android 11) and `pane` title ("Status bar", from Android 9), and a field's `error`. They are for reading only: no selector matches `state` or `pane`, as none does in Maestro.
- **`--pause-on-failure` stops a run at the step that fails its flow, with the device and the app left as they are.** Finding out why a step failed meant changing the flow and running it again from the start. Now the run waits at the failure and the terminal takes commands: `h [text]` prints the screen's elements (or those matching the text), `s` saves a screenshot under `<output>/paused/`, `x <step>` runs a step on the device in the flow's context (its variables, `output.*` and `copiedText`), `r` runs the failed step again, and Enter lets the failure stand and the run go on. A retry that passes replaces the failure and the flow carries on; one that fails pauses again. Steps run with `x` are probes: they are not added to the report or counted. It pauses only where a failure would fail the flow, not on an optional step; a failure inside a `runFlow`, `repeat` or `retry` pauses on that step, and `r` runs it again whole. On a local Android driver, `maestro-runner --device <id> hierarchy` also works from another terminal while paused. The flag (or `MAESTRO_PAUSE_ON_FAILURE`) is ignored with a warning when stdin is not a terminal, so CI never waits, and with `--parallel` or several devices. Without it nothing changes, and with it the report has the same shape. ([#246](https://github.com/devicelab-dev/maestro-runner/issues/246))
- **`inputText` with `retype: false` leaves a field that reads back short as it is (DeviceLab Android, UIAutomator2, Appium, WDA, DeviceLab iOS).** After typing, these drivers read the field back and, when it holds less than was typed (a dropped keystroke), clear it and type again. A field that cuts what it is given (a stake field that drops decimals, a length limit) reads back short too, and typing into it again changes what the app holds. With `retype: false` the step notes how many characters the field holds and moves on. The default is unchanged. On DeviceLab iOS, where the agent does the read-back, the field is then not read back at all, so there is no note. The browser driver never reads the field back, so the key changes nothing there. Maestro has no `retype` key, so a flow that uses it won't parse in Maestro. ([#247](https://github.com/devicelab-dev/maestro-runner/pull/247))
- **`--find-timeout <ms>` (`MAESTRO_FIND_TIMEOUT`) sets how long a step waits for its element when it gives no `timeout:` of its own, on every driver.** Unset, each driver keeps its default (17 s on most, as Maestro). Lower it, to 3000 say, and a wrong selector fails in 3 s instead of 17 s while you write a flow. A flow's `commandTimeout` still wins for that flow, and a flow without one gets the flag's value back instead of the previous flow's `commandTimeout`. `when:` conditions keep `--condition-timeout`, and `optional: true` steps keep their own 7 s budget on the drivers that have one.
- **Telemetry: an Appium run reports where its Appium server runs** (`appium_vendor`): a known cloud by name (`saucelabs`, `browserstack`, `lambdatest`, `perfecto`, `kobiton`, `headspin`, `testingbot`, `digitalai` or `aws` for Device Farm), `local` for `localhost` or any IP address, and `other` for any other server. Only the host is read, and it is never sent, nor are the rest of the URL, the port, credentials or capabilities. Other drivers send nothing new. The [telemetry page](https://open.devicelab.dev/maestro-runner/docs/telemetry) lists every field, and `MAESTRO_RUNNER_NO_TELEMETRY=1` or `DO_NOT_TRACK=1` turn it off.
- **`--wda-url http://host:port` (`MAESTRO_WDA_URL`) drives a WebDriverAgent that is already running for the `--device`** instead of building and starting one (`--driver wda`). The run waits up to 30 s for its `/status`, needs no `--team-id` since it signs nothing, and at the end ends only its own session, within 5 s, leaving the WebDriverAgent running. It takes exactly one `--device`, which must still be connected to this machine. A URL on that device's own WDA port on this machine is not read as "device in use". Without Xcode on the host, this is how a run reaches a physical iPhone whose WebDriverAgent another tool started (go-ios's `runwda` on the machine the phone is plugged into, for one).
- **`--reuse-wda` (`MAESTRO_REUSE_WDA`) leaves WebDriverAgent running between runs and reuses it (`--driver wda`, [#213](https://github.com/devicelab-dev/maestro-runner/issues/213)).** A run with the flag leaves its WebDriverAgent running when it ends, the first one included, and ends only its own session. The next run with the flag on the same device drives that WebDriverAgent with a new session instead of starting one, when it is still the xcodebuild a run started for that device, on the device's port, from the same build (a hash of the cached test bundle), and `/status` says ready; otherwise it is stopped and a new one started. Skipping the start-up cut a harness that runs one process per test case by 16–25%. Two runs never drive one WebDriverAgent: a second run with the flag on a device in use is refused. A run without the flag stops a WebDriverAgent left this way and starts its own, as before. On a simulator, a kept WebDriverAgent is stopped when the simulator shuts down. `--wda-url` takes precedence.
- **WDA: `MAESTRO_WDA_HOSTED_FRAMES=1` corrects the frames of a view another process draws over the app, off by default.** On iOS 27 XCUITest reports the elements of such a view (Apple Health's authorization sheet, for one) in the view's own coordinates, so they read as much as 48 points too high and every tap on them missed, by page source, by WDA rect and by XCUITest's own click. With the variable set, page-source frames are moved onto the screen where such a space starts, and every lookup reads the page source, so text and `id:` selectors, `scrollUntilVisible` and `copyTextFrom` all get the corrected frame (a page source per lookup, with no fallback to WDA's own queries); nothing inside a web view, whose content already reports screen coordinates, is moved. A scroll view scrolled by exactly its own offset can look the same, which is why it is off by default; `0` and `false` leave it off. `--driver devicelab` handles these sheets without the variable. This is the WDA counterpart of the DeviceLab iOS fix for [#191](https://github.com/devicelab-dev/maestro-runner/issues/191) in 1.1.29.
- **DeviceLab iOS answers system permission prompts the way WDA does.** With `permissions` resolving to allow (no `permissions:` at all, or `all: allow`), a SpringBoard permission prompt is answered by tapping a button whose label starts with "Allow" ("Allow", "Allow While Using App", "Allow Once", "Allow Full Access", and App Tracking Transparency's "Allow"); with `all: deny`, "Don't Allow" (either apostrophe) or "Ask App Not to Track". A mixed list answers nothing. The driver looks for a prompt before the steps of the first 3 s after `launchApp` (and for 3 s after each prompt it answers), when an element has been missing for a second (then at most once a second), and when `scrollUntilVisible` stops moving; a found element costs no extra call. Only SpringBoard's alerts are read, so the app's own alerts, and a screen the app shows before the system prompt, are left to the flow, as Maestro does. A prompt answered "OK" (Face ID on a device) or "Continue" (contacts, iOS 18 and later) is not accepted for you; use `acceptAlert` or `tapOn` there. A step aimed at the prompt itself is left to answer it: `acceptAlert`, `dismissAlert`, or a step whose `text`/`id` matches one of the prompt's buttons or its title (`tapOn: "Allow"`, `tapOn: "Ask App Not to Track"`, an `assertVisible` on the question), so flows written for Maestro that tap "Allow" themselves keep passing. `acceptAlert` and `dismissAlert` work as before, and `DEVICELAB_IOS_AUTO_ALERTS=0` (or `false`) turns the automatic answers off.
- **DeviceLab Android: `scrollUntilVisible` with `from:` scrolls inside that element, as on UIAutomator2.** The step failed with "not supported on this driver yet". The swipe now starts and ends inside the `from:` element's bounds, kept an eighth of its height off its top and bottom edges, so a carousel or nested list scrolls instead of the screen behind it. A `from:` element that isn't found fails the step with "Scroll container not found".
- **DeviceLab Android warns when a tap's point lies under another window.** A `tapOn`, `doubleTapOn` or `longPressOn` on an element found through the page source (a selector with `point:`, `index:`, a relative selector, a regex `id:`, and the like) goes to whatever window is on top at that point, so a keyboard, dialog or overlay there takes it instead of the element. The log now names that window (`tap on … the point is under keyboard window …`); the tap still goes out and the step is unchanged. Taps by text or `id:` already refuse a covered point or tap the part left showing. `MAESTRO_DISABLE_HIT_TEST=1` turns it off.
- **A `runScript` file's relative `require()` resolves against the script's own folder first**, then against the flow's folder as before, so a shared helper script can load `require("../lib/env.js")` the same way from flows at any depth. A path that resolves today from the flow's folder still does, unless a file with the same relative path sits next to the script. Inline scripts resolve from the flow's folder only, a module's own `require()` stays relative to that module, and an absolute path is read as given. The same relative path required from two folders now loads two modules instead of the first one from the cache ([#253](https://github.com/devicelab-dev/maestro-runner/issues/253)).
- **DeviceLab iOS: `setAirplaneMode` and `toggleAirplaneMode` work on a real iPhone.** They failed on every target with "airplane mode is not available on the iOS simulator", a real iPhone included. As on WDA, the driver opens Settings, reads the Airplane Mode switch and taps it when it is not in the state asked for (`toggleAirplaneMode` flips it); "already enabled/disabled" taps nothing. Unlike WDA, it reads the switch again after the tap and fails the step if the state did not change, and it brings the app that was in front back to the front without relaunching it, so a flow needs no `stopApp`/`launchApp` after the toggle. Settings must open on its main page, as with WDA. On a simulator, which has no airplane mode, both steps are skipped, as on WDA. Not yet tested on a physical iPhone. ([#252](https://github.com/devicelab-dev/maestro-runner/issues/252))
- **DeviceLab iOS on a simulator warns when the simulator cancelled a tap that XCTest reported as delivered.** XCTest plays every gesture through a new virtual touchscreen, and when the touch arrives before the simulator has registered that touchscreen, the app gets the touch cancelled instead of a tap while the step passes; the next step then fails on an unchanged screen, most often after the first tap of a session. The driver reads the simulator's `backboardd` log for the two lines that show it (`unknown senderID` and `digitizer did disappear` with an open contact, for the same sender) and logs a warning naming the sender. `DL_IOS_LOST_TOUCH=retry` also sends such a tap or long press once more, since the log shows the app never got it (a double tap or a swipe is not resent); `DL_IOS_LOST_TOUCH=off` turns the log reading off. The default only warns and adds no time to a step.
- **`MAESTRO_RUNNER_NO_UPDATE_CHECK=1` turns the update check off, and on CI the update notice is no longer printed.** An npm install's update notice now says `npm i -g maestro-runner@latest` instead of the install script's `curl` command.
- **`maestro-runner skills install` installs a skill for AI coding agents.** It writes `SKILL.md` to `~/.claude/skills/maestro-runner/`, telling Claude Code and other agents that read skills how to write Maestro flows, run them, inspect the screen with `hierarchy` and read the reports. `--dir` writes it elsewhere (`.claude/skills/maestro-runner` in a repository) and `--print` prints it. The file carries the binary's version: installing again replaces it only when the version differs, or with `--force`, and a `SKILL.md` that maestro-runner did not write is left alone unless `--force` is given.
- **Contributors: `make speedgate` catches a command type that got slower.** It reads the reports of repeated runs of one suite on one device and driver, takes each command type's median over its passed steps, and fails when one is more than 20% and 50 ms slower than the committed baseline (`benchmarks/speed-baseline.json`); `WRITE=1` writes the baseline. `report.json` is unchanged. See [DEVELOPER.md](DEVELOPER.md#speed-gate).
- **Contributors: `make hierparity DEVICE=<serial>` checks that the DeviceLab Android agent reads every labelled element `uiautomator dump` reads, in the same place.** Recall and precision over the screen in front, with what is missing listed; see DEVELOPER.md.
- **Library users: the DeviceLab Android agent reports windows, the app in front and the keyboard, and can wait for a launch, behind new opt-in calls (`pkg/maestro`).** For a host that drives the agent directly, such as an AI agent working step by step. `SnapshotWith` adds each window's type, layer, focus, title and package, the display size, the app in front and the keyboard's top edge; `GetForeground` reads the app in front, the lock screen and the screen state without a shell call; `LaunchAppWait` fails with `screen_locked`, or with `not_foreground` naming what is in front, instead of returning while a dialog or the lock screen covers the app; `WaitForSettleWith` and `TreeHashWith` cover all of the app's windows (popups, dialogs) and can ignore text changes such as a clock; `Observe` settles, reads the tree, the app in front and the keyboard, and optionally a screenshot, in one call. `Session.create` lists them in `capabilities`. Flows use none of them and run as before: on a Pixel 4a the TestHive suite passed with the same times on DeviceLab, UIAutomator2 and Appium. These packages make no API promise.

### Changed
- **DeviceLab iOS: only the run that started the agent can drive it.** The agent listened on every network interface with no check, so anyone on the same network could tap, type and take screenshots through it. It now listens on the loopback address only and answers only requests that carry the random token the run started it with; a later run re-attaches using the token saved with the agent's state (readable by the user only). A run checks which agent build is installed on the simulator instead of trusting its own record, and does not re-attach to an agent that answers without the token: an older build another maestro-runner install put on the simulator is replaced by this one. `DEVICELAB_IOS_AGENT_BIND=any` makes the agent on a real iPhone listen on every interface, should the USB forward fail to reach the loopback address.
- **DeviceLab Android: only the run that started the agent can drive it.** The agent listened on port 6791 on every network interface with no check, so another device on the same Wi-Fi, or another app on the phone, could tap, type and read the screen through it. It now listens on the phone's loopback address, where `adb forward` connects, and refuses a client that does not send the random token the run started it with (`am instrument -e token`, which only adb can start, so no app can read it). The health check and a restart mid-run use the new token. An older agent ignores the token and works as before; an agent started without one (by an older runner) accepts any local client. `DEVICELAB_ANDROID_AGENT_BIND=any` makes it listen on every interface again, for a setup that reaches the phone over its network instead of adb.
- Bundled WebDriverAgent updated from 16.12.8 to 16.17.5, now taken from `packages/webdriveragent` of `appium/appium-ios`, where WebDriverAgent moved at 16.16.0. Brings upstream fixes for a coordinate drag that could hang WDA on an infinite point, a deleted session that left the app it launched running, an app brought back from the background before SpringBoard settled, HTTP bytes dropped when the client closed the connection, and a faster accessibility-id lookup and page source. Nothing maestro-runner relies on changed behaviour; the first run after this update rebuilds the WDA runner once, as the build cache is keyed by the bundled version.

### Fixed
- **DeviceLab iOS: a run on a simulator ends about 2.5 s sooner and leaves no `log stream` behind.** The watch for lost touches reads the simulator's log through `simctl spawn … log stream`. Stopping it ended only `simctl`; the `log` process inside the simulator kept running and held the pipe, so every run waited 2 s for it and left one more `log` process on the simulator. It is now ended by name. The Reduce Motion and AutoFill settings are also read, written and put back side by side, about 0.7 s less per run. Suites that start the runner once per flow gain the most: about 3 s a flow.
- **WDA: of two elements with the same id side by side, a tap goes to the control ([#259](https://github.com/devicelab-dev/maestro-runner/issues/259)).** A search field and its magnifier icon can share an id; the icon came first in tree order and took the tap, so no field got focus and the next `inputText` failed. A field, button or other control is now taken over an image or label, as the DeviceLab iOS driver already did. A match that holds another is still skipped for the one inside it.
- **WDA: flows can see and tap system permission prompts ([#248](https://github.com/devicelab-dev/maestro-runner/issues/248)).** A prompt belongs to SpringBoard and WDA's page source holds only the app, so `visible:`, `assertVisible` and `extendedWaitUntil` never saw it and `tapOn: "Allow"` never found its button. When a text selector finds nothing in the app, these steps now also read an open system alert: its text and buttons for a visibility check, its buttons for a plain `tapOn`.
- **WDA: `acceptAlert`, `dismissAlert` and a tap on a prompt's button pass only once the prompt has closed.** A tap sent while a prompt was still animating in was answered 200 and did nothing, so `acceptAlert` passed with the prompt still up. The tap is now sent again, up to 4 times, and the step fails if the prompt stays open.
- **DeviceLab iOS: `inputText` with a newline or a tab is no longer typed a second time.** The agent reads the focused field back after typing and, when it looks short, deletes what arrived and types the text again. A field never shows a newline or a tab, so text such as `"query\n"` looked short whenever a field still had focus after return, and the retype pressed return again: a search ran twice or a form was submitted twice, and when return had moved focus on, the delete could reach the next field. That text is no longer read back, as on WDA. Other text is still read back and retyped once when keys went missing.
- **DeviceLab iOS: the content of a web view the app keeps hidden is no longer on screen to flows ([#211](https://github.com/devicelab-dev/maestro-runner/issues/211)).** WebKit keeps reporting a hidden web view's elements with on-screen frames, so a consent form an ad SDK preloads out of sight (Google's UMP form in a Flutter app) made `when: visible` true and `tapOn: "Continue"` hit the app's own button under it. Each web view in a capture is now asked whether it is visible, as WDA's `visible` does, and a hidden one is sent without its content: at most 6 requests of 0.3 s per capture, and an unanswered one keeps the content as before. On an iOS 27 simulator with a hidden web view holding "Continue", the app's own "Continue" is tapped; TestHive's login flows take as long as before. Reported by [@JohnAtTimeless](https://github.com/JohnAtTimeless).
- **DeviceLab iOS reads UI that another process draws into the app, such as the photo picker and the device-passcode sheet.** Such a sheet can reach a capture as one element with nothing inside, so nothing in it could be found or tapped. Where an element is drawn by another process, the capture now reads it from that process and adds its content: at most 4 such elements and 2 s per capture. `DL_AGENT_REMOTE_CONTENT=0` turns it off. On an iOS 27 simulator the photo picker, the share sheet and the Face ID sheet were already readable, so this was not seen to change a result there.
- **DeviceLab Android: an app behind a launch screen Android never removed is read again.** A launch can leave its starting window over the app (a React Native debug app on a Pixel 4a), and Android then lists only the status bar as a window, so the read that relative, `index:` and page-source lookups and `hierarchy` use had none of the app: 0 of 19 labelled elements on that screen, where `uiautomator dump` had all 19. The agent now also reads the window in front whenever the window list leaves it out (19 of 19).
- **DeviceLab Android: a text selector finds a field by its validation error, as Maestro does and UIAutomator2 already did.** A field's error (Android's `setError`, Compose `error()` semantics: "Invalid email") was not read by the agent, so `assertVisible: "Invalid email"` failed when the message lived only there. The agent now writes it as `error` in the hierarchy, and text selectors match it after text, description and hint; a field with no error never matches, even `.*`.
- **DeviceLab Android: percentage points, swipes and scrolls are worked out from the whole display (`wm size`), as Maestro's are (`getRealMetrics`).** They used the size the agent read from the window in front when the session started, which can leave out the system bars or be a smaller window, so `50%` could land higher than in Maestro. On a Pixel 4a both sizes are 1080×2340 today, so taps there land where they did; the size no longer depends on what was on screen when the run began.
- **WDA on a real iPhone: `launchApp` right after `clearState`'s reinstall waits for iOS to register the app.** The launch was sent before iOS knew the reinstalled app and failed with `FBSOpenApplicationErrorDomain Code=4` ("unknown to FrontBoard"). The launch, and a new session that launches the app, are now sent again every 500 ms for up to 10 s while they fail that way, with one log line when a retry was needed. A flow whose app is not installed when it starts now waits those 10 s before `launchApp` installs it. Contributed by [@luka-vladika-happening-xyz](https://github.com/luka-vladika-happening-xyz). ([#251](https://github.com/devicelab-dev/maestro-runner/issues/251), [#257](https://github.com/devicelab-dev/maestro-runner/pull/257))
- **After `setOrientation`, percentage points, coordinate taps and the on-screen check use the turned screen size (DeviceLab Android, UIAutomator2, Appium, [#256](https://github.com/devicelab-dev/maestro-runner/issues/256)).** The size read when the session started was kept, so in landscape `tapOn: point: "50%, 40%"` was worked out from the portrait size and landed elsewhere, DeviceLab refused a point right of the portrait width as off screen, and on Appium `assertVisible` found an element there "off screen". The size now follows the rotation the step leaves, and `setOrientation` on UIAutomator2 and Appium waits for the screen to turn before the next step. Reported by [@wanglinyu12345-lab](https://github.com/wanglinyu12345-lab).
- **iOS simulators in another language: system permission prompts are answered again (WDA, DeviceLab iOS).** The automatic answer matched English labels only ("Allow…", "Don't Allow", "Ask App Not to Track"), so on a simulator set to German the notification prompt's "Erlauben" / "Nicht erlauben" was left open and the flow failed behind it. The driver now reads iOS's own wording of those buttons from the simulator runtime's string tables (notifications, privacy access including App Tracking Transparency, and location), for each of the simulator's preferred languages, once per run and only when needed, and matches a localized button as a whole label with the same meaning as the English one it translates. A translation that would mean both allow and deny counts as neither. The rule is otherwise unchanged: only an allow-type (or, with `all: deny`, deny-type) button, never an "OK" or "Continue", and on DeviceLab iOS only SpringBoard's alerts. Real iPhones still match English labels only.
- **`engine: agent` scrolls go the right way again (DeviceLab Android).** The agent scrolled the opposite way to the direction asked, so `scrollUntilVisible` and `scroll` with `engine: agent` gave up after two scrolls with no progress (Settings on a Pixel 4a: 0/1, now 1/1 both ways). Fixed in May for #81, the fix was lost from the agent source. The default (adb) engine was not affected.
- **DeviceLab Android: a swipe inside a nested pager pages the inner pager, not the outer one.** The swipe moved 1 ms after touching down, and react-native-pager-view decides which pager owns a gesture one frame after the touch, so the outer pager took it. The swipe now rests 50 ms before it moves, about 50 ms more per swipe; how far a swipe scrolls is unchanged.
- **DeviceLab Android: an action on a screen that never stops animating waits 2 s for it to settle once, not before every step.** After a tap or swipe the next action waits up to 2 s for the screen to stop changing, and a screen where something keeps moving (an auto-scrolling carousel, a marquee) used all 2 s every time. Once a wait has run out, the next one on the same screen waits at most 500 ms; new text or a new screen gets the full 2 s again, as does a screen that has settled. The screen is told apart by its text and content descriptions, which such movement leaves alone; a ticking timer changes text, so it still gets the full 2 s. Waits after `openLink` and Enter are unchanged. `MAESTRO_DEVICELAB_STUCK_SETTLE_MS` sets the shorter wait; `2000` or more turns it off.
- **DeviceLab Android: a view removed while the screen is read no longer fails the read.** The agent read the hierarchy node by node, and a node whose view went away mid-read threw, failing the whole read; the step polled again or failed. That node is now left out, with what was under it, and the rest of the screen is returned.
- **UIAutomator2 and Appium on Android no longer tap an element with no area.** A 0x0 element (a collapsed view, or a Compose node not yet laid out) was tapped at the centre of its bounds, which is its corner, so the tap landed on whatever was drawn there and the step passed. Such an element is now passed over and the lookup keeps polling: one laid out within the timeout is tapped at its centre, and one that never gets a size fails with "element has no area". Maestro never finds such an element, and the page-source lookups of both drivers and DeviceLab Android already passed it over. Covers `tapOn`, `doubleTapOn` and `longPressOn`, and on UIAutomator2 also a `dragAndDrop` endpoint given by selector.
- **WDA: `hideKeyboard` does nothing when no keyboard is on screen.** It pressed return regardless, and a focused field with no keyboard showing (a simulator with the hardware keyboard connected) took it as submit, so the form was sent. Maestro's `hideKeyboard` does nothing then, and DeviceLab iOS already did not.
- **WDA: `eraseText` with a count on an empty field no longer types part of its placeholder into it.** WDA reads an empty text field's placeholder as its text, and erasing fewer characters than that clears the field and types back what should remain: `eraseText: 5` on an empty "Email address" field left "Email a" in it. A text that is the field's placeholder now counts as empty, and the field is cleared.
- **DeviceLab iOS: `dismissAlert` never taps an "Allow" button, and `acceptAlert` and `dismissAlert` pick by iOS's layout when no label is known.** With no known decline label, `dismissAlert` tapped the first button and `acceptAlert` the last, which on a stacked alert of three or more buttons is the wrong end: a location prompt in another language was answered "Allow Once" by `dismissAlert`. The driver now reads the alert and names the button: a known label first ("Allow…", "OK", "Continue", "Open", "Yes" to accept; "Don't Allow", "Ask App Not to Track", "Cancel", "Not Now", "Close", "No", "Dismiss" to dismiss); else the left button of two for a dismiss and the right for an accept, and the bottom of a stack for a dismiss and the top for an accept; else the one button that does not read as the other answer. An alert where no button can be named fails the step and taps nothing, instead of the step passing as "no alert" after its timeout; a one-button alert is answered with its button, as before.
- **WDA: `acceptAlert` and `dismissAlert` tap the alert's accept or decline button whatever `permissions` resolve to.** The button selectors were set only for the matching auto-answer (`all: allow` or `all: deny`), and the dismiss one never matched because of the apostrophe in "Don't Allow". Without a match WDA picks by position, the first button for a dismiss, so on a stacked alert (`Delete`, `Archive`, `Cancel`, or a prompt in another language) `dismissAlert` tapped the top action. Accept now names "Allow…", "OK", "Continue", "Open" and "Yes"; dismiss names "Don't Allow" (either apostrophe), "Ask App Not to Track", "Cancel", "Not Now", "Close", "No" and "Dismiss". An alert with none of them still falls back to WDA's positional pick.
- **DeviceLab iOS: `launchApp` with `stopApp: false` brings a running app to the front instead of restarting it, as Maestro does.** The simulator launch always passed `--terminate-running-process`, and on a real iPhone XCTest's launch restarts the app, so the app started fresh and a flow checking what survives a relaunch tested nothing. A running app now comes to the front as it was (its launch arguments do not apply, as in Maestro); an app that is not running is launched as before. The old DeviceLab iOS driver (`--driver devicelab-legacy`) had the same gap on simulators and is fixed too.
- **iOS 27: `hideKeyboard` is no longer left with nowhere to start its drag by the floating bar container (WDA, DeviceLab iOS).** iOS 27 reports the container as a screen-sized toolbar, and every point under it counted as a control.
- **iOS: a tap no longer presses a key when the software keyboard covers its target (WDA, DeviceLab, DeviceLab legacy).** XCUITest reports an element under the keyboard as on screen, so a `tapOn` on a button below a focused field touched the key above it and the step passed; Maestro does the same. After a step that types, or a tap on a text field, a tap first checks whether the keyboard covers the point it aims at. If it does, the driver hides the keyboard as `hideKeyboard` does and finds the element again; when the keyboard will not go it taps the part of the element above the keyboard, and when none of it shows the step fails with "… is under the keyboard" instead of pressing a key. A key, or the keyboard's own return button, is tapped where it is. This covers `tapOn`, `doubleTapOn` and `longPressOn` aimed at an element's centre; a `point:` inside the element is left as given. A tap before anything has been typed asks nothing extra, so a keyboard the app raises by itself (a field focused on screen entry) is not caught until the flow types.
- **`maestro-runner wda update` finds WebDriverAgent releases again.** WebDriverAgent moved to the `appium/appium-ios` repository at 16.16.0, and the old `appium/WebDriverAgent` repository stopped at 16.15.3, so `wda update` and `wda update --check` reported 16.15.3 as the latest version and `wda update 16.16.0` or later failed with HTTP 404. The latest version is now the highest `appium-webdriveragent@X.Y.Z` tag of `appium/appium-ios` (the old repository's latest release if that lookup fails), and a version from 16.16.0 is downloaded from `appium/appium-ios`, installing only its `packages/webdriveragent` folder; earlier versions still come from `appium/WebDriverAgent`. The installed WebDriverAgent is now replaced only after the download has been extracted and holds `WebDriverAgent.xcodeproj`, so a failed update leaves it in place.
- **`assertScreenshot` against a baseline of another size now says why it failed.** A whole-screen baseline recorded on another device, simulator or display scale failed with only `screenshot size mismatch: expected WxH, actual WxH`; the error now names that cause and the fix (re-record on this device with `--update-screenshots`, or keep one baseline per device). The comparison is unchanged: a size mismatch still fails, as in Maestro.
- **WDA: when `launchApp` with `stopApp: false` brings a backgrounded app back, the next tap reaches the app.** Right after the switch back the app can already be idle while SpringBoard is still moving it to the front, and a tap sent then was reported as done but never arrived; an `assertVisible` in between passed on the app's tree and skipped the settle before the tap. When the app was in the background, `launchApp` now waits for the screen to stop changing, up to 2 s. An app that was not running, or already in front, waits for nothing, and a `launchApp` that stops the app first (the default) is unchanged.
- **Old DeviceLab iOS driver (`--driver devicelab-legacy`): bringing a backgrounded app back waits, up to 2 s, for SpringBoard to go idle before the next step,** for the same lost tap. Activating an app that was not in the background waits for nothing.
- **`runScript` honours `when:`, as Maestro's does.** The condition was parsed and ignored, so a script guarded by `when: true: ${MAESTRO_CI == 'true'}` ran on every run. An unmet condition now skips the script (`Skipped (when condition not met)`), at the top level and inside `runFlow`, `repeat` and `retry`, and a skipped script leaves the interaction clock alone, as a skipped `runFlow` does. ([#238](https://github.com/devicelab-dev/maestro-runner/pull/238))
- **Appium on iOS: `selected: true` matches a selected tab or segment.** XCUITest's page source has no `selected` attribute for them; it says so in `traits="Selected, Button"`, which is now read, so a check on a tab bar no longer waits out its timeout. ([#245](https://github.com/devicelab-dev/maestro-runner/pull/245))
- **Relative selectors honour `focused`, `enabled`, `selected` and `checked` when they have no text or id (DeviceLab Android, UIAutomator2, Appium, WDA).** `childOf: {id: field}, focused: true` dropped the state and took the deepest element inside the anchor, so on a Compose text field (the test tag on a wrapper, the focused `EditText` inside) `copyTextFrom` copied an empty child view instead of the typed text. The state now narrows the candidates as text and id do, as in Maestro. ([#240](https://github.com/devicelab-dev/maestro-runner/pull/240))
- **`copyTextFrom` no longer writes the device clipboard on Android (DeviceLab Android, UIAutomator2).** Writing it could put the system's clipboard UI over the app, and the next `tapOn` landed on that instead. The copied text is kept by the runner for `${maestro.copiedText}` and `pasteText`, as Maestro keeps it and as the Appium and iOS drivers already did. `setClipboard` still writes the device clipboard. ([#239](https://github.com/devicelab-dev/maestro-runner/pull/239))
- **WDA: `selected:` matches a selected tab or segment when the element is found through the page source.** WDA's page source marks selection only in `traits="Selected, …"`, which was not read, so there every element counted as unselected: `selected: true` never matched and `selected: false` also matched the selected tab. This hit lookups that read the page source: relative selectors (`below:`, `childOf:` and the like), `index:` above 0, `width:`/`height:`, `checked:`, `id:` with `text:`, regex text in a tap, `MAESTRO_WDA_HOSTED_FRAMES=1`, and the fallback when WDA's own query found nothing. The same fix for Appium on iOS shipped in [#245](https://github.com/devicelab-dev/maestro-runner/pull/245).
- **WDA and the old DeviceLab iOS driver start on simulators again with Xcode before 26 (Xcode 16 and older).** Since 1.1.16 the simulator `-destination` carried `arch=`, which xcodebuild before Xcode 26 rejects, so every simulator run on such a host failed to start; build images that pin 1.1.15 for Xcode 16, as Expo EAS does, can use current releases. The `arch=` pin is now added only on Xcode 26 and later, whose resolver lists a simulator under both arm64 and x86_64, and when the Xcode version cannot be read.
- **A `launchApp` inside `retry`, `repeat` or a `runFlow` `else` branch now sets up the iOS session's permission alerts.** Before the session starts, the runner looks for the flow's first `launchApp`, and it looked only inside `runFlow`, so a flow whose only `launchApp` sat in a `retry` got no alert handling. A flow file named inside a subflow file is also found next to that file, as it is when the flow runs. On WDA this turns on the session's alert monitor for those flows, as a top-level `launchApp` does.
- **WDA no longer taps the app's own alerts.** With `permissions` resolving to allow (the default `all: allow` included), WDA's alert monitor answered the first alert of any app, the app under test too: it tapped the "OK" of an in-app alert such as "Invalid Credentials" about 2 s after it appeared, so a flow asserting that alert and then tapping "OK" failed about half the time. It also tapped an alert's last button when no button matched. The monitor now taps only a button whose label starts with "Allow" (or, for `all: deny`, "Don't Allow…" and "Ask App Not to Track"), and leaves every other alert to the flow, as Maestro does. A permission prompt answered "OK" (Face ID on a device) or "Continue" (contacts, iOS 18 and later) is no longer accepted for you; use `acceptAlert` or `tapOn` there.
- **WDA: a long press with no duration holds 3 s, as Maestro's does on iOS** (`longPressOn`, and `tapOn` or `tapOnPoint` with `longPress`). It held 1 s.
- **WDA: `copyTextFrom` no longer copies an empty string when reading the text fails.** It reads the text again, then takes it from the page source when an element there has the bounds WDA reported, and fails the step otherwise. A page-source match copies the value, else the placeholder, else the label, as Maestro does; it copied only the label. That text is also what `report.json` and the HTML report show for an element found through the page source, so a text field there now shows its value instead of its label.
- **`--wait-for-idle-timeout 0` turns off the wait for the screen to settle before an action, on WDA and DeviceLab iOS ([#212](https://github.com/devicelab-dev/maestro-runner/issues/212)).** Since 1.1.28 an action after a tap, swipe or typing waits until the screen stops changing, up to 3 s, as Maestro's iOS driver does. On a screen that never stops animating (a looping Rive or Lottie view) every action paid the full 3 s, and `0`, documented as "disabled", only turned off XCTest's own idle wait. Any other value keeps the settle, as before.
- **DeviceLab iOS puts the simulator's Reduce Motion and password AutoFill settings back when the run ends ([#214](https://github.com/devicelab-dev/maestro-runner/issues/214)).** The driver turns Reduce Motion on and AutoFill off for the run, and left them that way. A setting that was already at the run's value is not touched. `DEVICELAB_IOS_SIM_PREFS=0` still skips both.
- **The warning for retyped text no longer prints the text.** When characters went missing while typing, the warning showed the field's value and the typed text, which could be a password. It now gives character counts.
- **A secret typed with `inputText` shows as `***` in step names, step messages and errors.** When the text typed holds the value of a variable named like a secret (a word of the name is `password`, `passwd`, `pass`, `secret`, `token`, `apikey`, `key`, `pin`, `otp` or `credential`, any case, so `API_KEY`, `userPassword` and `PIN` count and `MONKEY` does not), that value is replaced with `***`. A step name filled in a password set in the flow's `env:`, and a failed `inputText` could carry the typed text in its error, into `report.json`, the HTML, JUnit and Allure reports, the console and `maestro-runner.log`. The same applies to `pasteText` and `setClipboard`, and to steps inside `runFlow`, `repeat` and `retry`. The text typed is unchanged, values shorter than 3 characters are not masked, and other text in reports is unchanged. Variables from `-e`, `--env-file` and the shell already stayed `${NAME}` in step names.
- **`scrollUntilVisible` scrolls in a row that runs past its scroll container's edge (DeviceLab Android, UIAutomator2, Appium on Android).** The hierarchy doesn't always clip a child to its scroll container: a bottom sheet's last row was reported running past the sheet's list, under the gesture bar. Measured against the screen it was fully visible, so the scroll stopped and the tap hit the gesture bar. A match past its container's leading edge now keeps the scroll going; one the list can't move is accepted after a single scroll, as with [#164](https://github.com/devicelab-dev/maestro-runner/issues/164).
- **`launchApp: clearState` no longer loses its launch to Android's own cleanup (DeviceLab Android, UIAutomator2).** Clearing an app removes its task, and removing a task kills every process the app has. When the app's screens were still showing, that kill came about a second later (`Destroy timeout of remove-task` in logcat); when another app's activity, such as the permission dialog, sat in its task, it came after the clear had returned. Either way a launch right after the clear could be killed, and the flow waited on a blank screen. The app is now stopped, and its screens waited out, before it is cleared, and its task waited out after, by `launchApp: clearState` and by `clearState`. This adds a few `dumpsys` calls to each clear, usually a few hundred milliseconds; an app that won't let go of its screens or task costs up to 5 s and a warning. Appium isn't covered: it clears through `mobile: clearApp`, without a shell.
- **WDA: `clearState` on a real iPhone falls back to go-ios when devicectl is unavailable or fails.** It uninstalled and reinstalled the app with `xcrun devicectl` alone, so it failed wherever devicectl was missing or refused. `clearState` and the first install now share one installer: devicectl first, then go-ios over usbmuxd. `MAESTRO_RUNNER_IOS_INSTALLER` applies to both, every install and uninstall has a time limit, and `clearState` logs which tool it used. A go-ios install that times out now closes its connection instead of leaving it open.
- **A character XML forbids in an app's text no longer breaks every lookup on the screen (UIAutomator2, Appium).** One U+0000 or control character in any label made the page source unparseable, so every selector on that screen failed. Such characters now read as U+FFFD, which no selector text matches by accident.
- **The update notice appears only when the latest release is newer than the one running.** It announced any latest version that differed from the running one, so a build newer than the latest release, a source build such as `v1.1.29-22-gf72df97` among them, was told to "update" to an older one. A build made after a release tag now counts as newer than that release.
- **WDA: a failed session no longer holds xcodebuild for ten minutes collecting diagnostics.** On Xcode 26 and later, xcodebuild could run `simctl diagnose` after a failure; WDA now starts with `-collect-test-diagnostics never` on Xcode 15 and later, as DeviceLab iOS does.
- **The Appium server URL is shown without its credentials.** The console and `maestro-runner.log` printed `--appium-url` as given, so a Sauce Labs URL showed the account's access key; they now show it without the user, password and query. The `--appium-session-file` keeps the full URL, since tools attach to the session with it.
- **A simulator the runner boots opens in DeviceHub on Xcode 27.** Xcode 27 has no Simulator.app, so `open -a Simulator` opened nothing. Where the selected Xcode has no Simulator.app, the runner opens DeviceHub (`com.apple.dt.Devices`); older Xcode still opens Simulator. The run continues if neither opens.
- **Sending the usage event takes less of the end of each run.** It took about 0.45 s, most of it opening the connection; `test` now opens it in the background when the run starts, and the event, unchanged, is sent over it at the end. A connection the server has closed in between is replaced. Nothing is opened when telemetry is off, and behind a proxy the send works as before. A harness that starts one process per flow paid this per flow.
- **DeviceLab Android: a window that shows nothing no longer refuses a tap as "covered by system window", and a refusal names the window.** A tap was refused while any window layered above the app covered its point; on RNTester one refused taps for 17 s while the screen showed no window at all. The agent now ignores a window above the app whose bounds are empty, that is on another display, or that has no visible content (no readable root, a root not visible to the user, or a root with empty bounds), and a window with content covers only as far as that content. The keyboard still counts over its whole window. The refusal in the log now gives the window's type, title, package, bounds and layer, and the agent logs a window it ignored at the tap point with the reason.
- **WDA: `inputText` into the focused field reads the field back and retypes dropped characters**, as `inputText` with a selector already did. Tapping a field and then typing is how most flows type, and a dropped character went unnoticed. The check is skipped when the text has a newline or a tab, when focus has moved to another field (code boxes, split date or card fields), and when the field gained a character that was not typed, as a mask or a formatter adds one; a field is retyped only when it holds what was typed with characters missing.
- **DeviceLab iOS: the fast `clearState` (`DEVICELAB_IOS_FAST_CLEARSTATE=1`) clears the app's `UserDefaults` on a simulator.** It emptied the app's data container, plist included, but the simulator's preferences daemon (`cfprefsd`) kept the app's preferences in memory and served them to the next launch, so a flow that relied on the clear still saw its saved settings. The clear now restarts that daemon, after stopping the app and before emptying the container, so nothing it still held is written back; it costs one `simctl spawn` call. The daemon serves the whole simulator, so a preference another app had not yet written to disk is lost. A clear that cannot restart it now fails instead of leaving the values in place. The same applies to `--driver devicelab-legacy`. The default `clearState`, which reinstalls the app, and real devices are unchanged.
- **`--driver devicelab-legacy` on iOS: a screen with a wide slider no longer wedges the runner.** A slider at least 160 pt wide (and 1.75× its height) counted as a collapsed tab bar, so every snapshot of that screen read each element of the app one attribute at a time on XCTest's main thread, which cannot be interrupted; on a crowded screen that could hold the runner long enough for it to be restarted as wedged (found and fixed in agent-device, whose runner ours derives from). Sliders no longer count, and a real collapsed tab bar or segmented control is read in one query, started only while the snapshot's 8 s budget still covers what reading the screen took; otherwise the snapshot is returned without those tabs and marked truncated.

### Contributors

[@luka-vladika-happening-xyz](https://github.com/luka-vladika-happening-xyz)
1. `runScript` honours `when:` ([#238](https://github.com/devicelab-dev/maestro-runner/pull/238))
2. `copyTextFrom` keeps the text and leaves the device clipboard alone ([#239](https://github.com/devicelab-dev/maestro-runner/pull/239))
3. Relative selectors honour `focused`, `enabled`, `selected` and `checked` without text or id ([#240](https://github.com/devicelab-dev/maestro-runner/pull/240))
4. `childOf`, `below` and the other relative selectors keep their anchor's index ([#241](https://github.com/devicelab-dev/maestro-runner/pull/241))
5. Appium `launchApp` passes arguments and environment on iOS; `clearState` on a real iPhone reinstalls `--app-file` ([#244](https://github.com/devicelab-dev/maestro-runner/pull/244))
6. Appium on iOS: `selected: true` matches a selected tab or segment ([#245](https://github.com/devicelab-dev/maestro-runner/pull/245))
7. `inputText` `retype: false` ([#247](https://github.com/devicelab-dev/maestro-runner/pull/247))
8. A `${…}` whose JavaScript throws fails its step ([#250](https://github.com/devicelab-dev/maestro-runner/pull/250))
9. WDA `launchApp` right after a reinstall waits for iOS to register the app ([#251](https://github.com/devicelab-dev/maestro-runner/issues/251), [#257](https://github.com/devicelab-dev/maestro-runner/pull/257))
10. Asked for pausing a flow at its failing step ([#246](https://github.com/devicelab-dev/maestro-runner/issues/246))

[@bulatgaleev](https://github.com/bulatgaleev)
1. The pre-session scan finds a `launchApp` in `retry` and `repeat` ([#216](https://github.com/devicelab-dev/maestro-runner/pull/216))
2. WDA `clearState` on a real device without Xcode ([#217](https://github.com/devicelab-dev/maestro-runner/pull/217))
3. WDA long press holds 3 s ([#218](https://github.com/devicelab-dev/maestro-runner/pull/218))
4. WDA reads the focused field back after typing ([#219](https://github.com/devicelab-dev/maestro-runner/pull/219))
5. WDA `copyTextFrom` never copies an empty string for a failed read ([#220](https://github.com/devicelab-dev/maestro-runner/pull/220))
6. Hosted-frame correction (`MAESTRO_WDA_HOSTED_FRAMES`) ([#223](https://github.com/devicelab-dev/maestro-runner/pull/223), [#232](https://github.com/devicelab-dev/maestro-runner/pull/232))
7. `--wda-url` for a WebDriverAgent already running ([#224](https://github.com/devicelab-dev/maestro-runner/pull/224), [#229](https://github.com/devicelab-dev/maestro-runner/pull/229), [#233](https://github.com/devicelab-dev/maestro-runner/pull/233))
8. CI on Linux and cancellation tests ([#215](https://github.com/devicelab-dev/maestro-runner/pull/215), [#222](https://github.com/devicelab-dev/maestro-runner/pull/222))

[@tSquaredd](https://github.com/tSquaredd)
1. `launchApp: clearState` no longer loses its launch to Android's cleanup ([#225](https://github.com/devicelab-dev/maestro-runner/pull/225))
2. `scrollUntilVisible` scrolls in a row that runs past its container ([#227](https://github.com/devicelab-dev/maestro-runner/pull/227))

[@Nezz](https://github.com/Nezz)
1. Reported WDA slow since 1.1.28 ([#212](https://github.com/devicelab-dev/maestro-runner/issues/212)), asked for WDA reuse ([#213](https://github.com/devicelab-dev/maestro-runner/issues/213)), reported simulator settings left changed ([#214](https://github.com/devicelab-dev/maestro-runner/issues/214)) and permission prompts WDA could not see ([#248](https://github.com/devicelab-dev/maestro-runner/issues/248))

[@georgetarazi-swipejobs](https://github.com/georgetarazi-swipejobs)
1. Asked for airplane mode on DeviceLab iOS ([#252](https://github.com/devicelab-dev/maestro-runner/issues/252)) and script-relative `require()` ([#253](https://github.com/devicelab-dev/maestro-runner/issues/253)), reported `hideKeyboard` leaving the keyboard up ([#259](https://github.com/devicelab-dev/maestro-runner/issues/259))

[@JohnAtTimeless](https://github.com/JohnAtTimeless)
1. Reported hidden web view content on DeviceLab iOS ([#211](https://github.com/devicelab-dev/maestro-runner/issues/211))

[@debugholic](https://github.com/debugholic)
1. Reported `index:` picking a different element than Maestro ([#254](https://github.com/devicelab-dev/maestro-runner/issues/254))

[@wanglinyu12345-lab](https://github.com/wanglinyu12345-lab)
1. Reported the screen size not following a rotation on Android ([#256](https://github.com/devicelab-dev/maestro-runner/issues/256))

[@losey-kim](https://github.com/losey-kim)
1. Reported DeviceLab Android `tapOn` ignoring `index:` ([#260](https://github.com/devicelab-dev/maestro-runner/issues/260))

[@laiskajoonas](https://github.com/laiskajoonas)
1. Reported a clipped sliver counted as visible by `scrollUntilVisible` ([#164](https://github.com/devicelab-dev/maestro-runner/issues/164))

## [1.1.29] - 2026-10-15

This release adds **`--retries`**, which runs flaky flows again in the same run and marks them as flaky in JUnit and HTML. It also runs **Maestro's `test` command line unchanged**, so CI scripts written for Maestro work as they are. Most of the rest closes gaps with Maestro found by running real suites side by side (DuckDuckGo, RNTester, React Navigation, Expo, pager-view, react-native-enriched). Contributors sent a large share of it, as 17 pull requests and a stack of precise bug reports, credited at the end. The DeviceLab Android agent taps faster and recovers from a dropped connection, and the DeviceLab iOS agent reads screens deeper than 62 levels. `test` now sends one anonymous usage event per run; what it holds and how to turn it off are below and on the [telemetry page](https://open.devicelab.dev/maestro-runner/docs/telemetry).

### ⚠️ Behaviour changes

**`inputText` types at the cursor into a field that already holds text, as Maestro does (DeviceLab Android).** It used to replace the field's whole value, so a rich-text editor typed "1", Enter, "2" kept only "2". An empty field is still set in one call. To replace a field's text, use `eraseText` first, as with Maestro ([#189](https://github.com/devicelab-dev/maestro-runner/issues/189)).

**`runScript` runs every script as written.** `${...}` in a script is a JavaScript template literal, as in Maestro, and flow variables reach the script as plain names. The runner used to expand `${...}` as flow variables first, so Expo's `${SERVER_URL}/process` became `/process`.

**An undefined `${name}` expands to `undefined`, and `null` to `null`, as in Maestro.** Both used to expand to an empty string.

**`travel` reads `speed` in metres per second (default 4), as Maestro does, and walks each leg in 50 steps.** It read km/h and paused `3600/speed` whole seconds at each point whatever the distance: 72 s a point by default, and none at all above 3600. Leg length is computed as Maestro computes it, so flows keep the timing they were tuned for.

**DeviceLab Android `hideKeyboard` presses Back when ESC does not close the keyboard.** Samsung's keyboard and the AOSP keyboard ignore ESC, so the step passed with the keyboard still open. One Back is sent only while the keyboard is confirmed up, which the keyboard consumes; with no keyboard up nothing is sent, so the step still cannot navigate away ([#42](https://github.com/devicelab-dev/maestro-runner/issues/42)). This is what the UIAutomator2 driver does. It is still not Maestro's unconditional Back: a flow that relied on `hideKeyboard` to leave a screen should use `back`.

**`test` sends one anonymous usage event at the end of each run.** Counts and versions only: runner version, platform, driver, device kind, flow and step counts, failure kinds and duration. No machine or user id, no flow or file names, selectors, app ids, URLs, environment values or error messages, and nothing is written on your machine; projects are told apart by a one-way hash of the list of flow files run. A local run prints a one-line notice. Turn it off with `MAESTRO_RUNNER_NO_TELEMETRY=1` or `DO_NOT_TRACK=1`; `MAESTRO_RUNNER_TELEMETRY_DEBUG=1` prints the event instead of sending it. The update check is separate and unchanged.

### Added
- **`--retries N` runs failing flows again in the same run**, round by round, up to N more times, with the driver and the on-device agent kept up between rounds; works with `--parallel`. Each earlier attempt is kept as `flows/<id>.attempt-<n>.json` with its assets; `report.json` fills `attempts` and `attemptHistory`; the console says "passed on attempt 2" or "failed all 3 attempts". JUnit gets an `attempts` property and Surefire's `<flakyFailure>` / `<rerunFailure>`, which CI report viewers show as flaky, and the HTML report badges the flow.
- **Maestro's `test` command line runs unchanged.** Options may follow the flow paths, and global options may follow `test`. `--format junit|html` writes that report to `--output <file>` (default `report.xml` / `report.html`), with the full reports in `--test-output-dir` or `--debug-output`; without `--format`, `--output` is the reports directory as before. `--flatten-debug-output`, `--shard-split` / `--shards` / `-s`, `--screen-size` and `--apple-team-id` map to ours; `--reinstall-driver`, `--no-reinstall-driver`, `--headless`, `--analyze`, `--api-key`, `--api-url`, `--test-suite-name`, `--host`, `--port` and `--driver-host-port` are accepted and ignored; `--shard-all` is refused with a pointer to `--parallel`.
- **`hierarchy` works while a test runs on the device, and prints Maestro's format.** An Android test run answers hierarchy and screenshot requests for its device through the driver it already has, so tools that call `maestro hierarchy` mid-flow (Expo's image comparison) work. `--format maestro` prints Maestro's TreeNode JSON; it is the default when the binary runs as `maestro`, and `--format tree` keeps the normalized output.
- **`console.log` output is kept on the step that printed it.** Each step's report entry carries the lines its `runScript` / `evalScript` printed (a new optional `logs` field), shown in the HTML report's step details ([#192](https://github.com/devicelab-dev/maestro-runner/issues/192)).
- **Step names show the values defined in the flow, never secrets.** `${NAME}` in a step name is filled in when the value comes from the flow files (`env:`, a `runFlow` / `retry` / `repeat` `env:`, `defineVariables`, a command's output). A value from outside the flow (`-e`, `--env-file`, workspace config, the shell), or one that carries such a value, stays `${NAME}`.
- **`travel` on every driver that can set the location**, including the iOS drivers, which had none.
- **DeviceLab Android honours `--typing-frequency` and `typingFrequency:`**: a pause of 1000/frequency ms after each character typed as key events. They were ignored.
- **DeviceLab Android: the hierarchy marks `password` and `editable` fields and gives a slider's or progress bar's `range-min`, `range-max` and `range-current`**, in the hierarchy each run saves and in the `hierarchy` command.
- **The run log names the DeviceLab Android agent build**, the commit it was built from, and warns when it was built from uncommitted source.
- **DeviceLab iOS finds elements on screens deeper than 62 levels.** A capture that reaches the depth limit re-reads each cut-off branch from where it was cut and joins the pieces, so deep React Native screens no longer lose everything below level 62. At most 12 extra requests and 4 s per capture; a screen that ends above the limit costs nothing extra. `DL_AGENT_DEEP_TREE=0` turns it off. WDA and Appium still stop at 62.
- **DeviceLab iOS saves stall diagnostics before restarting a stuck agent**: a 2 s stack sample of the agent and of each app on the simulator, the process list and a screenshot, in `<report dir>/diagnostics/stall-<n>-<time>/` (at most 3 per run).

### Changed
- **DeviceLab Android taps are faster.** The agent keeps the element it found and watches only its bounds to settle, instead of finding it again and waiting for four identical whole-tree hashes: on a 2-core emulator, tap median 361 → 287 ms and p90 1268 → 695 ms.
- **DeviceLab Android typing waits once per character, not once per key event.** Each character still reaches the app before the next one starts, so OTP boxes and input masks see the keys one by one; 36 characters take 1.9 s instead of 2.3 s.
- **The Android agent exits after 10 minutes with no client.** A run killed outright (SIGKILL, a cancelled CI job) left it holding UiAutomation, the device's single accessibility automation session, and `uiautomator dump`, Appium and Maestro then failed on that device until someone stopped it by hand.
- **DeviceLab iOS keeps an agent started by `xcodebuild` for the next run**, as it already kept one started by `simctl launch`; a watcher stops it once its simulator shuts down. A harness running one process per flow on GitHub's macOS runners restarted the agent for every flow, about 14 s each. Why `simctl launch` failed is printed to the console.
- **iOS snapshot depth defaults to 62.** Above 62, XCTest returns no elements at all for a screen nested deeper than 62 levels, so such a screen came back empty on DeviceLab, WDA and Appium; `DL_AGENT_SNAPSHOT_MAX_DEPTH` or `MAESTRO_WDA_SNAPSHOT_MAX_DEPTH` override it ([#171](https://github.com/devicelab-dev/maestro-runner/issues/171)).

### Fixed
- **`inputText` with empty text types nothing and passes, as in Maestro (DeviceLab Android, UIAutomator2, WDA).** It failed with "No text to input", so a flow that types a multi-line value line by line failed on its first blank line. DeviceLab iOS already passed.
- **DeviceLab Android: the step after a swipe or scroll that acts on the screen waits for it to settle, as Maestro does after every swipe.** Checks in between do not clear the wait. A swipe, an `assertVisible`, then a swipe on a nested pager went to the outer pager while it was still sliding.
- **DeviceLab Android: a tap the agent never answered is not sent again.** A tap that timed out, or that a dropped connection cut off, may already have happened; the tap loop polled again and could tap twice. The step now fails at once and says the tap is not repeated.
- **DeviceLab Android: a text or id tap on an element partly under the keyboard taps the part that shows.** It failed with "keyboard is covering it" whenever the element's centre was under the keyboard, however much of it showed. The agent taps the clear point nearest the centre, under any window above the app (keyboard, system dialog, overlay), and the step fails only when less than 25 px of the element shows. Double taps, long presses, relative selectors and `point:` keep the centre check.
- **DeviceLab Android: `hideKeyboard` presses Back only for the focused app's keyboard.** Right after an app switch, the previous app's keyboard can still read as shown; Back then went to the newly launched app and closed it ([#42](https://github.com/devicelab-dev/maestro-runner/issues/42)).
- **WebViews: the one on screen is driven, not the first one.** With several WebViews (a tab or back-stack screen kept alive beside the visible one), a hidden first page turned CDP off, and `css:` selectors failed.
- **DeviceLab iOS: React Native password fields are typed once.** React Native reports a password field's value as bullets, which never show the typed text, so the agent deleted what it typed, typed it again and reported it as not confirmed. Bullets now count as a hidden value, as for a native secure field.
- **DeviceLab Android: `eraseText` clears React inputs in a WebView.** It set the field's value past React's value tracker, so a controlled input kept its old value and showed it again on the next render.
- **A write to a WebView's or mobile browser's DevTools socket gives up after 10 s**, instead of holding the step forever when the device side stops reading.
- **Web: waiting for a page's load event after `launchApp`, `openLink` or `openBrowser` gives up after 30 s.** A page with a resource that never finished held the step with no end.
- **A step inside a `runFlow` that times out says what it waited for.** It printed only Go's "context deadline exceeded", in the console and the report; it now gives the same message as a top-level step, such as "Element 'Pay' not visible within 1m0s (cause: timed out)".
- **The screenshot and hierarchy saved for a failed step wait at most 10 s each.** With a hung agent each one waited out the driver's own timeouts, up to about 90 s per failing step.
- **`checked:` selectors work on DeviceLab Android.** The agent reported no checked state, so `checked: true` never matched a switch that was on and `checked: false` always did ([#205](https://github.com/devicelab-dev/maestro-runner/issues/205)).
- **`setLocation` moves the device on Android.** Both Android drivers sent a broadcast nothing on the device receives: the step passed and the location never changed. DeviceLab puts test providers in place of gps, network and fused through its agent; UIAutomator2 starts the bundled Appium settings app's location service, installing the app on first use, with `am startservice` on Android 7 and older. The mock ends with the run. Coordinates out of range or not numbers fail the step.
- **Text selectors no longer match the soft keyboard's keys (DeviceLab Android).** With the keyboard up, `assertVisible: "q"` passed on the keyboard's key.
- **DeviceLab Android relative, `index:` and count lookups read every window.** They read only the active window, with a walk that can cut deep subtrees short, so `below:`, `index:` and counts missed elements in sheets, dialogs and popups that a plain text selector found.
- **DeviceLab Android types characters that have no key on the keyboard** (accents, CJK, emoji) by pasting them. They were dropped, and the runner then retyped the whole field by setting it.
- **A key the device refuses fails the step** instead of passing (DeviceLab Android).
- **DeviceLab Android typing keeps touch mode, and input no longer waits for running animations on Android 12+**, where a stuck animation cost about 10 s per tap or key.
- **An `index:` that is not a number fails the step, as in Maestro.** An `index:` of "undefined" (an unset `${VAR}`) or a typo silently meant the first match, so a tap hit the wrong element and passed. `"2.0"` is 2.
- **`scrollUntilVisible` with `speed` outside 0..100 is a parse error**, as in Maestro; it fell back to the default without a word.
- **`scrollUntilVisible` honours `centerElement` on DeviceLab Android, UIAutomator2, Appium and WDA.** It was parsed and ignored, so the scroll stopped with the element at the edge of the list. As in Maestro, scrolling continues, for up to 4 more scrolls, until the element's centre is near the middle.
- **Web: a malformed CSS selector fails at once** with the browser's error, instead of waiting out the timeout as "not found".
- **WDA: a wait that never could read the screen says so.** When every page-source read failed during an `extendedWaitUntil: visible`, the step said only that the element was not visible; it now adds that WDA could not read the screen, with WDA's error, and every WDA error is logged with its message, not only its status.
- **WDA: a screen size missed at startup is read again when needed.** A failed size read at startup left it at 0x0, and every `point:` tap, percentage swipe and scroll of the run failed with "screen dimensions not available" ([#201](https://github.com/devicelab-dev/maestro-runner/issues/201)).
- **UIAutomator2: `pasteText` after `setClipboard` pastes its text.** It failed with a NullPointerException, and Android 10+ does not let a background app read the clipboard anyway. As in Maestro, `setClipboard` keeps its text for `pasteText`, which types it ([#202](https://github.com/devicelab-dev/maestro-runner/issues/202)).
- **DeviceLab Android: a tap waits for the screen to change**, up to 300 ms when nothing changes (`MAESTRO_DEVICELAB_TAP_CHANGE_WAIT_MS`), and `waitForAnimationToEnd` no longer drops the settle after a tap. `copyTextFrom` after a tap and `waitForAnimationToEnd` could read a label mid-scroll.
- **DeviceLab Android: `openLink` right after a tap waits for the tap's change to settle**, so the next step no longer reads the page the link was replacing.
- **The taps of a `repeat:` go out back to back, `delay:` apart, as in Maestro.** DeviceLab and WDA settled before every tap after the first, so on a screen that never settles (a playing video) the taps landed seconds apart.
- **DeviceLab Android: an agent that drops its connection is restarted.** The call in flight waited out its 30 s timeout and every later call failed with "broken pipe", so one agent crash failed every remaining flow. Now the next call restarts the agent and recreates the session; read-only calls are sent again, actions never.
- **DeviceLab Android: `inputText` reads whether a field shows its hint from the agent**, instead of taking a snapshot of the whole tree, which could take the agent down in a rich-text editor.
- **DeviceLab iOS: a stuck kept agent is restarted, not re-attached to.** Re-attaching needs a small snapshot answered within 10 s; a call the agent never answers restarts it.
- **DeviceLab iOS: orientation and appearance are re-sent after an agent restart**, instead of failing the step.
- **DeviceLab iOS: rotating or changing appearance on a busy app no longer holds the agent.**
- **DeviceLab iOS: system sheets drawn by another process (HealthKit authorization, share sheet, photo picker) are tapped where they are drawn.** Their rows were reported 62 pt above where an iOS 27 simulator draws them, so taps missed ([#191](https://github.com/devicelab-dev/maestro-runner/issues/191)).
- **DeviceLab iOS waits for a simulator to finish booting** (`simctl bootstatus`) before installing the app, as WDA already did; a simulator listed as Booted can take minutes more on a CI runner.
- **DeviceLab iOS: `addMedia` gives `simctl addmedia` a minute, then retries once**, and says simctl did not finish instead of "signal: killed".
- **DeviceLab iOS keeps the last 5 `xcodebuild` logs** across agent restarts (`xcodebuild.log.1` … `.5`).
- **A WebView whose DevTools never answers no longer hangs the run.** The whole CDP setup is bounded at 3 s; steps continue on native automation and the connection is retried later. This extends the 1.1.28 fix for [#190](https://github.com/devicelab-dev/maestro-runner/issues/190), which bounded only the WebSocket handshake.
- **`--device` without `--platform` runs on the device's platform**, as in Maestro: an iOS simulator or connected iPhone id means iOS.
- **A tag filter that leaves no flows says what Maestro says** ("Include / Exclude tags did not match any Flows:"), which scripts look for.
- **JUnit testcases carry Maestro's `id`, `timestamp` and `status`** (SUCCESS, ERROR, …); harnesses that read `status` treated every testcase without it as failed.
- **A `runFlow`, `repeat` or `retry` nested in another one is reported**, steps and all; it was missing from the report and the summary.
- **Live step lines show a step's `label:`**, as the report and summary already did ([#192](https://github.com/devicelab-dev/maestro-runner/issues/192)).
- **The end-of-run summary shows steps that never ran as skipped**, not with a red ✗.
- **The monkey launch fallback passes `--pct-syskeys 0`**, without which monkey refuses to start on an emulator with no hardware keyboard.
- **A flow run directly is no longer split into a "suite" when it has inline or conditional `runFlow` steps.** A flow made only of `runFlow` steps, two or more of them with a file, was expanded into one flow per file. Inline `runFlow` blocks (`when:` + `commands:`) were dropped without a word, and a file's `when:` was ignored, so the file ran whatever the condition said. A reset flow such as "open the screen, `when` a menu shows close it, `when` items are selected clear them" ran only its file steps and still passed. Such a flow is now run as written; flows made only of unconditional file `runFlow` steps are still suites.
- **DeviceLab iOS: `launchApp` with the default `all: allow` no longer resets the app's permissions on a simulator.** It reset every permission and then granted `all` with `simctl`, but simctl's contacts grant does not take (iOS 18.6 simulator) and it has no notifications service, so a grant made another way (the user's tap on the prompt, applesimutils, an earlier run) was lost on every launch and the app asked again: an app that shows a permission onboarding when a permission is undecided opened on it after every `launchApp`. An explicit `permissions:` map still resets first, so permissions it doesn't name stay undecided ([#204](https://github.com/devicelab-dev/maestro-runner/issues/204)).
- **`childOf` and `containsChild` follow the element tree, as in Maestro, on DeviceLab, UIAutomator2, Appium and WDA.** They compared rectangles, so any element inside the anchor's bounds counted as its child. A list row behind an overlay that covers it (a search-results list drawn over the full list) "was in" the overlay, and `assertVisible: {id: title, childOf: {id: search_results}}` passed while the results list was empty. Both filters now walk the parent chain; an anchor without tree links (rebuilt from a relative selector) still uses bounds. The DeviceLab iOS driver already did this.
- **UIAutomator2 `hideKeyboard` no longer trusts a single "keyboard hidden" read.** While the keyboard is still coming up, `dumpsys window InputMethod` can report it not shown and Appium's hide_keyboard can answer 404, so the step returned without pressing BACK and the keyboard stayed over the next target. The driver now treats the keyboard as hidden only when two reads 300 ms apart agree, both before and after Appium's call, and still presses BACK only while the keyboard is shown.
- **WDA keeps enough idle connections for its own parallel reads.** The driver reads an element's name, rect, text and displayed at once, and a tap looks an element up four ways at once, but Go's default transport keeps two idle connections per host, so every burst closed two connections and opened two new ones. Through a forwarded port to a physical iPhone, new connections opened together fail with EOF and are sent again, which costs time on every step. The WDA client now keeps up to eight.
- **`retry` counts retries, not attempts, as Maestro does.** `maxRetries: 1` now runs the commands twice (once, then one retry), an unset `maxRetries` means one retry, and the value is capped at 3. The runner ran exactly `maxRetries` attempts, three when unset and with no cap, so `maxRetries: 1` never retried. A value that is not an integer is logged and read as 1 instead of failing the step.
- **WDA `launchApp` restarts a running app unless `stopApp: false`, as Maestro does.** It only activated the running app, so a relaunch left the app on the screen it was already on, and a flow checking what survives a restart restarted nothing.
- **WDA `notVisible` passes only when a lookup finds the element absent.** `assertNotVisible` and `extendedWaitUntil: notVisible` treated any failed lookup, such as an unreadable page source or a dropped connection, as the element being gone, so they could pass without the screen being looked at. Other errors are now retried until the timeout, and then fail the step.
- **`checked` selectors work on iOS.** The iOS drivers dropped `checked` with a warning, so `checked: true` matched a switch in either state. WDA now derives checked from a CheckBox, Switch or Toggle whose value is 1, as Maestro does, and filters on it on every path (tap, assert, relative).
- **`runScript` runs a script file as written, as Maestro does.** The runner expanded `${...}` across the whole file before running it, so a template literal that used the script's own variables, such as `${encodeURIComponent(email)}`, was replaced ahead of the script, against variables that did not exist yet, and came out as `undefined`. A script now runs as plain JavaScript, inline or from a file: `${...}` in it is a template literal, as in Maestro, and flow variables reach it as plain names.
- **A `runFlow`, `retry` or sub-flow `env` no longer leaves its keys behind, as in Maestro.** The runner put each key back to its old value, but a key that had none was set to an empty string instead of being removed, so after `runFlow` with `env: {KEY: ...}` the name stayed defined: `typeof KEY` was `"string"`, `$KEY` expanded to nothing, and `runShell` saw `KEY=""`. A key the block added is now removed when it ends.
- **A script's `http` call waits up to 5 minutes, as in Maestro.** Maestro's script client allows a call 5 minutes. The runner gave up after 30 seconds unless the call set `timeout`, so a script that calls a slow endpoint, such as one that seeds test data, failed with `HTTP request failed` where Maestro waits. A call without a `timeout` option now gets 5 minutes, and the option still wins.
- **WDA sends a read or a lookup again when its connection drops.** Through a forwarded port to a physical iPhone, WDA sometimes closes a connection before it answers, and the request came back as EOF; one dropped text read made `copyTextFrom` copy an empty string. net/http does not send these again (it only repeats a GET on a connection it had used before). A GET, or a POST that only finds elements, is now sent once more, with a warning in the log. An action (a tap, typing, a swipe, launching an app) is never repeated, because it may have reached WDA before the connection went.
- **`when: true:` and `assertTrue` read their value as Maestro does.** Maestro reads the evaluated text as false only when it is blank, `false` in any case, `undefined`, `null` or zero, so `abc` is true. The runner took a string as true only when it was exactly `true`, so `assertTrue: ${name}` failed for any other value. A `when: true: ${name}` condition was worse: the value was run as JavaScript a second time, so `abc` became a ReferenceError, and an unset variable became an empty condition, which ran the branch Maestro skips. A condition that is one `${...}` is now evaluated once, and its value is read by Maestro's rule.
- **A failing `onFlowComplete` step fails the flow, as in Maestro.** The hook ran in a deferred call that ignored every failure, after the flow had already been reported, so a flow whose cleanup failed passed. It now runs before the result is final, also when `onFlowStart` failed. A failing step that is not optional ends the hook and fails a flow that had passed, and a flow that had already failed keeps its own error. The hook's steps are counted in the flow's totals, and a flow that fails in `onFlowStart` is a failed flow for `--video on-failure`, which had thrown its recording away.

### Contributors

[@bulatgaleev](https://github.com/bulatgaleev)
1. WDA keeps enough idle connections for its parallel reads ([#181](https://github.com/devicelab-dev/maestro-runner/pull/181))
2. `retry` counts retries, not attempts ([#182](https://github.com/devicelab-dev/maestro-runner/pull/182))
3. WDA `launchApp` restarts a running app unless `stopApp: false` ([#183](https://github.com/devicelab-dev/maestro-runner/pull/183))
4. WDA `notVisible` passes only when a lookup finds the element absent ([#184](https://github.com/devicelab-dev/maestro-runner/pull/184))
5. `checked` selectors on iOS ([#185](https://github.com/devicelab-dev/maestro-runner/pull/185))
6. `runScript` runs a script file as written ([#194](https://github.com/devicelab-dev/maestro-runner/pull/194))
7. A `runFlow` or `retry` `env` no longer leaves its keys behind ([#195](https://github.com/devicelab-dev/maestro-runner/pull/195))
8. A script's `http` call waits up to 5 minutes ([#196](https://github.com/devicelab-dev/maestro-runner/pull/196))
9. WDA sends a dropped read or lookup again ([#197](https://github.com/devicelab-dev/maestro-runner/pull/197))
10. `when: true:` and `assertTrue` read their value as Maestro does ([#198](https://github.com/devicelab-dev/maestro-runner/pull/198))
11. A failing `onFlowComplete` fails the flow ([#199](https://github.com/devicelab-dev/maestro-runner/pull/199))
12. Removed unused UIAutomator2 code ([#200](https://github.com/devicelab-dev/maestro-runner/pull/200))
13. Reported system sheets tapped in the wrong place on iOS ([#191](https://github.com/devicelab-dev/maestro-runner/issues/191))

[@MxScripter](https://github.com/MxScripter)
1. `childOf` and `containsChild` follow the element tree ([#203](https://github.com/devicelab-dev/maestro-runner/pull/203))
2. DeviceLab iOS `launchApp` keeps permission grants with the default `all: allow` ([#204](https://github.com/devicelab-dev/maestro-runner/issues/204), [#207](https://github.com/devicelab-dev/maestro-runner/pull/207))
3. A flow with inline or conditional `runFlow` steps is not split into a suite ([#208](https://github.com/devicelab-dev/maestro-runner/pull/208))
4. Reported `checked:` selectors failing on DeviceLab Android ([#205](https://github.com/devicelab-dev/maestro-runner/issues/205))

[@tSquaredd](https://github.com/tSquaredd)
1. Found `setLocation` and `travel` not moving the location on Android, with the Android 7 fallback and the `am` error checks we took from it ([#209](https://github.com/devicelab-dev/maestro-runner/pull/209))

[@Lykhoyda](https://github.com/Lykhoyda)
1. UIAutomator2 `hideKeyboard` confirms the keyboard hidden with two reads ([#193](https://github.com/devicelab-dev/maestro-runner/pull/193))

[@aralshukaili](https://github.com/aralshukaili)
1. Reported `inputText` replacing a field's text instead of typing at the cursor ([#189](https://github.com/devicelab-dev/maestro-runner/issues/189))
2. Reported a WebView DevTools connect hanging a flow, which led to bounding the whole CDP setup ([#190](https://github.com/devicelab-dev/maestro-runner/issues/190))

[@Cancercookie](https://github.com/Cancercookie)
1. Asked for script output and step labels in reports ([#192](https://github.com/devicelab-dev/maestro-runner/issues/192))

[@jalie](https://github.com/jalie)
1. Reported WDA failing every `point:` tap after a missed screen-size read ([#201](https://github.com/devicelab-dev/maestro-runner/issues/201))

[@emil-doychev-bijenkorf](https://github.com/emil-doychev-bijenkorf)
1. Reported `pasteText` after `setClipboard` failing on UIAutomator2 ([#202](https://github.com/devicelab-dev/maestro-runner/issues/202))

[@vlasov-pepperstone](https://github.com/vlasov-pepperstone)
1. Reported nested elements missing from iOS screens ([#171](https://github.com/devicelab-dev/maestro-runner/issues/171))

## [1.1.28] - 2026-09-30

This release is about **running a Maestro suite and getting Maestro's answer**. Most of it came from running real Maestro suites (DuckDuckGo Android and iOS, React Native's RNTester, React Navigation) side by side with Maestro and fixing each place the two disagreed. The largest of those is selector matching: text and id selectors now match the whole value, as Maestro does, which is a behaviour change — see below. DeviceLab becomes the default driver on both platforms: on iOS it runs a new agent, on simulators and on real iPhones. Every flow gets `DEVICE_UDID`, `-e` stops splitting values at commas, and the Appium driver closes a long list of gaps with the native drivers.

### ⚠️ Behaviour changes

**DeviceLab is the default driver on Android and on iOS.** Running without `--driver` now uses the on-device DeviceLab agent on both platforms: on Android instead of UIAutomator2, on iOS instead of WebDriverAgent, on simulators and real iPhones (a real iPhone still needs `--team-id`, as WDA did). Nothing changes for a run that names its driver. To keep the previous defaults, pass `--driver uiautomator2` on Android or `--driver wda` on iOS; both drivers are unchanged. See Changed below for the numbers behind the switch.

**Text and id selectors match the whole value, ignoring case, as in Maestro.** A plain text selector used to match any element whose text, content description or hint *contained* it, so `tapOn: Open` could land on a "Talk · Open" row and `assertVisible: English` passed on "Language: English". Ids matched as substrings too: `id: login` found `com.app:id/login_button`. Maestro compiles every text and id selector as a case-insensitive regex that must match the whole value (an id may match the whole resource-id or the part after the package prefix), falls back to the literal text when the pattern does not compile, and also accepts a value equal to the pattern. That rule now applies on DeviceLab, UIAutomator2 and Appium on Android, on `--driver devicelab` and `--driver devicelab-legacy` on iOS, and on Appium for iOS — both in the queries sent to the device and in the page-source matchers. **A flow that relied on substring matching must say so with a regex.** The WDA driver keeps its existing predicate matching: it prefers an element whose whole text matches and falls back to a substring match when there is none ([#188](https://github.com/devicelab-dev/maestro-runner/issues/188), [#161](https://github.com/devicelab-dev/maestro-runner/issues/161)).

```yaml
- tapOn: "Open"               # only an element whose whole text is "Open" (any case)
- tapOn: ".*Open.*"           # any element whose text contains "Open"
- tapOn: { id: "login" }      # "login" or "com.app:id/login", not "login_button"
- tapOn: { id: ".*login.*" }  # the old substring behaviour, spelled out
```

**Regex selectors ignore case again.** 1.1.26 made regex text selectors case-sensitive on the premise that Maestro does; it does not — every text and id selector is compiled with `IGNORE_CASE`, and suites depend on it (`(let's get started!|Let's do it!)` against "Let's get started!"). Regexes now ignore case. The problem 1.1.26 fixed is kept solved as a preference: when several elements match, those matching in the pattern's own case come first, so `^SIGN OUT$` still taps the "SIGN OUT" button ahead of a "Sign out" row ([#151](https://github.com/devicelab-dev/maestro-runner/issues/151)).

**An `index:` past the number of matches finds no element.** It used to fall back to the first match, so `assertNotVisible: {id: row, index: 1}` ("there is no second row") failed with one row on screen, and a tap with an out-of-range index hit the first row. Now it names no element, on every mobile driver ([#188](https://github.com/devicelab-dev/maestro-runner/issues/188)).

**`-e` keeps commas in values.** `-e REPLY="Thanks, going with Vue"` reached the flow as `REPLY=Thanks`. Each `-e` is now one variable, as in Maestro, so `-e A=1,B=2` sets `A` to `1,B=2`; pass `-e A=1 -e B=2` instead ([#189](https://github.com/devicelab-dev/maestro-runner/issues/189)).

**Element swipes go from the element's centre to 10% / 90% of the screen**, as Maestro does on Android and iOS, instead of across 90% to -10% of the element's own bounds. On a chat list whose bottom edge sat under a docked composer, the old swipe began on the composer and the list never scrolled. Element swipes now travel further than before; `point:` and `distance:` keep their behaviour ([#189](https://github.com/devicelab-dev/maestro-runner/issues/189)).

### Added
- **New iOS driver: `--driver devicelab` runs the DeviceLab iOS agent**, a new XCUITest agent shipped prebuilt in `drivers/ios/devicelab-ios-agent/`, on simulators and real iPhones. It is the iOS default (see Changed); `--driver wda` selects WebDriverAgent, and the previous DeviceLab runner is kept as `--driver devicelab-legacy` so the two can be compared on the same flows.
  - **Simulators:** the agent is installed and launched with `simctl` (falling back to `xcodebuild test-without-building`), re-attached when a live agent of the same version is found, and left running between runs (`DEVICELAB_IOS_AGENT_KEEP=0` stops it). The agent's port is derived from the simulator's UDID, so parallel simulators do not collide.
  - **Real iPhones:** pass `--team-id`. On the first run the prebuilt agent is re-signed for your team and device (through a small public signing-stub project that Xcode provisions), cached under `~/.maestro-runner/cache/devicelab-ios-agent/device-signed/` until the agent changes or its profile nears expiry, then started over usbmux. A start that fails is retried; an untrusted certificate, Developer Mode off, a locked phone or a rejected signature stops at once with what to do. `DEVICELAB_IOS_AGENT_BUNDLE_ID` signs it under another bundle id for personal teams. `clearKeychain`, `setPermissions`, `setLocation`, `addMedia`, the clipboard and screen recording are not available on a device and say so.
  - **Maestro semantics on the host:** the agent returns candidates and Maestro's selector rules pick among them, with relative selectors, index, state and size filters. Only elements at least 10% on screen are looked up, as Maestro's out-of-bounds filter does, and the node budget counts on-screen nodes only, so the footer of a long web page is reachable. Taps, swipes and scrolls are synthesized touches in Maestro's shape and durations; after a step that can move the screen, the next action waits until the screen is still and the app is idle. `scrollUntilVisible` honours `centerElement` and `speed`, and stops when the screen stops changing. Launch arguments follow Maestro's iOS rule (a boolean keeps its key as written). Element bounds are computed from truncated edges, as Maestro does, so `cropOn` screenshots match baselines Maestro took.
  - **App lifecycle:** `launchApp` resets permissions then applies the flow's (`all: allow` when none are named) on a simulator; `clearKeychain`, `killApp` and `launchApp: clearKeychain` work; `clearState` reinstalls from a copy of the app staged once per build (`DEVICELAB_IOS_FAST_CLEARSTATE=1` empties the data container instead). On a simulator the driver turns Reduce Motion on and password AutoFill off before the app starts (`DEVICELAB_IOS_SIM_PREFS=0` leaves the simulator untouched).
  - **Web content:** a WebKit inspector client watches the app's web pages, so the settle after a tap also waits for the visible page to finish loading and for its network requests to stop (`DL_IOS_WEB_READY=0` turns this off).
  - **Recovery:** an agent that dies is restarted once; read-only commands are re-sent, actions never are.
  - The agent binaries are proprietary, free to use with maestro-runner; see `drivers/LICENSE-BINARIES.md`.
  ```bash
  # Simulator
  maestro-runner --platform ios --driver devicelab test flows/
  # Real iPhone
  maestro-runner --platform ios --driver devicelab --team-id <TEAM_ID> \
    --device <UDID> --app-file MyApp.app test flows/
  ```
- **`DEVICE_UDID` in every flow** — the serial (Android) or UDID (iOS) of the device the flow runs on, the same for every flow on that device. Under `--parallel` an app that keys its mocks by a per-device launch argument can now tell the devices apart. A `DEVICE_UDID` you set yourself (shell environment or `-e`) is kept. `runShell`'s `MAESTRO_DEVICE_ID` also names the worker's own device under `--parallel` instead of the run's first one. Sharding (`MAESTRO_SHARD_ID`) is not supported ([#187](https://github.com/devicelab-dev/maestro-runner/issues/187)).
  ```yaml
  - launchApp:
      arguments:
        deviceId: ${DEVICE_UDID}
  ```
- **`-e NAME` takes the value from the shell environment**, as `docker -e` does, and warns when `NAME` is not set instead of dropping it silently ([#189](https://github.com/devicelab-dev/maestro-runner/issues/189)).
  ```bash
  API_TOKEN=abc123 maestro-runner test -e API_TOKEN -e USER=qa flows/
  ```
- **`disableAnimations` on Android** — Maestro's workspace setting `platform: android: disableAnimations: true` is honoured, `--disable-animations` (`MAESTRO_DISABLE_ANIMATIONS`) turns it on for a run, and a flow's own config can turn it on or off for that flow. The three global animation scales are set to 0 and restored to their saved values when the run or flow ends. DeviceLab and UIAutomator2 drivers; other drivers warn and carry on.
- **Maestro's legacy `action:` spelling** — `- action: back` (and `hideKeyboard`, `scroll`, `clearKeychain`, `pasteText`) parses to the same step as the modern form. It was rejected as an unknown step, so suites written with it failed to parse (30 of DuckDuckGo Android's 166 flows).
- **`--app-file` accepts an http(s) URL** — point it at an artifact store (S3, GCS, a CI artifact) instead of a local path, and the binary is downloaded once and cached under `~/.maestro-runner/app-cache`. A `.zip` is unpacked to the `.app` or `.ipa` inside, so a zipped simulator build works directly. `--app-file-sha256 <hex>` verifies the download and makes the cache content-addressed, so a changed artifact at the same URL is refetched. Presigned URLs are handled safely: the URL is only ever printed with its query string redacted, so the signature never reaches a log, report, or error message. Honours `--insecure` for a self-signed host.
  ```bash
  maestro-runner --app-file https://ci.example.com/builds/app.apk \
    --app-file-sha256 3b1f… test flows/
  ```
- **CommonJS `require` in `runScript`** — a script can now pull in a helper module that lives beside the flow: `const helpers = require('./helpers.js')`, where the module sets `module.exports`. Relative paths resolve against the flow's directory, nested requires resolve relative to the requiring module (Node's algorithm), and an absolute path is read as given. Only CommonJS is supported — goja has no ES-module loader, so `import` is not available. This is a maestro-runner extension; Maestro's `runScript` has no module system.
  ```yaml
  - runScript: |
      const { formatDate } = require('./lib/dates.js')
      output.today = formatDate(new Date())
  ```
- **`wait` step** — a plain time delay, for the times a flow needs to pause for a fixed duration rather than for a condition. The duration is in milliseconds, like every other timing field. This is a maestro-runner extension; Maestro has no plain wait (only `extendedWaitUntil` and `waitForAnimationToEnd`), so a flow that uses it will not run on Maestro. It waits on the run's context, so `Ctrl-C` during a long wait stops the run promptly. Prefer a condition wait where one fits; reach for this only for a genuine fixed pause.
  ```yaml
  - wait: 2000                 # pause 2 seconds
  - wait: { duration: 500, optional: true }
  ```
- **`--insecure` for `runScript` HTTP calls** — `http.get`/`post`/`put`/`delete` in a `runScript` block can now reach a self-signed or otherwise untrusted TLS endpoint. Pass `--insecure` (or `MAESTRO_INSECURE=1`) to skip certificate verification for every request in the run, or opt in per request with `http.get(url, { insecure: true })`, which overrides the run-wide default either way. Verification stays on unless asked for.

### Changed
- **DeviceLab is now the default Android driver.** Running Android without `--driver` uses the on-device DeviceLab agent instead of UIAutomator2. On the TestHive suites, measured on a Pixel 4a, DeviceLab matched UIAutomator2's pass rate and ran about 1.5-2x faster per flow (auth, products, cart, and the system media picker). UIAutomator2 is unchanged and still one flag away: `--driver uiautomator2`.
- **DeviceLab is now the default iOS driver.** Running iOS without `--driver` uses the DeviceLab iOS agent instead of WebDriverAgent, on simulators and real iPhones (a real iPhone still needs `--team-id`, as WDA did). On the simulator suites it passed everything WDA passed and more — TestHive 4/4 every run where WDA loses one to its alert race, RNTester 48/48, React Navigation 39/39 — and it runs about 30% faster per step. On a real iPhone SE (iOS 26.6.2) it passed 8 of the 9 TestHive flows; the ninth (search) failed the same way on the simulator, and is fixed below — the 9 now pass on the simulator. WDA is unchanged and one flag away: `--driver wda`. The web default (`cdp`) is unaffected.
- **DeviceLab Android settles like Maestro.** After a tap, the next action waits for a 200ms quiet window on screen (it was 500ms); after steps that start a page load (`openLink`, pressing Enter) the window stays 500ms, and `openLink` first waits up to 3s for the screen to change. A check between a tap and the next action no longer cancels that settle, and with a WebView connected the action also waits for the page to finish loading. A required element is looked for 17s, as Maestro's lookup timeout, instead of 12s. `launchApp`'s default `all: allow` grants only the permissions the app declares, read once per run, instead of all 23 known ones (about 0.7s per launch) ([#189](https://github.com/devicelab-dev/maestro-runner/issues/189)).
- **`when:` / `while:` checks get Maestro's time budget** — 7s less the time since the last step that could change the app, never below 1s, instead of a fixed 1s. A check right after a quick step now still catches a dialog that is on its way; a present element still resolves at once. `--condition-timeout` sets a fixed budget only when given, and a per-condition `timeout:` still wins.
- `waitToSettleTimeoutMs` on a driver with a native settle (DeviceLab) waits for the screen to stay unchanged for 500ms, up to the step's timeout, instead of comparing two hierarchy reads 200ms apart.
- **The WDA driver swipes, settles and taps like Maestro.** Swipes are W3C touch actions with no hold before the move (the old hold made iOS take a scroll as a tap), scrolls run from the centre to 10% from the edge, the next action after a screen-moving step waits for two identical screenshots (up to 3s), and `tapOn` taps the element's on-screen centre, keeping WDA's element click as the fallback. Of nested matches with the same id, the innermost is tapped (a SwiftUI Toggle's switch, not its row). `scrollUntilVisible` takes the match that is on screen and uses the timeout as its budget unless `maxScrolls` is set. The client talks to `127.0.0.1` rather than `localhost`.
- The previous DeviceLab iOS runner (now `--driver devicelab-legacy`) restarts its on-device runner if it dies mid-session, instead of failing every remaining step with "connection refused". A read-only command is retried on the relaunched runner; an action is not replayed (so a crash-inducing tap cannot loop), but the runner is back for the next step. Proven by killing the runner mid-suite: the run still completed green.
- Bundled WebDriverAgent updated from 11.1.3 to 16.12.8. Brings upstream fixes for taps landing off-target in iPad compatibility mode, stale element snapshots on long-lived elements, a bounded accessibility request path so a frozen app cannot hang the server, and screenshots that no longer queue behind a stuck command. The runner now needs iOS 15 or newer (WDA raised its deployment target). The WDA build cache is now keyed by the bundled WDA version as well as the simulator or device configuration, so the first run after this upgrade (or after `wda update`) rebuilds the runner once instead of silently launching the previous version's build. The session no longer sends the `shouldUseTestManagerForVisibilityDetection` capability, which WDA removed in 12.0.
- `scrollUntilVisible` stops as soon as the screen stops moving — two scrolls that change nothing, or a rubber-band bounce off the edge — instead of spending every scroll `maxScrolls` allows on a target that is not in the list. The failure message says so ("made no progress after N scrolls"). Android (uiautomator2, devicelab), iOS (wda, devicelab) and Appium; the browser driver keeps its fixed 10-scroll cap.
- **`--typing-frequency` now also throttles `keyPress`-mode typing on the uiautomator2 Android driver.** The flag (default 30 keys/sec, override per flow with `typingFrequency:`) is applied by the runner to every driver that types character by character: the WDA and DeviceLab iOS drivers for all typing, and uiautomator2 for `keyPress`-mode `inputText`, which now adds a per-character pause (1000/frequency ms) so apps that drop fast key events — notably React Native fields — receive every keystroke. Lower it if a field still loses characters. Two drivers are unaffected by design: the default DeviceLab Android driver types through its on-device agent (a change there needs the agent, not the runner), and normal Android `inputText` sets the whole string at once so it never needed throttling.
- The prebuilt DeviceLab agents (Android APKs and the iOS agent) are covered by a binaries license, `drivers/LICENSE-BINARIES.md`: free to use with maestro-runner for any purpose, redistributable unmodified as part of maestro-runner, not open source. The rest of the repository stays Apache 2.0.

### Fixed
- **DeviceLab iOS: a tap on an id two siblings share goes to the control.** TestHive's search icon and its text field both carry the id `search-bar`, the icon first; the tap hit the icon, the field never took focus, and `inputText` failed with `NO_FOCUS` on every device. Of matches that rank alike, a text field, button or other control now comes before an image or a label — the element WDA's "first displayed" rule lands on, and Maestro passes the flow too.
- **DeviceLab iOS: `hideKeyboard` no longer fails when the keyboard stays up.** It tries Maestro's two dismiss swipes and moves on, as Maestro does; some screens do not dismiss the keyboard on a drag, and the flow's next steps decide.
- **DeviceLab iOS: `eraseText` between a tap and `inputText` keeps the tap point**, so `inputText` can still re-tap the field when nothing has keyboard focus.
- **`inputText` after a `tapOn` types into the field the tap focused** on DeviceLab Android. A tap that landed while a bottom sheet was still sliding in did nothing, the previous field kept focus, and the text went there. `inputText` now waits up to 1.5s for a focused field on the tapped element and taps a text field once more if it never takes focus; a tap that worked costs nothing. The DeviceLab iOS agent does the same. `inputText` keeps its set-the-text semantics; `keyPress: true` appends ([#189](https://github.com/devicelab-dev/maestro-runner/issues/189)).
- **`takeScreenshot` and `assertScreenshot` on DeviceLab Android capture full resolution, lossless.** They used the agent's half-size JPEG, so a `cropOn` crop came back at half the size and every `assertScreenshot` against a baseline taken by Maestro or another driver failed on size. They now capture through `adb exec-out screencap -p`, falling back to the agent's image if adb fails.
- **A text selector on iOS never matches the accessibility identifier.** WDA and Appium matched text against `name`, which XCUITest fills with the accessibility identifier (React Native's `testID`), so `tapOn: Open` tapped a button whose testID was `open-scanner` and whose label was "Scan code". Text now matches the label and value, as in Maestro; `id:` still matches the identifier ([#178](https://github.com/devicelab-dev/maestro-runner/issues/178)).
- **WDA `tapOn` reported success with nothing tapped.** Text equal to a key name (`Delete`, `Return`, `Enter`, `Tab`, `Space`, `Backspace`) was sent as that key before any lookup; now the element is looked for first and the key is sent only when none is on screen and a keyboard is up. During a push both screens hold an element with the same id, and the lookup took the outgoing one; it now prefers the displayed match, re-looks up after a failed click and never taps off screen. An action right after a tap waits for the tapped element to come to rest, and an action after `scrollUntilVisible` waits for the list to stop, since iOS takes a tap on a moving list as "stop scrolling" ([#179](https://github.com/devicelab-dev/maestro-runner/issues/179)).
- **Android selector parity:** a regex text selector also matches hint text; an anchored id (`^auth\.login\.emailInput$`) matches an id with a package prefix; ids match regardless of case; text containing a `"` matches on the agent path; an exact match that takes up no space (a collapsed 0px banner) does not count as found; `text: ""` matches elements with no text instead of failing with "no selector specified".
- **`killApp` on Android is a system process death**, as in Maestro (`am kill`): the app keeps its saved state and restores it on the next launch. It ran `am force-stop`, which is `stopApp`. As in Maestro, it only kills an app in the background.
- **Executor fixes:** `${...}` is expanded afresh on every pass of a `repeat`, `retry` or `runFlow`, so a repeat typing `${output.d[output.i]}` no longer types the first item every time; a `runFlow` `when:` condition is re-evaluated on every retry attempt ([#176](https://github.com/devicelab-dev/maestro-runner/issues/176)); `runShell` and `pasteText` work inside `runFlow` — `runShell` failed as unsupported, and `pasteText` pasted the device clipboard instead of what `copyTextFrom` saved ([#174](https://github.com/devicelab-dev/maestro-runner/issues/174)); only steps that can change the app restart the `when:` budget clock; a find's short probes count against its timeout, so a `when:` check no longer takes 10-12s against a 7s budget.
- A swipe's non-numeric `speed:` (such as `speed: fast`) is ignored, as in Maestro, instead of failing validation for the whole flow.
- **A retype after dropped characters keeps what the field held.** The retry cleared the field and typed only the step's text, so "abc" followed by a dropped "defgh" came back as "defgh". DeviceLab Android now also reads a field back from the device after typing, so dropped characters are detected and retyped there.
- **Appium driver parity** with the native drivers: clipboard steps work on Appium 3; `LANDSCAPE_LEFT`, `LANDSCAPE_RIGHT` and `UPSIDE_DOWN` on Android; `pressKey` on Android takes the same keys as uiautomator2; a literal id on Android tries the exact id first, then the whole-id rule; `swipe` honours `distance:` for screen swipes; `tapOn` and `dragAndDrop` apply `point:` inside the matched element ([#175](https://github.com/devicelab-dev/maestro-runner/issues/175)); elements outside the viewport are not visible; `launchApp` applies permissions on every launch, with allow and deny; `takeScreenshot` and `assertScreenshot` honour `cropOn`; `inputText` on iOS no longer types into a field the flow left; every window is read on Android and deep trees on iOS; `eraseText`'s delete fallback works on iOS; `scroll` and `scrollUntilVisible` go left and right; tap selectors with text plus id or state match every field; the focused element is looked up with GET.
- **Appium on iOS no longer dumps the page source after every miss.** On a large tree over a cloud endpoint that call took ~20s and could exceed Appium's 60s limit, ending the session. After a native miss, one more predicate query covering what the page-source matcher accepts now proves absence; any other error falls back as before. On the iOS auth suite, page-source requests went from 804 to 8 ([#173](https://github.com/devicelab-dev/maestro-runner/issues/173)).
- **DeviceLab Android reliability:** the bundled agent finds other apps' launch intents on Android 11+ and no longer launches with `CLEAR_TASK`, which wiped a task restored after process death; its settle compares fresh tree signatures (it had reported settled at once); an installed agent that matches the bundled APK is kept instead of being reinstalled on every start; a stale "Process crashed." line from a previous run no longer kills a healthy start; a WebView CDP handshake cannot hang past its connect timeout, and a socket that keeps failing is backed off up to a minute; the report's hierarchy covers every window.
- The legacy DeviceLab iOS runner: `eraseText` honours its count and passes with nothing focused, as in Maestro; typing `""` in replace mode clears the field; an app that is off screen has no visible elements, so `assertNotVisible` after `stopApp` passes; a snapshot follows the screen when the target app leaves it.
- Flutter VM discovery is skipped for iOS simulator apps without `Flutter.framework`, saving about 2.4s on the first element step of every non-Flutter run.
- Allure reports now include screenshot files in `allure-results`, with distinct attachment names for screenshots from different source paths. This also applies to nested steps ([#186](https://github.com/devicelab-dev/maestro-runner/pull/186)).
- **JUnit `<failure>` now carries the error in the element body, not just the `message` attribute.** Maestro writes the failure reason in the body, and CI parsers written against Maestro read it there; ours put the error only in the attribute and left a step description in the body, so a Maestro-tuned parser saw no real error — which defeats being drop-in (caught reviewing the Expo EAS integration). The error now appears in both places; the body falls back to the step description only when no command-level error was captured.
- **WDA now reads a field back after typing and retypes dropped characters.** XCUITest typing can silently lose a character when the app janks — notably digits in Expo / React Native number fields, so `4049876574` lands as `409876574`. When `inputText` targets an element, the WDA driver now reads the value after typing and, if characters are missing, clears the field and types once more, the same recovery the Android drivers already do. Combined with the default 30 keys/sec throttle, this closes the iOS side of the long-standing fast-typing character loss.
- WDA rejects missing or invalid element bounds and retries selector lookup, preventing stale elements from producing successful taps at `(0, 0)` ([#168](https://github.com/devicelab-dev/maestro-runner/pull/168)).
- **Deep React Native (New Architecture) screens were clipped out of the hierarchy.** WDA snapshots the accessibility tree to a default depth of 50, so a Fabric view tree deeper than that dropped its leaf elements and a `tapOn` near the bottom reported "not found". The session now raises the snapshot depth to 100 on the WDA and legacy DeviceLab iOS drivers; override with `MAESTRO_WDA_SNAPSHOT_MAX_DEPTH` / `DEVICELAB_SNAPSHOT_MAX_DEPTH` ([#171](https://github.com/devicelab-dev/maestro-runner/issues/171)).
- **WDA on a physical iPhone no longer pins the build destination architecture.** 1.1.27 pinned `arch=arm64` to avoid an ambiguous arm64/arm64e resolution, but on some devices that produced a destination `xcodebuild` could not match and the runner never started. The physical-device destination is now `platform=iOS,id=<udid>` with no arch, letting Xcode pick; `MAESTRO_WDA_DEST_ARCH` still pins one if needed, and `any` is the explicit no-pin ([#172](https://github.com/devicelab-dev/maestro-runner/issues/172)).
- **A run's `appId` is taken from the first flow that declares one, not from the first flow alone.** A suite could lead with a setup or shared-steps flow that carries no `appId`; the app-version lookup and default `launchApp` target then went empty even though later flows declared one. The runner now scans the flows for the first declared `appId` (or web `url`).
- **Report artifact capture:** the view hierarchy is written with the extension that matches its content (JSON for the native iOS snapshot, XML elsewhere) instead of always `.xml`; an `assertScreenshot` diff image is written into the report's assets keyed by command index rather than beside the reference file outside the report; a failed step's after-screenshot no longer overwrites one an explicit `takeScreenshot` captured; and a failure inside `runFlow`/`repeat`/`retry` now saves its own screenshot and hierarchy.

### Known issues
- **DuckDuckGo Android `privacy_tests/8` fails its first attempt more often than on 1.1.27** with the DeviceLab driver, and passes on the flow's `retry:`. It fails where a tap on a WebView element (`id: pay-button`) does not take the app to the next page, so the privacy dashboard that follows shows no trackers. Being looked at for 1.1.29.

### Contributors

[@aralshukaili](https://github.com/aralshukaili)
1. Reported the selector differences from Maestro on DeviceLab Android — substring text and id, out-of-range index ([#188](https://github.com/devicelab-dev/maestro-runner/issues/188))
2. Reported the missing settle after actions, `inputText` landing in the wrong field, and `-e` splitting values at commas ([#189](https://github.com/devicelab-dev/maestro-runner/issues/189))

[@nt-ben-leblond](https://github.com/nt-ben-leblond)
1. Reported and first patched plain text selectors matching by substring ahead of exact matches ([#161](https://github.com/devicelab-dev/maestro-runner/issues/161))

[@Cancercookie](https://github.com/Cancercookie)
1. Asked for a per-device identifier in parallel runs, which became `DEVICE_UDID` ([#187](https://github.com/devicelab-dev/maestro-runner/issues/187))

[@ablause](https://github.com/ablause)
1. Reported WDA text selectors matching the accessibility identifier ([#178](https://github.com/devicelab-dev/maestro-runner/issues/178))
2. Reported WDA `tapOn` succeeding with nothing tapped ([#179](https://github.com/devicelab-dev/maestro-runner/issues/179))

[@yesiamdaniel](https://github.com/yesiamdaniel)
1. Reported Appium `tapOn` ignoring an element-relative `point:` ([#175](https://github.com/devicelab-dev/maestro-runner/issues/175))
2. Reported inline `retry` not re-evaluating a `runFlow` condition, with a minimal repro ([#176](https://github.com/devicelab-dev/maestro-runner/issues/176))

[@rhys-thomas](https://github.com/rhys-thomas)
1. Reported `runShell` failing inside `runFlow` ([#174](https://github.com/devicelab-dev/maestro-runner/issues/174))

[@team-realtor-mobile](https://github.com/team-realtor-mobile)
1. Reported the Appium iOS page-source fallback exceeding Appium's 60s limit on large trees, with a proposed fix ([#173](https://github.com/devicelab-dev/maestro-runner/issues/173))

[@VictorGTdaCruz](https://github.com/VictorGTdaCruz)
1. Reported the WDA physical-device build destination failure ([#172](https://github.com/devicelab-dev/maestro-runner/issues/172))

[@vlasov-pepperstone](https://github.com/vlasov-pepperstone)
1. Reported deep React Native trees missing from the WDA hierarchy ([#171](https://github.com/devicelab-dev/maestro-runner/issues/171))

[@s4lmon](https://github.com/s4lmon)
1. Fixed WDA accepting missing or invalid element bounds ([#168](https://github.com/devicelab-dev/maestro-runner/pull/168))

[@sjchmiela](https://github.com/sjchmiela)
1. Fixed missing Allure screenshot attachments ([#186](https://github.com/devicelab-dev/maestro-runner/pull/186))

## [1.1.27] - 2026-09-11

Mostly about **flows that already work on Maestro working the same way here**. One of 1.1.26's selector fixes woke up a parsing bug that had been dormant for months: any `inputText` that named an `id:` stopped finding its field, and because that step usually lives in a shared login sub-flow, whole suites went red on their first command. That is fixed, and so are three places where a Maestro flow was read differently here without a word — `speed:` on scrolls, the `value:` spelling of airplane and dark mode, and an element-relative `point:` on swipes. `addMedia` now takes documents, so a flow can seed a PDF and pick it in the system file picker, and a password passed through a variable no longer ends up in the report. There are no behaviour changes: nothing that passes on 1.1.26 should start failing.

### Added
- **`addMedia` accepts documents** — PDF, Word, Excel and PowerPoint files, plus txt, csv, rtf, json and zip, alongside the photos and videos it already took. Documents go where the system document picker looks rather than where the photo picker does: on Android that is `Download/`, which the picker lists straight from disk, so the file shows under Recent files immediately on both native drivers; on the iOS simulator it is the "On My iPhone" storage that every app's document picker browses, which `simctl addmedia` cannot reach. A physical iPhone refuses with a plain explanation: Apple exposes no path into Files storage from outside the app, and PhotoKit covers photos and videos only. Requested by [@georgetarazi-swipejobs](https://github.com/georgetarazi-swipejobs) ([#167](https://github.com/devicelab-dev/maestro-runner/issues/167)); upstream Maestro has had the same request open since 2025.
  ```yaml
  - addMedia:
      - assets/contract.pdf
  - tapOn: "Attach a file"        # the app opens the system picker
  - tapOn: "contract.pdf"
  ```

### Fixed
- **`inputText` with a selector failed on every native driver since 1.1.26** — `InputTextStep` declares `text:` and also inlines `Selector`, which binds the same key, so the value to type was silently reused as a text predicate on the target field: `inputText: {text: "user@example.com", id: "email"}` demanded a field whose hint equalled the address. Two 1.1.26 fixes (id and text on the same element, and the DeviceLab parser reading the right hint attribute) turned a dormant parsing artifact into a selector that cannot match, and a shared login sub-flow took whole suites down on their first step. The parser now clears the selector's copy; the two driver-side heuristics that tried to spot the artifact downstream are gone — one switched itself off the moment `id:` was present, the other made appium ignore the `id:` and type into whatever was focused. Diagnosed to the line by [@laiskajoonas](https://github.com/laiskajoonas) ([#166](https://github.com/devicelab-dev/maestro-runner/issues/166)).
- **`speed:` on `scroll` and `scrollUntilVisible` was parsed and ignored by every driver** — each scroll used its driver's hardcoded swipe duration whatever the flow said, and `scroll` did not accept the field at all. The Maestro speed is now inverted into a swipe duration exactly as upstream does it (speed 1 → 991ms, 40 → 601ms), on the UIAutomator2, DeviceLab, Appium and WDA drivers. Two deliberate departures, both measured on a Pixel 4a: an absent `speed:` keeps each driver's existing default rather than adopting upstream's 601ms, because on Android the swipe duration sets fling velocity and moving the default would change how far every existing scroll travels; and the duration is floored at 50ms, because Android emits no MOVE events for upstream's 1ms swipe at speed 100 and a React Native list took it for a press on the row under the finger, every time. 20ms, 50ms and 100ms swipes all fling to the same row, so the floor costs no distance ([#165](https://github.com/devicelab-dev/maestro-runner/issues/165)).
- **`scrollUntilVisible` on the Appium driver accepted a container-clipped sliver as fully visible** — the 1.1.26 fix reached DeviceLab and UIAutomator2 only. Appium reaches the hierarchy through its server, so the page-source parser now records `scrollable` and the same one-confirming-scroll rule applies ([#164](https://github.com/devicelab-dev/maestro-runner/issues/164)).
- **`setOrientation` returned before the display had turned** on Android for `LANDSCAPE_LEFT`, `LANDSCAPE_RIGHT` and `UPSIDE_DOWN`, so the next step's hierarchy read could land mid-rotation with bounds that no longer existed. Both Android drivers now wait, up to 5 seconds, for `dumpsys display` to report the requested rotation. A display that never turns is not a failure — a portrait-locked app ignores `user_rotation`, and this step has always passed silently there — but the step message now says what the display reported.
- **An element-relative `point:` on `swipe.from` was ignored by the Appium and WDA drivers**, and Appium also ignored `distance:` there. Both now start the swipe at the point inside the element, as the other drivers already did.
- **A password passed through a variable was written into the report** — a step inside a `runFlow`, where every login sub-flow lives, was described after variable expansion, so `inputText: ${PASSWORD}` appeared in `flow-*.json`, `report.html` and on the console as the password itself. Steps are now described before expansion, and `inputText` keeps the variable form it was written with. The per-request `client.log` in the output directory also carried the typed text in the send-keys body; text-entry request bodies are redacted there on every driver. Maestro users report the same leak upstream.
- **Text selectors match a field's validation error on Android** — the uiautomator2 server has emitted the `error` attribute since early 2025 and the parser ignored it, so a Compose field whose only visible content was its error message could not be found by that text. Matched now on the UIAutomator2 and Appium drivers, as Maestro does since 2.9. The DeviceLab agent does not emit the attribute yet.
- **Maestro's `value:` spelling of `setAirplaneMode` and `setDarkMode` was silently read as disabled** — upstream's map form is `{value: enabled, label:, optional:}`; ours only knew `enabled:`, so a flow written for Maestro switched the setting the wrong way without a word. Both spellings work now, and an unknown value is a parse error.
- **Tapping a file in the system file picker did nothing on the DeviceLab Android driver** — DocumentsUI acknowledges the agent's injected tap and never opens the row. A selector that reads like a file name, tapped while the picker is in the foreground, now goes through `adb shell input tap`, which the picker accepts. This is the other half of the document-upload story above, and the unresolved tail of [#87](https://github.com/devicelab-dev/maestro-runner/issues/87).
- **`stopRecording` could hand back an unplayable file** — it slept a fixed half second after signalling screenrecord, which writes the MP4 index as it exits. Both recording paths now wait for the process to be gone.
- **WDA on a physical iPhone pins the destination architecture** (`arch=arm64`) the way it already did for simulators, avoiding the ambiguous arm64/arm64e resolution that can stall `test-without-building`. `MAESTRO_WDA_DEST_ARCH` overrides it, and `any` drops the pin. The on-device XCTest session is also terminated between runs.

### Changed
- **Formatting is gated** — `make fmt-check` fails on any Go file `gofmt` would change, and runs ahead of lint in CI. `make fmt` rewrote files and always succeeded, so nothing could fail on formatting, and ten files had drifted.
- **The Go toolchain is pinned** and the standard-library CVEs govulncheck reported are cleared.

## [1.1.26] - 2026-09-02

This release is mostly about **taps and selectors landing where the flow says they should**. A tap used to be injected first and validated afterwards, so a rejected tap had already hit whatever sat under the fold — usually a bottom tab, which navigated away and left every later step running on the wrong screen. `scrollUntilVisible` would stop on a 9-pixel sliver of a button because the hierarchy handed us a rect it had already clipped. Two selector semantics move closer to Maestro's, and **both can change what an existing flow matches** — see the note below. Reaching the runner got easier too: it is on npm, it compiles on Windows, and it reads flow files with Windows line endings.

### ⚠️ Two behaviour changes

Both make selectors stricter. A flow that relied on the looser behaviour will start failing, and that is the point — the looser behaviour was matching things the flow did not ask for.

**Regex selectors are case-sensitive.** Every regex was previously compiled with `(?i)`, so an anchored pattern could not distinguish what it was written to distinguish: `^SIGN OUT$` matched a "Sign out" row as readily as the "SIGN OUT" button, and page-source order decided which one was tapped. Plain text is not a regex and stays case-insensitive; add `(?i)` explicitly if you want an insensitive regex ([#151](https://github.com/devicelab-dev/maestro-runner/issues/151)).

```yaml
- tapOn: "^SIGN OUT$"          # now matches only the uppercase button
- tapOn: "(?i)^sign out$"      # opt back in to insensitivity
- tapOn: "sign out"            # plain text — unchanged, still insensitive
```

**A selector naming both `id:` and `text:` must match one element carrying both.** The two were emitted as separate queries, so the finder returned on whichever hit first — an AND written by the author behaving as an OR, matching an element that had the right id and completely different text ([#157](https://github.com/devicelab-dev/maestro-runner/issues/157), [#158](https://github.com/devicelab-dev/maestro-runner/pull/158)).

```yaml
- assertVisible:
    id: "cart-button"
    text: "Checkout"          # now both must be true of the same element
```

### Added
- **npm distribution** — `npx maestro-runner test flows/`, or `npm install --save-dev maestro-runner` to pin it alongside a React Native or Expo project. There is no postinstall and nothing is downloaded at install time: the binary arrives as an ordinary optional dependency npm selects by `os` and `cpu`, so installs work offline, behind a proxy, and in CI that blocks postinstall network access.
- **`--window-size <WxH>`** (env `MAESTRO_WINDOW_SIZE`) — sets the browser viewport, so one suite can run against phone, tablet and desktop breakpoints. Defaults to 1280x800. A value that cannot be read falls back to the default rather than failing the run, since a wrong separator is a typo and refusing to start over it helps nobody.
  ```bash
  maestro-runner --platform web --window-size 390x844 test flows/
  ```
- **`--new-command-timeout <seconds>`** (env `MAESTRO_NEW_COMMAND_TIMEOUT`) — sets `appium:newCommandTimeout` on the Appium session when the caps file does not already specify it; an explicit value in `--caps` stays authoritative. Raising it matters on cloud `--parallel` runs, where the earliest sessions sit idle through the serial pre-creation phase and would otherwise be reaped at the server default, failing the first flow with `invalid session id`. Off by default. Contributed by [@JSap0914](https://github.com/JSap0914), requested by [@devrchoi](https://github.com/devrchoi) ([#124](https://github.com/devicelab-dev/maestro-runner/issues/124)).
- **Windows builds** — the runner compiles for Windows. `syscall.SysProcAttr.Setpgid` is Unix-only and was referenced unguarded, so the package would not build at all ([#159](https://github.com/devicelab-dev/maestro-runner/issues/159)).

### Fixed
- **A tap was injected before it was validated** — `tapOn` on the DeviceLab Android driver found and clicked in one agent call, then read the rect and applied the off-screen guard, so the guard ran on a tap that had already landed. A clipped rect (top > bottom, so a negative height) puts its centre outside the element, and on a screen with a bottom tab bar that centre is a tab: the "rejected" tap switched tabs and the flow desynced. The check now runs on the agent, on the bounds it is about to click, and declines to click at all. Five host-side coordinate paths that never reached the agent guard — `tapOn` with `point:`, with `duration:`/`longPress`, its centre fallback, `doubleTapOn` and `longPressOn` — validate the resolved point too, as does the lazy-retry path, which previously had no check whatever and fires exactly when a clipped rect is most likely ([#162](https://github.com/devicelab-dev/maestro-runner/issues/162)).
- **A tap is refused when a window above the target covers the point**, naming what covered it — a keyboard, a system or permission dialog. Geometry cannot tell you a tap will reach its target; a window's layer can.
- **Chained `UiSelector` predicates were first-match-wins** — the DeviceLab agent evaluated a selector chain by returning on whichever predicate it tested first, so `.resourceId(…).textContains(…)` matched on text alone and ignored the id. Every predicate now has to hold ([#160](https://github.com/devicelab-dev/maestro-runner/issues/160)).
- **`scrollUntilVisible` accepted a container-clipped sliver as fully visible** — Android reports bounds already clipped to the scroll container, so a 9-pixel sliver of a 126-pixel button arrived as a 9-pixel rect wholly inside the screen and scored 100%. Only clipping by the screen edge was ever detectable. A rect flush with its scrollable ancestor's leading edge now gets one confirming scroll: a sliver grows, an element resting at the end of a list does not ([#164](https://github.com/devicelab-dev/maestro-runner/issues/164)).
- **"Driver not installed" was reported for any adb failure** — the installed-check swallowed the error, so a transport or permission problem surfaced as a missing package and sent people to reinstall something already there. The real error is now named. Matching also compares whole entries rather than substrings, since `pm list packages …server` also returns `…server.test`, and retries with `--user 0` for a device whose shell user cannot see a package installed for user 0 ([#163](https://github.com/devicelab-dev/maestro-runner/issues/163)).
- **A CSS selector tapped the first DOM match even when it was hidden** — `document.querySelector`'s first hit might be a collapsed menu's copy of a button or a `display:none` template row, and the tap then sat there until the deadline and failed with `context deadline exceeded`. The visible match is chosen instead, which is what the `text:` path already did via the accessibility tree.
- **`setPermissions` was missing on most drivers** — implemented everywhere, with the permission tables shared rather than copied per driver. iOS honours location's own vocabulary (`always`, `inuse`, `never`, `unset`), and a value a permission does not accept is reported instead of silently resetting it to "not determined", which asked the user at run time — the opposite of what the flow said ([#147](https://github.com/devicelab-dev/maestro-runner/issues/147)). `notifications` and `faceid` have no simctl service and say so rather than being sent to a tool that rejects them.
- **A permission the app never declared failed the step** on Android; it is now skipped, as Maestro does.
- **A nil-pointer panic in the WebView manager killed the whole run** — `browser.Timeout(...).Connect()` connected a clone of the browser object, leaving the original's event channel nil. One bad flow can no longer take down a parallel run either ([#149](https://github.com/devicelab-dev/maestro-runner/issues/149)).
- **A step's `label:` is used in the HTML report** instead of being overridden by its selector ([#150](https://github.com/devicelab-dev/maestro-runner/issues/150)).
- **Flow files with Windows line endings failed to parse** — every flow, not just some ([#159](https://github.com/devicelab-dev/maestro-runner/issues/159)).
- **`${VAR}` is expanded in every step's `env:` block.**
- **`checked:` reads the checked state on the native Android drivers too**, not just Appium ([#154](https://github.com/devicelab-dev/maestro-runner/issues/154)).
- **Appium Android `checked:` selectors used the unrelated `selected` state** — the page-source parser now retains the XML `checked` attribute and state filtering reads it directly, so checked and unchecked switches match correctly even when `selected` differs ([#153](https://github.com/devicelab-dev/maestro-runner/issues/153)).
- **Directional relative selectors pick the nearest element** rather than the deepest ([#16](https://github.com/devicelab-dev/maestro-runner/issues/16)).
- **DeviceLab Android falls back to key events when send-keys is rejected.**
- **The DeviceLab page-source parser read the wrong hint attribute** — the agent writes `hint-text`, the parser matched only `hint`, so `HintText` was always empty on that driver. Invisible on the common path, since the agent matches hints itself, but it cost hint matching on the host-side path used by `index:`, `width`/`height:`, regex `id:`, relative selectors and `count:`.

### Changed
- **Flutter widget trees are no longer re-serialised on every poll** ([#152](https://github.com/devicelab-dev/maestro-runner/issues/152)).
- **Binaries are built with `-trimpath`**, so build-machine paths are not baked into them.

## [1.1.25] - 2026-08-25

This release is about **the first five minutes and the oldest complaints**: a `doctor` that says exactly what your machine is missing, a `devices` listing, a `screenshot` command, `runShell` for the one adb call every suite eventually needs, and an `inputText` that checks what actually landed in the field. It is also about **gestures that behave like a user's finger**: a real `dragAndDrop` on every driver — press, hold until the item lifts, move slowly, settle, release — and a `scrollUntilVisible` that stops when the element is actually visible instead of one pixel in. Flutter apps go from barely drivable to ahead of WDA on the DeviceLab iOS driver, `--step-delay` slows any flow down for demos and animation-heavy apps, and JUnit reports carry test-tracking properties and failure artifacts into CI.

### Added
- **`doctor`** — checks the toolchain and says what to do about each gap, with `--json` for CI. A missing platform is a warning rather than an error, so it gates a Linux runner without failing it for having no Xcode; only a broken install or a team ID Xcode does not have exits non-zero. Three checks earn their place: Command-Line-Tools-instead-of-full-Xcode, which otherwise surfaces far from its cause; an AVD naming a system image that is not installed, which nothing reports at run time and which shows up only as a driver polling for a device that will never boot; and `--team-id` checked against the signing certificates in the login keychain, which is the entire content of `error: No Account for Team "..."` at WDA build time.
  ```
  ✗ Signing identity for team abcd123456 — no certificate belongs to team abcd123456;
    this Mac has: A3RCAA2YAX
      Pass one of the team IDs listed above as --team-id, or add that team's account in Xcode.
  ```
- **`devices`** — Android devices and emulators, iOS simulators and connected phones in one listing, with `--json` and `--all` for the shut-down simulators. A phone that answers usbmux but refuses the lockdown handshake is listed as not-ready with the reason, instead of looking identical to a working one.
- **`screenshot`** — capture the current screen with the same device and driver flags a run takes. Writes a file, or `-` for stdout.
- **`runShell`** — run a host command from a flow, for the adb, simctl or xcrun call every suite eventually needs.
  ```yaml
  - runShell:
      command: adb -s $MAESTRO_DEVICE_ID shell getprop ro.build.version.sdk
      output: SDK
  ```
  `output:` binds the command's trimmed output to a flow variable for later steps. The environment carries the flow's variables, the step's own `env:`, and `MAESTRO_DEVICE_ID` / `MAESTRO_PLATFORM` / `MAESTRO_APP_ID` — the device id being the one that matters, since a bare `adb shell` fails outright when `--parallel` has two devices attached. Bounded at 30s by default (`timeout:` to change it), output capped at 64KB keeping the tail, and a non-zero exit fails the step unless it is `optional: true`.
- **`scrollUntilVisible` can scroll inside a container** — `from:` names the scrollable element, for a screen whose scrolling part is an inner list or a horizontal carousel rather than the screen itself. The gesture is centred in the container and inset at each end, so a swipe starting on its edge is not claimed by the parent list instead. UIAutomator2 for now; the other drivers refuse `from:` by name rather than silently scrolling the screen.
  ```yaml
  - scrollUntilVisible:
      element:
        id: "product-item-Playwright"
      from:
        id: "products-list"
  ```
- **`--video never|always|on-failure`** — keep screen recordings only for the runs worth watching. `--record` still means `always`. A recording cannot be started retroactively, so `on-failure` records every flow and discards the passing ones at the end. The vocabulary matches `--artifacts` rather than inventing a second spelling for the same idea.
- **`lint --json`** — `{checked, failed, results[]}` on stdout, for editors, CI and anything generating flows that wants to check its own output before it costs a device.
- **`dragAndDrop`** — long-press an element (or point) and drag it to another, the way reorder UIs expect. `from:`/`to:` each take a selector or a `point:`; `holdDuration` (ms, default 1000) is the press before movement, `duration` (ms, default 1000) the movement itself. Works on every driver: UIAutomator2 (W3C actions with precise hold and paced moves), DeviceLab Android (`input draganddrop`, Android 12+ — hold length comes from the system long-press timeout), WDA (`press(forDuration:thenDragTo:)` — XCUITest paces the move itself), DeviceLab iOS (runner drag with a new backward-compatible `moveDurationMs` field), web (paced CDP mouse sequence), and Appium (W3C actions).
  ```yaml
  - dragAndDrop:
      from:
        id: "item-3"
      to:
        point: "50%, 20%"
      holdDuration: 800
  ```
  Heads-up for web: pages using native HTML5 `draggable` ignore synthetic mouse events by design — mouse/touch/pointer-event drag implementations work.
- **`--step-delay <ms>`** — pace a pause between top-level steps, for demos and for apps whose animations outrun the assertions. Also `MAESTRO_STEP_DELAY` in the environment, and per-flow override with `stepDelay:` in the flow config.
- **Flow `properties:` in JUnit reports** — a flow's `properties:` map (Maestro-compatible syntax) now lands as `<property>` entries on its JUnit testcase, next to the standard file and device properties — so flows can carry test-tracking ids into CI ([#84](https://github.com/devicelab-dev/maestro-runner/issues/84)).
  ```yaml
  properties:
    testID: Test-1234
  ```
- **Faster parallel runs** — the work queue is filled longest-flow-first using durations from the previous run, instead of file order. A run cannot finish before its longest remaining flow does, so one slow flow late in the alphabet used to set the wall clock for every worker. Flows with no recorded time are weighted as the median. Best-effort: no previous run, or an unreadable report, falls back to file order.
- **A mid-flow app death is explained rather than blamed on the selector (Android)** — when the app under test dies, the runner now asks the platform why instead of reporting a bare "element not found". That covers the two cases logcat cannot see: a low-memory kill writes nothing at all, and a system resource kill writes nothing useful. The DeviceLab driver had no crash detection whatsoever and is now level with UIAutomator2.
- **Failure artifacts in JUnit reports** — failed testcases attach the failing step's screenshot, and any `--record` video, via the `[[ATTACHMENT|path]]` convention Jenkins-style tooling reads; paths are relative to the report directory. A green run attaches only the video.
- **Negation globs in `config.yaml`** — a `flows:` pattern prefixed with `!` subtracts the files it would otherwise have selected, so a workspace can take everything and carve out the fixtures. Exclusions reuse the inclusion matcher, so `!a/**` excludes exactly what `a/**` would have included.
  ```yaml
  flows:
    - "**"
    - "!fixtures/**"
  ```
- **DeviceLab iOS targets the app that's actually on screen** — a command with no `appId` used to activate the runner's own placeholder host app, hijacking whatever you were looking at with a blank screen, because XCUITest's public API can't address "the app in front". It now resolves the frontmost application through the active-application PIDs and targets it with no activation at all, falling back to the host app (and logging which guard missed) when any step is unavailable.
- **The DeviceLab iOS runner source ships inside the Go module** — library consumers previously built the runner from whatever was in `~/.maestro-runner/drivers/ios`, a hidden runtime dependency and a protocol-skew hazard where a pinned Go client could drive runner sources from a different version. The runner a consumer runs is now version-locked to the module it compiled against, with no maestro-runner installation needed. The CLI keeps using the installed directory — identical content, shared build cache.

### Fixed
- **`inputText` reported success without checking that the text arrived** — nothing read the field back, so a character lost to a janky frame was indistinguishable from a clean run, and the flow failed several steps later on an assertion that had nothing to do with the cause. Every Android path now reads the field after typing and, when characters are missing, clears and types once more; a dropped keystroke is a timing accident, and the second attempt almost always succeeds. Three rules keep it from causing more harm than it prevents: the check is a suffix rather than an equality, because mobile text entry appends to whatever the field held; a reading that did not change is treated as telling us nothing, because some drivers report an empty field's hint, so "Username" comes back whether or not a name was typed; and a value at least as long as what was typed has been reformatted by the app — a phone mask, an autocomplete, a secure field reporting bullets — so those are recognised and left alone. A field that still disagrees after the retry is reported in the step result rather than failed. Measured on a Pixel 4a at roughly 75ms per field. Not yet wired on WDA or DeviceLab iOS.
- **Two device errors described something other than what had happened** — on iOS, with nothing booted and no device named, an empty device list was reported as a code-signing error demanding `--team-id`, because the "is this a simulator?" check correctly answers no when there is no simulator. An empty device list now says so, before signing is considered at all. On Android, the parallel path reported "no available Android devices found" whether nothing was attached or every attached device was already being driven by another maestro-runner; those have completely different fixes, and offline or unauthorized devices are now counted separately again. Both point at `maestro-runner devices` for what the machine can actually see.
- **`scrollUntilVisible` stopped on elements it shouldn't have** — every driver accepted any 1px viewport overlap (or mere presence) as "visible", and the documented `visibilityPercentage` knob was parsed but wired to nothing. The stop criterion is now a real visibility check on every driver: fully visible by default, honoring `visibilityPercentage` when set. Heads-up: flows that relied on a sliver of the element counting as visible may scroll one step further now. On DeviceLab iOS, frames that arrive pre-clipped to the viewport (Flutter semantics especially) additionally need to hold still across one extra scroll before being accepted, so a 12pt sliver of an 80pt row can't masquerade as fully visible.
- **Flutter apps were undrivable on the DeviceLab iOS driver** — four stacked causes, each fixed: the Flutter VM fallback was wired only into the WDA path; the driver implemented neither the coordinate-tap step the fallback delivers taps through nor `tapOn: point:`; the fallback's short find windows leaked into the runner's HTTP timeout and cut XCUITest calls off mid-flight; and scroll gestures released mid-motion, so iOS spent the next tap cancelling residual deceleration instead of activating anything — a silent no-op. Scrolls now hold still 250ms before lifting, the same dead-stop lesson the Android agent swipes learned. On the Flutter issue-repro suite the driver goes from 9/19 to 17/19 — ahead of WDA-with-fallback at 14/19; the two remaining failures reproduce open Flutter framework bugs and fail on every driver.

- **`assertVisible` on the Appium driver asserted presence, not visibility** — it returned success as soon as the element was findable, and `assertNotVisible` required it to be unfindable, so a present-but-hidden element passed the first and failed the second. Both now check the displayed state, which was already being fetched and discarded. **Heads-up: a flow that passed on a hidden element will now fail** — that is the intent, but it is a behaviour change. Android only: XCUITest reports elements as not displayed that are plainly on screen, so the check is not applied there.
- **The Appium driver granted 32 permissions the app never asked for** — `launchApp` walked a hardcoded list and issued one `pm grant` shell call per entry, ignoring the failures that most of them produced, since granting an undeclared permission raises a SecurityException. It now reads what the manifest declares and grants that list in a single call. On a Pixel 4a that is 33 requests and 2.0s down to 3 requests and 0.3s per launch, and it works on hosts that disable the `adb_shell` insecure feature, which the old approach silently did not.
- **The Appium driver ran every selector strategy against elements that were not there** — finding by text tried six UiAutomator strategies in order, and while polling for an element that had not appeared yet all six missed, every cycle. Measured on a device, 22 of 30 finds in one flow were misses costing more than the successful finds. The case-insensitive forms are supersets of the rest, so two probes now decide whether anything matches before the specific strategies run.
- **The Appium driver fetched element properties nothing read** — describing an element cost five round trips, of which `enabled` was never consumed and the accessibility description was wanted by one command out of nineteen. Now three, with the description fetched on demand.
- **`point:` was silently ignored on `doubleTapOn` and `longPressOn`** by the Appium and web drivers, which tapped the element centre instead. Every driver now honours it, so a knob that worked on four drivers and was quietly dropped by two behaves the same everywhere. Fixing the web path surfaced a second dead option: web long press hardcoded a one-second hold and dropped `duration:` entirely.
- **`assertScreenshot` compared whatever frame arrived** — capturing mid-animation seeds a baseline nothing will match again, and the failure that follows looks exactly like a real visual regression. It now re-captures until two consecutive frames agree, the same settle the drivers already used for `waitForAnimationToEnd`. A screen that never settles (a spinner, a video, a caret) falls through to the last frame rather than hanging.
- **DeviceLab iOS rejected clipped frames by scrolling again** — iOS clamps a descendant's frame to its scroll container's visible bounds, so a sliver of a row far past the fold reads as fully visible and the tap that follows does nothing. Rather than spending an extra scroll to see whether a suspicious rect moves, the driver now checks the parent chain: a descendant claiming to be on screen beneath an ancestor that is wholly off it is a contradiction, found in one pass.
- **Web flow-header variables reached the browser unexpanded** — a flow declaring `url: ${BASE_URL}` sent the literal `${BASE_URL}` to Chromium, which rejected it as an invalid URL, so `--platform web` could not be driven from the environment at all. The header is now expanded through the same script engine, in the same precedence order, that expands steps — so `-e`, `--env-file` and workspace config all reach the initial navigation ([#145](https://github.com/devicelab-dev/maestro-runner/issues/145)). The header is now expanded once centrally, so Android and iOS stop silently dropping the app version from reports when a flow uses `appId: ${VAR}`, and an unset variable is named at startup instead of surfacing later as a bare "no URL specified".
- **A dead DeviceLab iOS runner left no trail** — mid-session runner deaths surfaced only as `connection refused`: `runner.log` was truncated on every start, the runner exited on the first listener failure, and nothing distinguished a requested shutdown from a spontaneous one. The listener now rebinds on failure (5 retries, 1s backoff) rather than exiting, since simulator network daemons crash-loop on some Xcode/runtime combinations; every deliberate exit logs its reason; `runner.log` rotates through three generations so the log explaining a death survives the burst of failed restarts that follows it; and an `xcodebuild` that exits mid-session without a Stop being requested now says so on stderr.

### Contributors

[@humuhimi](https://github.com/humuhimi)
1. Reported and fixed web flow-header variables not being expanded before browser launch ([#145](https://github.com/devicelab-dev/maestro-runner/issues/145), [#146](https://github.com/devicelab-dev/maestro-runner/pull/146))

[@eyalcohen](https://github.com/eyalcohen)
1. Asked why `assertVisible` needed five element requests, which led to the Appium driver making roughly 38% fewer calls per flow

[@zcsteele](https://github.com/zcsteele)
1. Requested custom properties in JUnit report files ([#84](https://github.com/devicelab-dev/maestro-runner/issues/84))

## [1.1.24] - 2026-08-16

This release is about **the loop after a failed run**: re-run only what failed with `--retry-failed`, watch what happened with `--record`, and assert list contents exactly with `assertVisible: count:`. Dark mode now works everywhere — web pages and physical iOS devices included — and reports identify the exact CI build they ran against.

### Added
- **`--retry-failed`** — re-run only the flows that failed in the previous run. Reads the last report under the same `--output` directory (flattened or timestamped layout); a run cut short counts its unfinished flows as failed, so nothing is silently dropped. A clean previous run exits 0 without touching a device; if none of the previous failures are in the current selection, the run errors instead of silently running nothing.
  ```bash
  maestro-runner test --output ./reports flows/                 # 2 of 40 fail
  maestro-runner test --output ./reports --retry-failed flows/  # runs just those 2
  ```
- **`--record`** — save a screen recording of every flow into its report assets, played inline in the HTML report. Android devices/emulators record on-device via `screenrecord` (3-minute clip cap per flow) and the file is pulled to the host; iOS simulators record host-side via `simctl`. Unsupported platforms (physical iOS, web, Appium) warn once and run without recording.
- **`assertVisible` with `count:`** — assert that a selector matches exactly N visible elements; fewer or more both fail, and the error reports the count actually observed. Counts through the same multi-match machinery `index:` selection uses on every driver, so count semantics never diverge from single-element matching. Supports `${VAR}`; rejects `0` (use `assertNotVisible`) and combining with `index:`.
  ```yaml
  - assertVisible:
      css: .cart-item
      count: 3
  ```
- **Dark mode on web** — `setDarkMode`/`toggleDarkMode`/`assertDarkMode`/`assertLightMode` now work on the browser driver by emulating `prefers-color-scheme` over CDP. Heads-up: headless Chromium defaults to dark, so set an explicit mode before asserting.
- **Dark mode on physical iOS devices** — `--driver devicelab_ios` now sets appearance through `XCUIDevice.appearance` (iOS 15+), which works on real hardware, replacing the simulator-only `simctl` path. The set is read back and the step fails if it didn't take effect.
- **App build number in reports** — reports now show the build behind the version (Android `versionCode`, iOS `CFBundleVersion`): `v1.16.0 (10009107)` in `report.json`, the HTML header and title, and Allure's environment. The devicelab_ios and local-Appium paths report the app version too, where they previously reported none ([#144](https://github.com/devicelab-dev/maestro-runner/issues/144)).

### Fixed
- **Flow text reaching the device shell is now shell-quoted** — an apostrophe in a URL (`openBrowser: "https://example.com/s?q=it's"`) was a device-side shell parse error, and `addMedia` paths carried no quoting at all, so a filename with a space silently registered nothing. Applied at all six sites across the Android drivers (`openBrowser`, `openLink`, `launchApp` arguments, `addMedia`).
- **WDA `inputText` rejected React Native fields that are accessibility-merged** — the 1.1.23 focus gate required an active element, but iOS collapses a `TextInput` inside an accessible container and publishes only the parent, so nothing reports keyboard focus even though typing works. The gate now also accepts a visible keyboard as evidence (iOS doesn't raise it unless something holds first responder), a failed element send-keys falls through to tap-and-type, and the failure message now says exactly what was observed ([#143](https://github.com/devicelab-dev/maestro-runner/issues/143)).
- **iOS text-entry verification now polls for the keystrokes to commit** — the type command can return before the app has applied the keys, so the 1.1.23 one-shot re-read could land on a field that had taken nothing yet and report misdirection that never happened.
- **`startRecording` never survived on real Android devices** — a backgrounded `screenrecord` inheriting the adb shell's stdio dies with the session, so recordings silently skipped. Both the new `--record` flag and the standalone `startRecording` step now detach correctly and verify the recorder is actually running.
- **Web runs were reported as driver `uiautomator2`** in reports — the `--driver` flag's Android default was leaking through; web reports now say `cdp`.

### Contributors

[@georgetarazi-swipejobs](https://github.com/georgetarazi-swipejobs)
1. Reported the WDA `inputText` focus-gate regression on accessibility-merged React Native fields ([#143](https://github.com/devicelab-dev/maestro-runner/issues/143))

[@whalemare](https://github.com/whalemare)
1. Requested the app build number alongside the version in reports ([#144](https://github.com/devicelab-dev/maestro-runner/issues/144))

## [1.1.23] - 2026-08-11

This release is about **silent failures** — steps that reported success while doing nothing, or while acting on the wrong element. Four separate commands were quietly discarding a parameter, taps could land on the soft keyboard and report success, and text could be typed into a field the flow never named. Alongside those: dark-mode control, a device-free `lint` command, and per-step latency in the report.

### Added
- **Dark mode control** — `setDarkMode`, `toggleDarkMode`, `assertDarkMode` and `assertLightMode`. Dark-mode bugs are visual and pair naturally with `assertScreenshot`, but there was no way to put a device into a known appearance or assert the one it is in. Android uses `cmd uimode night`; iOS simulators use `simctl ui appearance` on both the WDA and DeviceLab iOS drivers.
  ```yaml
  - setDarkMode: dark      # or: light, or {enabled: true}
  - assertDarkMode
  - toggleDarkMode
  - assertLightMode
  ```
  Physical iOS devices and web return an explicit error rather than a silent no-op — iOS exposes no appearance hook outside the simulator, and web dark mode is a different mechanism (CDP `prefers-color-scheme`).
- **`lint` subcommand** — parse flow files with the runner's own parser and report syntax errors without a device. Anything that would abort a run at startup is caught in milliseconds. Non-zero exit on failure, so it drops straight into a CI step.
  ```bash
  maestro-runner lint flows/
  ```
- **`hierarchy --screenshot <path>`** — capture a screenshot from the same session that produced the tree. Two separate invocations pay driver startup twice and can straddle a UI change, leaving a tree and an image that disagree about what was on screen.
- **Per-step latency in `report.json`** — each flow now carries `stepLatency` with `p50`/`p95`/`max`/`mean` and the slowest command type. A wall-clock total hides the shape of a slowdown; percentiles separate "one command became pathological" from "everything drifted", and CI can gate on them.
- **`point:` on `swipe: from:`** — choose where inside a scrollable the gesture starts. Independent of `distance:`, so a point re-aims a swipe without lengthening it.
  ```yaml
  - swipe:
      from: {id: editor-input, point: "20%, 50%"}
      direction: DOWN
      distance: 0.4
  ```

### Fixed
- **`assertScreenshot` reported "100.00% match is below threshold 100.00%"** — `%.2f` rounded 99.9967% up, so a genuine few-pixel difference read like a runner bug. The message now reports the differing/total pixel counts and widens precision until match and threshold no longer print identically: `99.997% match (threshold: 100.000%, 1 of 30000 pixels differ)`. No epsilon was added — `thresholdPercentage: 100` means zero differing pixels, matching Maestro, and exact matches already returned exactly 100 ([#138](https://github.com/devicelab-dev/maestro-runner/issues/138)).
- **`cropOn` crops changed size between runs** — origin and size were truncated independently, so with a driver that halves the screenshot an element of height 131 cropped to 65 at y=100 and 66 at y=101. The comparison then rejected the pair on size before looking at a pixel. Rounding origin and size separately makes crop dimensions depend only on the element's size. Stale `_diff.png` files are also removed on a size mismatch — previously the "check the diff image" hint pointed at an artifact from an earlier run that looked identical to the capture ([#138](https://github.com/devicelab-dev/maestro-runner/issues/138)).
- **Taps could land on the soft keyboard and report success** — the occlusion guard only ran when the *previous* step was an input step, so a keyboard raised by an `autoFocus` field or left up across navigation was never checked. DeviceLab also allowed a 50px margin below the reported keyboard top, but the IME consumes touches across its whole touchable region — the suggestion strip included. Measured on a Pixel 4a: the region starts at y=1428, a tap at y=1439 was swallowed while one at y=1414 focused the field. uiautomator2 never had that margin, which is why the failure was DeviceLab-only. Such taps now fail with the actionable `hideKeyboard` hint ([#139](https://github.com/devicelab-dev/maestro-runner/issues/139)).
- **`point:` was silently ignored on `doubleTapOn` and `longPressOn`** — the parser filled it, then every driver tapped the element's centre and discarded it. It matters most on a text editor: the centre is often blank space past the end of the content, and double-tapping blank space selects no word and opens no context menu. Fixed on all four drivers — Android verified on RNTester (a field whose text ends before the centre failed 3/3 and passes 3/3 aimed at `point: "10%, 50%"`), iOS verified on a simulator ([#140](https://github.com/devicelab-dev/maestro-runner/issues/140)).
- **`distance:` was ignored on `swipe: from:`** — honoured only for screen swipes, while the element branch always travelled the anchor's own size. Scrolling from a small anchor moved almost nothing: a 77px input produced a ~76px drag and no scroll at all ([#141](https://github.com/devicelab-dev/maestro-runner/issues/141)).
- **DeviceLab swipes scrolled a different distance on every run** — `adb shell input swipe` always lifts the pointer at speed, so the view flings, and fling momentum comes from event timings that shift with machine load. Measured spread over identical runs: 114px at the 300ms default, 22px at `duration: 1200`, still 14px at 6000ms. Swipes now go through the on-device agent, which spends the touch slop up front and holds the pointer still before lifting. Measured over 4 runs: 1053/991/1029/1055 via adb (64px spread) against 870 every time via the agent. ADB remains the fallback when the agent is unreachable ([#141](https://github.com/devicelab-dev/maestro-runner/issues/141)).
- **iOS `inputText` could type into the wrong element and report success** — the drivers tapped to focus and typed immediately with nothing checking the text arrived, the iOS shape of the keyPress misdirection above. Verifying focus up front is impossible — the iOS runner never populates `focused` in its snapshot (confirmed on a simulator). devicelab_ios now re-reads the target and checks its value moved; WDA now fails when nothing ever takes keyboard focus instead of sending keys anyway. Both are best-effort: with no target to re-read, verification stays silent rather than inventing a failure.
- **`copyTextFrom` returned empty for DeviceLab cached elements** — `Element.Attribute()` dereferenced a nil HTTP client for elements resolved from a hierarchy snapshot, which could crash the runner, and there was no fallback to the accessibility label the snapshot already carries.
- **CI had been red since 2026-07-21** — two `ineffassign` findings failed every lint run, gating Build and Release the whole time. golangci-lint is now pinned rather than tracking `latest`, which would have turned the build red on 61 pre-existing findings the moment it rolled to v2.

### Changed
- **Taps on keyboard-covered elements now fail** instead of landing on the keyboard. This is the intended fix, but it can surface new failures in flows that were quietly tapping the wrong thing — add `- hideKeyboard` or scroll the field into view.
- **DeviceLab swipes scroll further** than before, because less travel is lost to touch slop and the pacing is accurate. Re-record screenshot baselines taken after a swipe.
- **The bundled Android agent APK changed.** A runner-only update will not deliver the deterministic-swipe fix.

### Contributors

[@kacperzolkiewski](https://github.com/kacperzolkiewski)
1. `assertScreenshot` reporting "100.00% match is below threshold 100.00%", and `cropOn` crops differing by a pixel between runs ([#138](https://github.com/devicelab-dev/maestro-runner/issues/138))
2. `inputText` with `keyPress: true` entering partial or wrong text on Android ([#139](https://github.com/devicelab-dev/maestro-runner/issues/139))
3. `doubleTapOn` not opening the text-selection context menu ([#140](https://github.com/devicelab-dev/maestro-runner/issues/140))
4. `swipe` not scrolling reliably in a React Native input, especially on CI ([#141](https://github.com/devicelab-dev/maestro-runner/issues/141))

## [1.1.22] - 2026-07-31

The headline is the community-contributed **`hierarchy` subcommand** — dump the on-device view hierarchy, normalized to one JSON tree across every driver — and **`addMedia` working on all platforms**, including real iOS devices via on-device PhotoKit (a capability beyond stock Maestro). Alongside them: a `swipe` distance parameter, deeper iOS snapshots for React Native trees, and a batch of correctness fixes — escaped-metacharacter `text:` selectors, `${VAR}` expansion in device-control steps, `#`/Shift typing on DeviceLab Android, DeviceLab iOS `clearState`, and transient WebView/CDP retries.

### Added
- **`hierarchy` subcommand** — dump the current on-device view hierarchy for selector discovery and debugging. Drivers return platform-specific formats (Android UIAutomator XML, iOS WDA XML, DeviceLab flat-JSON); the command normalizes all of them to one consistent JSON tree, so output is stable and diffable across drivers. `--compact` prints a flat, greppable one-line-per-element listing; `--find <substr>` filters to elements whose type/id/text match; element states surface as `[disabled]`/`[checked]`/`[selected]`/`[focused]`. Stdout carries only the hierarchy (driver setup goes to stderr), so it pipes cleanly into `jq` or a file.
  ```bash
  maestro-runner --device <id> hierarchy --compact --find login
  ```
  Contributed by [@zcsteele](https://github.com/zcsteele) ([#134](https://github.com/devicelab-dev/maestro-runner/pull/134)).
- **`addMedia` on every platform** — inject photos/videos into the device gallery before a flow. Reimplemented per platform, each device-validated: Android DeviceLab (on-device agent MediaStore insert, `IS_PENDING` scoped-storage flow), Android UIAutomator2 (adb push + `content scan_file` registration), iOS Simulator (`xcrun simctl addmedia`), and **iOS real device** (on-device PhotoKit `PHAssetCreationRequest`). Real-device iOS is not available in stock Maestro. The previous implementation fired a deprecated `MEDIA_SCANNER_SCAN_FILE` broadcast on a host path and reported success without adding anything.
  ```yaml
  - addMedia:
      - assets/photo.png
      - assets/clip.mp4
  ```
- **`swipe` distance parameter** — a direction swipe accepts `distance:` for a centered, fixed-length gesture instead of the default edge-to-edge travel. Mirrors Maestro #949.
  ```yaml
  - swipe:
      direction: UP
      distance: 0.4   # fraction of the screen (0-1), centered; default 0.5
  ```
- **Deeper iOS snapshots** — override XCTest's clipped snapshot request params (`maxDepth`/`maxChildren`, `snapshotKeyHonorModalViews=0`) so deep React Native trees and modal-obscured content are captured, fixing missing elements on RN-heavy screens.

### Fixed
- **Android: a `text:` selector escaping only metacharacters never matched** — `looksLikeRegex` skipped any backslash-escaped character when classifying a pattern, so an escape-only regex like `example\.com` or `\$0.00` was treated as a literal string and the backslashes were matched verbatim — it could only hit an element whose text literally contained a backslash. Upstream Maestro treats `text:` as always-regex, where `\.` / `\$` is the normal way to match a literal `.` / `$`. An escaped metacharacter now classifies the whole pattern as a regex (`textMatches`), fixed across all four matcher paths (UIAutomator2, DeviceLab, Appium, WDA). Reported by [@nixit28](https://github.com/nixit28) ([#136](https://github.com/devicelab-dev/maestro-runner/issues/136)).
- **`${VAR}` was not expanded in several device-control steps** — variable expansion runs off a per-step allowlist, and `setOrientation`, `setLocation`, `setClipboard`, `swipe`, `scroll`, and `openBrowser` were missing from it, so `setOrientation: ${ORIENT}` reached the driver as the literal `${ORIENT}` and failed with `invalid orientation`. Those steps now expand their value fields (both shorthand and long form, top-level and inside `runFlow`). Reported by [@nixit28](https://github.com/nixit28) ([#137](https://github.com/devicelab-dev/maestro-runner/issues/137)).
- **`addMedia:` bare-sequence lists failed to parse** — a `addMedia:` given a plain YAML sequence of paths failed to unmarshal. Reported by [@kacperzolkiewski](https://github.com/kacperzolkiewski) ([#131](https://github.com/devicelab-dev/maestro-runner/issues/131)).
- **DeviceLab Android: `#` and other Shift characters were dropped when typing** — `inputText` synthesized key events without honoring the shifted layout, so characters requiring Shift (`#`, `$`, `@`, …) never landed. Typing now goes through `KeyCharacterMap`, turning each character into the correct key-event sequence. Reported by [@kacperzolkiewski](https://github.com/kacperzolkiewski) ([#132](https://github.com/devicelab-dev/maestro-runner/issues/132), also [#135](https://github.com/devicelab-dev/maestro-runner/issues/135)).
- **DeviceLab iOS: `clearState` was a silent no-op** — `clearState` (and `launchApp` with `clearState: true`) claimed success without resetting the app. It now stages the app container, uninstalls, and reinstalls on the simulator so state is genuinely cleared.
- **Web: transient CDP execution-context errors during element finding are retried** — a Chrome DevTools "execution context was destroyed" error thrown mid-navigation no longer fails the step; the finder retries once the context settles.
- **`${VAR}` in `assertScreenshot` threshold and permission values** — `thresholdPercentage` and `launchApp` / `setPermissions` permission entries now expand variables, and `assertScreenshot` baseline/diff paths that escape the workspace are rejected.

### Contributors

[@zcsteele](https://github.com/zcsteele)
1. Contributed the `hierarchy` subcommand ([#134](https://github.com/devicelab-dev/maestro-runner/pull/134))

[@kacperzolkiewski](https://github.com/kacperzolkiewski)
1. Reported the `addMedia` parse error ([#131](https://github.com/devicelab-dev/maestro-runner/issues/131))
2. Reported `#`/Shift characters being dropped on DeviceLab Android ([#132](https://github.com/devicelab-dev/maestro-runner/issues/132))

[@nixit28](https://github.com/nixit28)
1. Reported escaped-metacharacter `text:` selectors never matching ([#136](https://github.com/devicelab-dev/maestro-runner/issues/136))
2. Reported `${VAR}` not expanding in `setOrientation` ([#137](https://github.com/devicelab-dev/maestro-runner/issues/137))

## [1.1.21] - 2026-07-28

The headline is **`assertScreenshot`** — visual regression testing with a highlighted diff image — contributed by the community. Alongside it: two regressions from v1.1.20 fixed (the keyboard-blocking guard on both Android drivers), a correctness fix where iOS `id:` + `text:` silently degraded to an OR, clearer failures when an app crashes mid-flow, correct WDA ports for legacy iOS UDIDs in parallel runs, and step-level `platform:` conditions.

### Added
- **`assertScreenshot` — visual regression testing** — compare the screen (or a cropped element) against a reference PNG, failing when the match falls below a threshold. On mismatch it writes a `*__diff.png` with the changed regions boxed in red. The reference is created automatically on first run, and `--update-screenshots` re-baselines intentionally. Built entirely on the Go standard library — no new dependencies.
  ```yaml
  - assertScreenshot:
      path: screenshots/login
      thresholdPercentage: 95
      cropOn:
        id: login-form
  ```
  Contributed by [@kacperzolkiewski](https://github.com/kacperzolkiewski) ([#126](https://github.com/devicelab-dev/maestro-runner/pull/126)).
- **Step-level `platform:` conditions** — a step can be restricted to one platform and is skipped (not failed) elsewhere, so a single flow can carry platform-specific steps.
  ```yaml
  - tapOn:
      text: "Allow"
      platform: ios
  ```
- **App crash / termination is reported as such** — on Android, when the app-under-test dies mid-flow (crash, native SIGSEGV/SIGABRT, ANR, or kill), a following step now fails with `app '<pkg>' is no longer running (crashed or was terminated during the flow)` — with the crash cause pulled from logcat when available — instead of a misleading `element not found: context deadline exceeded`. UIAutomator2 driver.
- **Flutter web `id:` selectors** — `findByID` now also matches `flt-semantics-identifier`, so a Maestro `id:` targets Flutter web widgets (Flutter renders a widget's `Semantics` identifier as that attribute). Mirrors Maestro #3323.

### Fixed
- **iOS: `id:` + `text:` together silently degraded to an OR** — `assertVisible`/`tapOn` given both an `id` and `text` did not require them on the same element: the WDA finder returned as soon as it found an element with the given id (never checking text), and only if the id matched nothing did it fall back to a text-contains-anywhere query that ignored the id. So a wrong `text:` value passed green against the right id'd element (masking wrong displayed values), and a substring text could match a different element entirely. A combined `id` + `text` selector now requires both on one element (the DeviceLab iOS driver already did this; the bug was WDA-only). Reported by [@ahabshamaa](https://github.com/ahabshamaa) ([#130](https://github.com/devicelab-dev/maestro-runner/issues/130)).
- **Regression (v1.1.20): keyboard-blocking guard falsely rejected a tappable element** — the guard added in v1.1.20 sampled element and keyboard geometry once, immediately after an input step. Windows using `SOFT_INPUT_ADJUST_RESIZE` (e.g. a plain `AlertDialog` whose body scrolls) relayout a few frames after the IME appears: the target reports covered bounds on the first frame, then the window shrinks and it rises above the keyboard. The single-shot check read the stale first frame and failed a perfectly tappable element (e.g. submitting a dialog via `tapOn: android:id/button1` right after `inputText`). The check now re-samples every 50 ms for up to 2 s and fails only on a *persistent* overlap, returning immediately once the element clears — no latency on the happy path. Fixed on the DeviceLab driver by [@MarioRial22](https://github.com/MarioRial22) ([#127](https://github.com/devicelab-dev/maestro-runner/pull/127)) and extended to the default UIAutomator2 driver, with the settle loop shared in `pkg/core` so the two can't drift.
- **iOS: `id:` matched by substring, resolving to the wrong element** — a literal `id:` selector matched an accessibility id by substring, so `id: enriched-text` could resolve to `set-enriched-text-button` (a superset) purely by match order. Both iOS drivers now prefer an exact `id` match, falling back to substring only when no exact match exists — preserving lenient partial-id matching while fixing the ambiguous case. Surfaced through `assertScreenshot`'s `cropOn`. Reported by [@kacperzolkiewski](https://github.com/kacperzolkiewski) ([#128](https://github.com/devicelab-dev/maestro-runner/issues/128)).
- **iOS: legacy 40-character UDIDs all collided on WDA port 8100** — `PortFromUDID` parsed the whole segment after the last hyphen as a `uint64`. A legacy 40-character UDID has no hyphen, so all 40 hex chars were parsed, overflowed `uint64`, and fell back to port 8100 for *every* such device — so two of them in parallel both forwarded 8100 and the second failed with "address already in use". The port is now derived from the last 12 hex characters; a standard UUID's final group is already 12 chars, so UUID-derived ports are unchanged. Reported by [@eatbob](https://github.com/eatbob) ([#129](https://github.com/devicelab-dev/maestro-runner/issues/129)).
- **DeviceLab: a stalled WebView devtools socket slowed every command** — `ensureWebViewConnection` runs on every command while the WebView isn't connected, and a connect against a stalled/unreachable devtools endpoint spends its full timeout (~20 s). A single flaky WebView therefore added ~20 s to every step. A failed connect now backs off (5 s per socket) so it can't keep re-slowing commands; the command falls through to native finding meanwhile. Mirrors Maestro MA-4119.
- **WDA: recover from a transient `kAXErrorInvalidUIElement`** — a page-source snapshot taken while the accessibility tree is mutating can fail with a transient `kAXErrorInvalidUIElement` (-25202) that clears on the next attempt. `Source()` now retries once before surfacing it, so assertions and diagnostics don't fail on a momentary tree mutation. Mirrors Maestro #3430.

### Contributors
Thanks to everyone who shaped this release.

**Code contributions:**
- [@kacperzolkiewski](https://github.com/kacperzolkiewski) — `assertScreenshot` visual regression command ([#126](https://github.com/devicelab-dev/maestro-runner/pull/126)), and reported the iOS substring-id bug ([#128](https://github.com/devicelab-dev/maestro-runner/issues/128))
- [@MarioRial22](https://github.com/MarioRial22) — keyboard-blocking settle fix on the DeviceLab driver ([#127](https://github.com/devicelab-dev/maestro-runner/pull/127))

**Reported by:**
- [@ahabshamaa](https://github.com/ahabshamaa) — iOS `id:` + `text:` OR-instead-of-AND ([#130](https://github.com/devicelab-dev/maestro-runner/issues/130))
- [@eatbob](https://github.com/eatbob) — legacy 40-char UDID WDA port collision ([#129](https://github.com/devicelab-dev/maestro-runner/issues/129))

## [1.1.20] - 2026-07-16

A reporter-driven correctness release with two themes. First, **`swipe` with a `from:`/selector anchor now works consistently across every driver** — it targets the element's bounds and honours `duration:` on Android (uiautomator2, DeviceLab), iOS (WDA, DeviceLab), Appium, and the browser, so slider/drag-handle gestures land instead of registering as a fast flick. Second, a batch of environment and cloud fixes from real-world runs: iOS builds work on Intel Macs, the flow parser stops choking on arrow-comment headers and bare `scroll`, Android WebView form fields actually receive typed text, and `--parallel` Appium sessions survive on cloud device farms.

### Fixed
- **`swipe: from: <selector>` ignored the anchor element and `duration:`** — a direction swipe anchored on an element routed through a fixed-speed helper that neither derived coordinates from the element's bounds nor threaded `duration:`, producing a fast flick that native drag targets (sliders, drag handles) discard. Selector-anchored swipes now derive start/end from the element bounds and honour `duration:` across all drivers: uiautomator2 and DeviceLab (Android), WDA and DeviceLab (iOS), Appium, and the browser (CDP). The Android drivers share one `pkg/core` helper (with screen-edge clamping), the browser interpolates the drag over the requested duration so JS drag handlers track the pointer, and an invalid `direction:` now fails the step instead of silently swiping up. Reported and fixed for uiautomator2 by [@jsonITP](https://github.com/jsonITP) ([#114](https://github.com/devicelab-dev/maestro-runner/issues/114), [#115](https://github.com/devicelab-dev/maestro-runner/pull/115)).
- **`**` was only recursive at the start of a flow pattern** — `matchPattern` treated `**` as recursive only when the pattern was exactly `**` or began `**/`; anything else (`tests/**/*.yaml`, `auth/**`) fell through to `filepath.Glob`, which matches `**` like a single `*`, so each extra `**` matched exactly one more directory level and flows nested deeper were silently skipped. `**` is now recursive anywhere in a pattern (matching bash `globstar`, `doublestar`, `minimatch`), with a wildcard prefix (`flows-*/**/*.yaml`) expanded via glob and a missing prefix directory treated as a silent no-match. Reported and fixed by [@jsonITP](https://github.com/jsonITP) ([#116](https://github.com/devicelab-dev/maestro-runner/pull/116)).
- **iOS: every WDA build and start failed on Intel Macs** — the `xcodebuild -destination` specifier interpolated Go's `runtime.GOARCH` (`amd64`), but xcodebuild's vocabulary for Intel is `x86_64`, so no simulator ever matched and both the WDA build and start failed with "Unable to find a device matching the provided destination specifier". Apple Silicon was unaffected only because `arm64` is spelled the same in both vocabularies. The arch name is now translated (`amd64` → `x86_64`) on both the WDA and DeviceLab iOS paths; the explicit `arch=` pin stays (it prevents an Xcode 26 dual-destination stall). Reported by [@porluz](https://github.com/porluz) ([#117](https://github.com/devicelab-dev/maestro-runner/issues/117)).
- **iOS: a fast-failing WDA start was misreported as "stalled" and blindly retried** — the WDA/DeviceLab startup watcher only monitored the log file for growth, so a process that printed an error and exited looked identical to a hang: it reported "xcodebuild stalled (no log output for 1m0s)" 60s later and retried 4 times (~7 minutes) while the real one-line error sat in the log from the first second. Startup now watches the process itself, surfaces the actual error and log tail immediately on a fast exit, recognizes deterministic `xcodebuild: error:` failures and skips the retry loop, and includes a log tail in genuine stall messages. Reported by [@porluz](https://github.com/porluz) ([#118](https://github.com/devicelab-dev/maestro-runner/issues/118)).
- **Flow header comment ending in `->` failed to parse** — the YAML document splitter treated any line ending in `|` or `>` as the start of a block scalar, including comments, so a header comment like `# navigation: Library ->` flipped the splitter into multiline mode, swallowed the `---` separator, and failed with `cannot unmarshal !!map into []yaml.Node`. The block-scalar heuristic now fires only when the line's last token is a bare block indicator, so comments and plain values ending in `>` parse fine. Reported by [@porluz](https://github.com/porluz) ([#119](https://github.com/devicelab-dev/maestro-runner/issues/119)).
- **Bare `- scroll` (no arguments) was rejected on iOS** — Maestro's `scroll` with no direction scrolls down, and the Android drivers defaulted accordingly, but the WDA and DeviceLab iOS drivers hit their `default:` case and failed with "Invalid scroll direction". The default is now normalized to `down` at parse time, so every driver sees a concrete direction. Reported by [@porluz](https://github.com/porluz) ([#120](https://github.com/devicelab-dev/maestro-runner/issues/120)).
- **`--parallel` device-shortage hint listed Android AVDs for iOS runs** — when `--platform ios --parallel N` couldn't find enough devices, the remediation hint suggested Android AVDs and `emulator`/`avdmanager` commands. iOS runs now get simulator guidance instead: available shut-down simulators, the `--auto-start-emulator` variant of the command, and per-simulator `xcrun simctl boot` commands. Reported by [@porluz](https://github.com/porluz) ([#121](https://github.com/devicelab-dev/maestro-runner/issues/121)).
- **Android: `inputText` silently no-op'd into WebView form fields** — on the Android drivers, `inputText` with no selector sent blind key events to whatever the OS considered focused; for a WebView DOM input the keystrokes never reached the page, but the step still reported success, so forms submitted blank. All three Android drivers (Appium, uiautomator2, DeviceLab) now prefer element-scoped typing into the focused element — which routes through accessibility `ACTION_SET_TEXT` and reaches the DOM input — and fall back to key events only when nothing has focus. The Appium driver additionally honours an inline selector on `inputText`. Reported by [@devrchoi](https://github.com/devrchoi) ([#122](https://github.com/devicelab-dev/maestro-runner/issues/122)).
- **Appium `--parallel`: cloud farms reaped pre-created sessions before their flow ran** — in `--parallel N` all N sessions are created serially before any flow runs, so the first session idled ~(N−1)×creation_time before its first command; on cloud farms (e.g. SauceLabs RDC, ~35–40s/session) that idle exceeded the server's `newCommandTimeout` at N≥3–4 and the session was reaped, failing the first flow with "invalid session id". Each already-created session is now kept warm with a lightweight ping (a session-scoped GET that resets `newCommandTimeout`) on a 20s ticker until session creation finishes and execution begins. (maestro-runner forwards the caps file's `newCommandTimeout` verbatim; the effective ceiling is the farm's, so removing the pre-creation idle is the real fix.) Reported by [@devrchoi](https://github.com/devrchoi) ([#124](https://github.com/devicelab-dev/maestro-runner/issues/124)).

### Contributors
Thanks to everyone who shaped this release.

**Code contributions:**
- [@jsonITP](https://github.com/jsonITP) — selector-anchored swipe on uiautomator2 ([#115](https://github.com/devicelab-dev/maestro-runner/pull/115), reported in [#114](https://github.com/devicelab-dev/maestro-runner/issues/114)) and recursive `**` glob anywhere in flow patterns ([#116](https://github.com/devicelab-dev/maestro-runner/pull/116))

**Reported by:**
- [@porluz](https://github.com/porluz) — Intel-Mac iOS destination arch ([#117](https://github.com/devicelab-dev/maestro-runner/issues/117)), blind WDA stall retries ([#118](https://github.com/devicelab-dev/maestro-runner/issues/118)), arrow-comment header parsing ([#119](https://github.com/devicelab-dev/maestro-runner/issues/119)), bare `scroll` default ([#120](https://github.com/devicelab-dev/maestro-runner/issues/120)), iOS `--parallel` hints ([#121](https://github.com/devicelab-dev/maestro-runner/issues/121))
- [@devrchoi](https://github.com/devrchoi) — Android WebView `inputText` ([#122](https://github.com/devicelab-dev/maestro-runner/issues/122)), Appium `--parallel` session keepalive ([#124](https://github.com/devicelab-dev/maestro-runner/issues/124))

## [1.1.19] - 2026-07-01

A reporter-driven follow-up focused on executor/`runScript` parity with Maestro and iOS simulator ergonomics. Headlines: `runScript`'s JavaScript environment now matches Maestro (env vars are scoped per script and undeclared variables read as `undefined` instead of throwing), `when:`/`while:` condition checks resolve **fast by default** instead of blocking on the 7s optional-find timeout, and `--auto-start-emulator` finally works for iOS simulators. Plus an iOS runner build-cache correctness fix.

### Fixed
- **`runScript` env leaked across scripts; optional vars threw `ReferenceError`** — `runScript` env vars were applied as sticky globals that were never cleared, so a value set in one script bled into the next; and referencing an env var that wasn't provided this run threw `ReferenceError: X is not defined`. Env is now scoped to the single script run and restored afterward, and undeclared identifiers evaluate to `undefined` (matching Maestro's GraalJS behavior), so `someVar || default` and `typeof someVar` work for optional env vars. Real globals and the script's own declarations are untouched. Reported by [@rafaelnobrekz](https://github.com/rafaelnobrekz) ([#109](https://github.com/devicelab-dev/maestro-runner/issues/109)).
- **`--auto-start-emulator` errored for iOS simulators** — the iOS WDA pre-check decided simulator-vs-real-device before any simulator was started and didn't account for `--auto-start-emulator`, so `--platform ios --parallel 2 --auto-start-emulator` exited demanding `--team-id` before the (working) auto-start path could boot the simulators. `--auto-start-emulator` and `--start-simulator` now count as simulator targets on iOS (a real device can't be auto-created), so neither requires `--team-id` or `--app-file`. Reported by [@rafaelnobrekz](https://github.com/rafaelnobrekz) ([#111](https://github.com/devicelab-dev/maestro-runner/issues/111)).
- **DeviceLab iOS runner build cache could serve a stale build** — the cache keyed on the simulator iOS version alone, so a release shipping updated runner sources into the same `sim-ios<ver>` slot would reuse the previous build. The cache key now also includes a content hash of the vendored runner source, so it invalidates exactly when the runner changes and is reused otherwise.

### Changed
- **`when:`/`while:` condition checks are fast by default** — a `runFlow` `when:` (or `repeat` `while:`) condition with no explicit timeout fell through to the driver's 7s optional-find timeout, so every unmet condition blocked ~7s (a flow with several optional `when:` branches paid 7s each). These checks now use a short default timeout (1000ms); a present element still resolves immediately, only an unmet condition is bounded. Tunable globally with `--condition-timeout` (env `MAESTRO_CONDITION_TIMEOUT`) and still overridable per condition with `timeout:`. Reported by [@rafaelnobrekz](https://github.com/rafaelnobrekz) ([#110](https://github.com/devicelab-dev/maestro-runner/issues/110)).
- **Faster cold DeviceLab iOS runner builds** — the runner now builds against the concrete booted simulator (`-destination platform=iOS Simulator,id=<udid>`) instead of a generic destination, so `xcodebuild` skips re-planning an abstract device.

### Contributors
Thanks to everyone who reported issues that shaped this release:
- [@rafaelnobrekz](https://github.com/rafaelnobrekz) — `runScript` env scope + undeclared vars ([#109](https://github.com/devicelab-dev/maestro-runner/issues/109)), fast `when:`/`while:` condition checks ([#110](https://github.com/devicelab-dev/maestro-runner/issues/110)), iOS `--auto-start-emulator` ([#111](https://github.com/devicelab-dev/maestro-runner/issues/111))

## [1.1.18] - 2026-06-24

A reporter-driven correctness release. The headline theme is **tap and scroll geometry on Android** — taps and `scrollUntilVisible` no longer treat on-screen elements near the bottom edge (or with a momentarily inverted first-frame rect) as off-screen, so bottom-anchored buttons, tall-dialog actions, and below-the-fold list items resolve reliably. Alongside that: the **"Update available" banner now prints a working install URL**, iOS real-device permission dialogs arm correctly when `launchApp` lives in `onFlowStart`/`runFlow`, variable interpolation works in `repeat` `while:` conditions and `runScript` env, WDA failures surface the closest on-screen texts, and JUnit reports keep flow subdirectories in the `file` property.

### Fixed
- **Update banner printed a 404 install URL** — the "Update available" notice told users to run `curl ... https://open.devicelab.dev/maestro-runner/install`, but the path segments were swapped and that URL 404s. It now points at the working `https://open.devicelab.dev/install/maestro-runner`. Reported by [@George-Anton-Tarazi](https://github.com/George-Anton-Tarazi) ([#102](https://github.com/devicelab-dev/maestro-runner/issues/102)).
- **Android: taps rejected near the bottom edge of the display** — `boundsTappable` compared full-display element bounds against the on-device-reported *usable* height (e.g. `1080x2204` on a `2340`-tall screen), so `AlertDialog` buttons in tall dialogs and bottom-anchored FABs became untappable on the DeviceLab driver even though UIAutomator2 tapped them fine. Taps are now validated against the *physical* display size (`wm size`, cached), matching the coordinate space the accessibility hierarchy produces. Reported and fixed by [@MarioRial22](https://github.com/MarioRial22) ([#100](https://github.com/devicelab-dev/maestro-runner/issues/100), [#101](https://github.com/devicelab-dev/maestro-runner/issues/101)).
- **Android: `scrollUntilVisible` looped on elements already on screen** — `isElementOnScreen` used the usable height while element bounds are in full-display coords, so an item in the bottom system-bar band (e.g. the last nav-drawer item) was treated as off-screen and the scroll loop ran to its cap on a visible element. It now validates against the physical display, same as the tap guard.
- **Android: `scrollUntilVisible` short-circuited on a malformed rect** — `isElementOnScreen` rejected only zero-area bounds, not negative ones, so a clipped below-the-fold child reported with `top > bottom` (a negative-height rect) was accepted as "on screen" and the scroll never happened. Both the DeviceLab and UIAutomator2 drivers now treat non-positive width/height as off-screen, mirroring the tap-side guard.
- **Android: keyboard not dismissed when Appium `hide_keyboard` no-ops** — Appium's `/appium/device/hide_keyboard` returns success without closing the keyboard on some devices (notably several Samsung models), so the next coordinate tap hit the keyboard overlay. `hideKeyboard` now verifies via `dumpsys` and, only while the keyboard is confirmed still up, falls back to `KEYCODE_BACK` (gated so it can't trigger a stray back-navigation). Reported by [@satishs22](https://github.com/satishs22) ([#42](https://github.com/devicelab-dev/maestro-runner/issues/42)).
- **iOS real device: permission dialogs not armed from `onFlowStart`/`runFlow` `launchApp`** — `PrepareForFlow` scanned only the main flow body, so a `launchApp` with permissions declared in `onFlowStart` or a `runFlow` subflow never armed `defaultAlertAction` on a real device; system permission dialogs weren't auto-accepted and could wedge the device (diverging from the simulator). It now scans a flattened, execution-ordered view (`onFlowStart` + body, with `runFlow` subflows expanded and cycle-guarded), and warns when a real-device launch declares unsupported mixed permissions. Reported by [@seanadkinson](https://github.com/seanadkinson) ([#108](https://github.com/devicelab-dev/maestro-runner/issues/108)).
- **Variable interpolation in `repeat` `while:` conditions and `runScript` env** — `${output.*}`/`${VAR}` in a `repeat` `while:` selector are now expanded each iteration, and `runScript` env values are expanded before the script runs (matching `defineVariables`/`runFlow` and vanilla Maestro). `repeat` `times` and retry `maxRetries` now reject non-numeric values instead of silently defaulting to zero. Reported by [@pk1m](https://github.com/pk1m) ([#97](https://github.com/devicelab-dev/maestro-runner/issues/97)) and [@rafaelnobrekz](https://github.com/rafaelnobrekz) ([#107](https://github.com/devicelab-dev/maestro-runner/issues/107)).
- **WDA: surface closest on-screen texts on a missing text selector** — when a text selector isn't found, the page-source path now appends the closest on-screen texts (Dice-bigram ranked, quoted so PUA/invisible glyphs are visible) instead of masking the page-source error behind the WDA predicate error. Text matching also NFC-normalizes both sides so composed/decomposed accents match. Reported by [@HugoGresse](https://github.com/HugoGresse) ([#89](https://github.com/devicelab-dev/maestro-runner/issues/89)).
- **JUnit report flattened flow subdirectories** — the `file` property used `filepath.Base(SourceFile)`, collapsing e.g. `authentication/flow.yaml` to `flow.yaml` and breaking CI tools that locate the source by path. It is now reported relative to the working directory, preserving subdirectories. Reported by [@ceopaludetto](https://github.com/ceopaludetto) ([#96](https://github.com/devicelab-dev/maestro-runner/issues/96)).

### Changed
- **CI hardening** — migrated the deprecated `nhooyr.io/websocket` to `github.com/coder/websocket` (drop-in), cleared `golangci-lint` findings (`errcheck`, `gosimple`, `staticcheck`), and stabilized the headless Chromium browser tests on GitHub runners (disable the setuid sandbox under CI). No user-facing behavior change.

### Contributors
Thanks to everyone who shaped this release.

**Code contributions:**
- [@MarioRial22](https://github.com/MarioRial22) — Android tap validation against the physical display ([#101](https://github.com/devicelab-dev/maestro-runner/pull/101), reported in [#100](https://github.com/devicelab-dev/maestro-runner/issues/100)), `scrollUntilVisible` malformed-rect rejection ([#103](https://github.com/devicelab-dev/maestro-runner/pull/103)), and CI lint + browser-test stabilization ([#104](https://github.com/devicelab-dev/maestro-runner/pull/104))

**Reported by:**
- [@George-Anton-Tarazi](https://github.com/George-Anton-Tarazi) — broken update banner install URL ([#102](https://github.com/devicelab-dev/maestro-runner/issues/102))
- [@seanadkinson](https://github.com/seanadkinson) — iOS real-device permission dialogs from `onFlowStart`/`runFlow` ([#108](https://github.com/devicelab-dev/maestro-runner/issues/108))
- [@satishs22](https://github.com/satishs22) — Android keyboard dismissal ([#42](https://github.com/devicelab-dev/maestro-runner/issues/42))
- [@HugoGresse](https://github.com/HugoGresse) — WDA closest on-screen texts ([#89](https://github.com/devicelab-dev/maestro-runner/issues/89))
- [@pk1m](https://github.com/pk1m) — `repeat` `while:` interpolation ([#97](https://github.com/devicelab-dev/maestro-runner/issues/97))
- [@rafaelnobrekz](https://github.com/rafaelnobrekz) — `runScript` env interpolation ([#107](https://github.com/devicelab-dev/maestro-runner/issues/107))
- [@ceopaludetto](https://github.com/ceopaludetto) — JUnit subdirectory paths ([#96](https://github.com/devicelab-dev/maestro-runner/issues/96))

## [1.1.17] - 2026-06-12

A reporter-driven reliability release centred on Android tap/find correctness, plus a new Appium session-export hook. Headlines: elements living in a **separate window** — `AlertDialog`s, runtime-permission prompts, drawers, and Material dropdown/spinner popups — are now found instead of reported missing; taps can no longer fire **off-screen** from a malformed first-frame rect; the Android lazy tap-retry is **disabled by default** (it could re-tap across a navigation boundary onto the next screen); and live Appium sessions can be published to a well-known file for external tools.

### Added
- **`--appium-session-file <path>`** (env `MAESTRO_APPIUM_SESSION_FILE`) — publishes the live Appium session(s) (`sessionId` + `appiumUrl` per device) to a single JSON file so external tools can attach without polling report artifacts. Off by default. One entry per device (parallel runs share one file, no clobbering), new-session-per-flow updates in place, and the file is rewritten atomically (temp + rename) so readers never see a partial file. Requested by [@ssharma007-dev](https://github.com/ssharma007-dev) ([#91](https://github.com/devicelab-dev/maestro-runner/issues/91)).
  ```bash
  maestro-runner --driver appium --appium-session-file /tmp/sessions.json test flows/
  ```

### Fixed
- **DeviceLab Android: find elements inside dialogs / permission prompts / drawers** — the on-device agent searched only the focused window, so a control rendered in a separate accessibility window (e.g. an `AlertDialog`'s **OK**/**Discard** button, a runtime-permission prompt, or a drawer) was reported "not found" even though it was on screen. The agent now searches every window (topmost first) when the focused window misses. Bundled agent APK refreshed. Reported by [@simon-kuzin](https://github.com/simon-kuzin) ([#90](https://github.com/devicelab-dev/maestro-runner/issues/90)).
- **uiautomator2: dropdown / spinner popup items not in the hierarchy** — the default driver only exposed the focused window, so items in a Material `ExposedDropdownMenu`, a `Spinner`, or any `ListPopupWindow` (and `AlertDialog`s / permission prompts) were invisible and `tapOn` failed with "no such element" even with the popup on screen. maestro-runner now enables the server's `enableMultiWindows` setting, matching stock Maestro's all-windows traversal. Reported by [@ConorGarry](https://github.com/ConorGarry) ([#93](https://github.com/devicelab-dev/maestro-runner/issues/93)).
- **DeviceLab Android: off-screen tap from a malformed first-frame rect** — `FindAndClick` took its tap point from whatever rect the find returned; a just-opened bottom sheet's first laid-out frame could yield a clipped rect (top > bottom, negative height) or one translated below the viewport, so the tap fired off-screen and was lost, desyncing the flow. The tap path now rejects a non-positive-width/height or off-screen-centre rect and keeps polling for a settled frame (mirroring the assert-side viewport check). Reported by [@laiskajoonas](https://github.com/laiskajoonas) ([#94](https://github.com/devicelab-dev/maestro-runner/issues/94)).

### Changed
- **DeviceLab Android: lazy tap-retry disabled by default** — the lazy retry re-issued a tap when "the tree hash was unchanged since the tap and the target was still findable", treating that as "the tap had no effect". That predicate cannot distinguish a dropped tap from a successful one whose effect is async (submit-then-navigate) or that merely disables the source button, so it could re-issue a tap across a navigation boundary and land on the next screen's CTA. It is now off by default; opt back in with `MAESTRO_DEVICELAB_LAZY_RETRY=1`. Reported by [@laiskajoonas](https://github.com/laiskajoonas) ([#95](https://github.com/devicelab-dev/maestro-runner/issues/95)).

## [1.1.16] - 2026-05-31

Another reporter-driven reliability + parity release, with a notable new capability: an **experimental native iOS DeviceLab driver**. Headlines: `takeScreenshot` gains Maestro-compatible `cropOn` cropping across every driver, a new `--artifacts` flag controls when screenshots/hierarchy are captured, `setLocation` now works on iOS simulators, Android DeviceLab tap reliability on React Native navigation jumped from ~20/38 to 37/38 on the React Navigation example suite, and the iOS startup path is far more resilient under CI load.

### Added
- **`takeScreenshot` `cropOn` selector (all drivers)** — pass a selector under `cropOn` to crop the screenshot to the matched element's bounds instead of the whole screen. Same YAML shape as Maestro, so existing flows are portable. Element bounds are scaled to the captured image resolution (e.g. the DeviceLab Android agent downscales frames) before cropping, and the input image format is preserved. Reported by [@TheUltDev](https://github.com/TheUltDev) ([#88](https://github.com/devicelab-dev/maestro-runner/issues/88)).
  ```yaml
  - takeScreenshot:
      path: "login-button"
      cropOn:
        id: "login-button"
  ```
- **`--artifacts {always|on-failure|never}` flag** — controls when per-step screenshots and the UI hierarchy are captured. `on-failure` (default) keeps the previous behaviour; `always` captures before/after every step for visual debugging; `never` disables capture for the fastest, smallest reports.
- **iOS DeviceLab driver (experimental)** — a native XCUITest-based iOS driver, invoked with `--driver devicelab --platform ios`. The runner is vendored as source and built with Xcode on first run (cached per iOS version/device type afterwards), mirroring WDA. Passes the TestHive auth suite; still maturing versus WDA on complex React Native navigation, so **WDA remains the default and recommended iOS driver**.
- **`setLocation` on iOS simulators** — routes through `xcrun simctl location <udid> set <lat>,<lon>` (the same mechanism Maestro uses), on both the WDA and DeviceLab iOS drivers. Real iOS devices return an explicit "unsupported" error (Apple exposes no public GPS-override API for physical devices). Reported by [@HugoGresse](https://github.com/HugoGresse) ([#82](https://github.com/devicelab-dev/maestro-runner/issues/82)).
- **`--android-tcp-forward` flag** — forces TCP-to-TCP `adb forward` for the Android drivers, for sandboxed environments that block `localfilesystem:`/`localabstract:` forwards. Auto-enabled when `$DEVICEFARM_DEVICE_UDID` is present, fixing "server not ready" failures on AWS Device Farm. Reported by [@pk1m](https://github.com/pk1m) ([#83](https://github.com/devicelab-dev/maestro-runner/issues/83)).

### Changed
- **Android DeviceLab tap reliability on React Native navigation** — pre-tap settle is now applied to *all* tap selectors (ID-based taps used to bypass the settle path and could fire at mid-animation/off-screen bounds), plus a lazy-retry on `assertVisible`/`inputText` that re-issues a tap when the prior tap clearly had no effect. Took the React Navigation example E2E suite from ~20/38 to a steady 37/38.
- **Lazy-retry gated on tree-hash unchanged** — the lazy-retry now skips when the screen changed since the tap (e.g. a failed-login error rendering), eliminating a wasted retry window on flows whose tapped control legitimately persists. Cuts ~2s off negative-path flows (TestHive Invalid Password 9.5s → 7.4s) with no loss of the navigation reliability gains (37/38 unchanged).
- **iOS startup resilience under CI** — startup timeout raised to 600s and the simulator is now shutdown/booted between retry attempts to clear a wedged CoreSimulator daemon; both WDA and the iOS DeviceLab driver gained stall-detection that auto-retries a hung `xcodebuild` instead of waiting out the full timeout.
- **Appium honours user-set `appium:autoLaunch`** — the driver only forces `autoLaunch=false` when the caller hasn't specified it, so launch-time capabilities like `appium:processArguments` (e.g. `DYLD_INSERT_LIBRARIES` for Applitools NML) take effect again. Reported by [@kavithamahesh](https://github.com/kavithamahesh) ([#86](https://github.com/devicelab-dev/maestro-runner/issues/86)).
- **iOS alert handling default** — `alertAction` now defaults to empty (was implicitly "accept"); flows that don't configure permissions keep in-app alerts interactable, while explicit permission config still auto-accepts. Reported by [@j-ezeh](https://github.com/j-ezeh) ([#64](https://github.com/devicelab-dev/maestro-runner/issues/64)).
- **Appium driver is friendlier to locked-down hosts** (e.g. Sauce Labs) where local filesystem/port access is restricted.

### Fixed
- **Android file-picker taps (API 31+)** — the bundled DeviceLab agent was refreshed so the brief DOWN→UP touch duration is applied on all API levels, restoring the non-zero touch needed to dispatch open-document intents from `RecyclerView` file-picker items on Android 12+. Reported by [@LandonPatmore](https://github.com/LandonPatmore) ([#87](https://github.com/devicelab-dev/maestro-runner/issues/87)).
- **Android DeviceLab `displayed=false` filtering** — elements reported as not-visible-to-user are now skipped to match Maestro's pass-through behaviour (fixes false "element exists but is not visible" and material-top-tabs cases).
- **Case-insensitive regex selectors over-escaped** — `text: '.*For You.*'` was being treated as a literal string; regex metacharacters are no longer escaped in the `textMatches`/`descriptionMatches` fallback.

### Contributors
Thanks to everyone who reported issues that shaped this release:
- [@TheUltDev](https://github.com/TheUltDev) — `takeScreenshot` `cropOn` ([#88](https://github.com/devicelab-dev/maestro-runner/issues/88))
- [@HugoGresse](https://github.com/HugoGresse) — iOS `setLocation` ([#82](https://github.com/devicelab-dev/maestro-runner/issues/82))
- [@LandonPatmore](https://github.com/LandonPatmore) — Android file-picker taps ([#87](https://github.com/devicelab-dev/maestro-runner/issues/87))
- [@kavithamahesh](https://github.com/kavithamahesh) — Appium `processArguments` ([#86](https://github.com/devicelab-dev/maestro-runner/issues/86))
- [@pk1m](https://github.com/pk1m) — AWS Device Farm support ([#83](https://github.com/devicelab-dev/maestro-runner/issues/83))
- [@j-ezeh](https://github.com/j-ezeh) — iOS alert handling ([#64](https://github.com/devicelab-dev/maestro-runner/issues/64))

## [1.1.15] - 2026-05-19

A broad reliability + ergonomics release driven mostly by real-user reports across iOS, Android, Flutter and web. Highlights: assertVisible now recognises React Native container testIDs on iOS, Android scroll is rewired to `adb input swipe` for cross-skin reliability (OneUI in particular), `waitForAnimationToEnd` actually polls instead of returning 0 ms, web tap is gated by a Playwright-style actionability check, and browser console errors auto-surface in the flow report.

### Added
- **Web actionability gate before `tapOn` / `doubleTapOn` / `longPressOn` / `inputText`** — Playwright-style auto-wait MVP. After find-element and before dispatch, the runner now waits up to 2 s polling at 50 ms for the element to be enabled in three orthogonal senses: `HTMLElement.disabled !== true`, `aria-disabled !== "true"`, and `pointer-events !== "none"`. (Visibility is enforced upstream by the finder cascade — see the `findByAXTree` notes below.) Catches the common "looks tappable, isn't yet" flakes in modals, multi-step forms, and submit buttons that flip enabled on `change`. Stable-bounding-box polling is the next slice. When the gate times out, the error message now reports the specific rejection reason (e.g. `last rejection: pointer-events-none`).
- **Web: browser console errors + uncaught JS exceptions auto-surface in the flow report** — the CDP driver was already capturing `console.log/warn/error/info` and `Runtime.exceptionThrown` events, but they were only visible if the flow explicitly called `getConsoleLogs` / `assertNoJSErrors`. Now every flow gets a collapsed "Browser console" section in `report.html` (and a `consoleLogs` array in the per-flow JSON) with counts, colour coding, and full entries. Mobile drivers are unaffected.
- **Web: `failOnConsoleError` flow config** — opt-in stricter mode that fails the flow when any captured console error (or uncaught exception) fires during the run. Off by default.
- **`--user-data-dir` flag for persistent Chrome profile** (`MAESTRO_USER_DATA_DIR`) — reuse cookies, localStorage, sessionStorage, and installed extensions across runs. Speeds up auth-heavy CI suites (log in once, reuse across flows) and supports flows that depend on installed extensions. Default unset → existing ephemeral-profile behaviour.
- **`--env-file` flag for `.env`-style environment loading** — loads `KEY=VALUE` pairs (with single/double quoting, `#` comments, blank-line skipping) into the flow runtime. Slots between workspace `Env:` block and `-e CLI` overrides, so precedence is workspace < env-file < `-e`. Lets CI keep secrets out of flow YAML.
- **`--driver-start-timeout <seconds>` flag** (`MAESTRO_DRIVER_START_TIMEOUT`) — overrides the 30 s hard-coded driver-start timeout for UIA2 / DeviceLab Android drivers. AWS Device Farm low-end Samsung devices take ~60–80 s for cold-path APK install + dex2oat + JVM warmup; the runner force-stopped them at +30 s every time. Default 0 keeps the existing 30 s behaviour. Reported by [@pk1m](https://github.com/pk1m) ([#76](https://github.com/devicelab-dev/maestro-runner/issues/76)).
- **`runFlow` with `when:` gets an `else:` branch** (parity fix) — three interchangeable YAML shapes (else as file, else as inline `commands:`, else inheriting parent file). Cleans up branching auth setups (run sign-in if not logged in, otherwise run the signed-in path) without a second top-level conditional.
- **`tapOn` / `longPressOn` / `tapOnPoint` accept `duration:` (ms)** (parity fix) — routes through each driver's long-press path. `tapOn.longPress: true` now works on UIA2 / DeviceLab / Appium too (was WDA-only), defaulting to 1000 ms. `longPressOn.duration` is also configurable (was hardcoded 1 s).
- **`openNotifications` step (Android)** (parity fix) — pulls down the notification shade via `cmd statusbar expand-notifications`. Dispatched by UIA2 + DeviceLab; no-op on iOS.
- **`removeMedia` step (Android)** (parity fix) — clears the MediaStore index for deterministic test setup. Symmetric with `addMedia`. Tries the modular provider first, falls back to legacy.
- **`scrollUntilVisible.direction` and `setAirplaneMode.enabled` support `${VAR}` interpolation** (parity fix) — values resolve at execute time, so the same flow YAML works across environments.
- **Pre-flight warning when `--app-file` looks like a Flutter debug build** — scans the `.app` bundle for `Frameworks/App.framework/flutter_assets/kernel_blob.bin` (the Dart kernel snapshot, present in debug, absent in release/profile AOT). Prints a yellow startup warning pointing at `flutter build ios --release/--profile`. Advisory only — unusual setups with a live `flutter run` daemon reachable from the test host can still succeed.
- **WDA crash-loop circuit breaker** — when the same client connects + dies repeatedly with no productive request in between, the runner now bails with a clear error instead of letting the retry storm fill the logs. Drove this through a real iPad Flutter crash that previously surfaced as silent log flooding. Reported by [@divan](https://github.com/divan) ([#38](https://github.com/devicelab-dev/maestro-runner/issues/38)).

### Fixed
- **iOS `assertVisible` by `id` for React Native container testIDs** (parity fix) — `assertVisible: { id: ... }` failed against `<View testID="…">` containers on both iOS simulator and real device. WDA's page-source filter rejected any element XCUITest reports as `visible="false"`, including RN wrapper views that have no own visual content but host visible children. Maestro CLI never consults that attribute, so the same flow worked on CLI. Added a phased visibility check: prefer `visible="true"` matches; fall back to `visible="false"` candidates only when they host at least one visible descendant — recovers RN container testIDs while still rejecting hidden-but-still-mounted screens. When the rescue path matches, the step result records `matchNote` in `report.json` and the step message becomes `Element is visible (matched via visible descendant …)`. Reported by [@AlonG-Papaya](https://github.com/AlonG-Papaya) ([#80](https://github.com/devicelab-dev/maestro-runner/issues/80)).
- **Android `scroll` / `scrollUntilVisible` on Samsung OneUI** (parity fix) — three compounding bugs caused `scrollUntilVisible` to either short-circuit without scrolling or report `Element not found after 20 scrolls` while the viewport never moved:
  1. `scrollUntilVisible` declared success when the target only existed in the off-screen portion of the view hierarchy. Now verifies the matched element actually overlaps the viewport.
  2. Both Android drivers routed scroll through gesture APIs that silently no-op on several Android skins (`/appium/gestures/scroll` on OneUI for the `uiautomator2` driver; the on-device agent's MotionEvent injection with zero-ms duration and inverted direction for the `devicelab` driver). The default scroll backend is now `adb input swipe` for both drivers — the same OS-level path you'd get from an `adb shell input swipe` call by hand. The agent itself was also corrected — `scroll` now uses scroll semantics (direction = what gets revealed), `swipe` keeps touch semantics (direction = finger motion), and `speed <= 0` is clamped to 300 ms. Bundled APK rebuilt.
  3. Infrastructure errors during element lookup (dead session, connection refused) were silently counted as "not found yet" and made failures surface as `Element not found after 20 scrolls`. Real errors now propagate immediately.

  The old gesture path is still available per step for users who need it:
  ```yaml
  - scrollUntilVisible:
      element: { id: "give feedback" }
      direction: DOWN
      engine: agent      # opt out of the default adb swipe
  ```

  Verified on a Samsung Galaxy M16 (OneUI, Android 14). Reported by [@George-Anton-Tarazi](https://github.com/George-Anton-Tarazi) ([#81](https://github.com/devicelab-dev/maestro-runner/issues/81)), with prior investigation in [#28](https://github.com/devicelab-dev/maestro-runner/pull/28) by [@maggialejandro](https://github.com/maggialejandro).
- **`waitForAnimationToEnd` actually waits** (parity fix) — the UIA2 / DeviceLab / WDA implementations were stubs that returned success in 0 ms (and logged "WARNING: not fully implemented"), making the step a no-op gate. The configured `timeout:` field was parsed but discarded. The step now polls two consecutive screenshots, computes the fraction of differing pixels, returns success once ≤ 0.5 % differ (i.e. screen is static), and respects `timeout:` everywhere (default 15 s). On timeout it soft-returns success so a never-settling animation doesn't block the surrounding flow. Web CDP path now honours the user-supplied timeout instead of a hardcoded 10 s.
- **Silent wrong-element tap for lazy ListView items on Android Flutter** (parity fix) — `tapOn: { id: "X" }` against an item in a `ListView`'s cache-extent buffer (laid out but not in the visible viewport) silently dispatched a coordinate tap at the cache item's bounds, which often fell inside the status / nav-bar safe area on top of an unrelated widget. Tests "passed" against the wrong target. The Flutter VM service path now rejects taps whose target lies in the top 3 % status bar or bottom 5 % nav / gesture area (or fully off-screen) and returns a clear error pointing at `scrollUntilVisible` as the fix.
- **Duplicate console events in per-flow report** — when `cfg.URL` was set, the CDP driver pre-navigated to that URL during construction, so console events from that load fired *before* the user's flow started. The flow's first `launchApp` re-navigated to the same URL and fired the same events again, producing duplicates (8 entries for 4 distinct events in the verified repro). The runner now resets the console buffer at flow start; mobile / native drivers that don't implement the reset interface are unaffected.
- **Web `tapOn` resolving to non-Element nodes (#text, `<title>`)** — on SPAs that put route labels into `document.title` (e.g. saucedemo, demoblaze), the AX-tree finder's accessible-name search returned a backend handle for the document title; the actionability gate rejected it but the find cascade had already committed to that element. Same shape for accessible names derived from a single child text node (`<button>Back to products</button>`) — the AX tree returned the `#text` node, which Rod's `Click()` can't dispatch on. `findByAXTree` now (a) skips non-renderable tags (`<title>`, `<script>`, etc.) and (b) walks up to the parent Element when the resolved handle isn't itself an Element. Surfaced by saucedemo and demoblaze regression flows.

### Contributors
- [@AlonG-Papaya](https://github.com/AlonG-Papaya) — reported [#80](https://github.com/devicelab-dev/maestro-runner/issues/80) (iOS RN container testID)
- [@George-Anton-Tarazi](https://github.com/George-Anton-Tarazi) — reported [#81](https://github.com/devicelab-dev/maestro-runner/issues/81) (Android scroll on OneUI)
- [@maggialejandro](https://github.com/maggialejandro) — prior investigation of the Android scroll path in [#28](https://github.com/devicelab-dev/maestro-runner/pull/28)
- [@pk1m](https://github.com/pk1m) — reported [#76](https://github.com/devicelab-dev/maestro-runner/issues/76) (driver-start timeout on AWS Device Farm)
- [@divan](https://github.com/divan) — reported [#38](https://github.com/devicelab-dev/maestro-runner/issues/38) (Flutter debug build crash loop on iPad)

## [1.1.14] - 2026-05-12

This release closes out the Flutter Web testing story. v1.1.13 fixed the *finding* layer (selectors traverse same-origin iframes, `index` is a first-class web selector). v1.1.14 completes it: selectors also pierce open shadow roots, `tapOn` dispatches at correct top-frame viewport coordinates when the target lives inside an iframe (with hit-target verification), the same path extends to `doubleTapOn` / `longPressOn` / `scrollUntilVisible`, visibility checks intersect iframe content viewports, and `tapOn` handles Flutter Web's `<flutter-view>` pointer-router glass pane that consumes trusted events before any third-party listener can observe them. A real Flutter Web user — [@richjun](https://github.com/richjun) — drove most of this with two substantial PRs ([#73](https://github.com/devicelab-dev/maestro-runner/pull/73), [#74](https://github.com/devicelab-dev/maestro-runner/pull/74)) and two issue reports ([#71](https://github.com/devicelab-dev/maestro-runner/issues/71), [#72](https://github.com/devicelab-dev/maestro-runner/issues/72)).

### Added
- **Selectors pierce open shadow roots on web** — `text` / CSS / `id` / attribute /
  role finders, plus the visibility and wait helpers, now recurse through
  every same-origin `<iframe>` *and* every open `shadowRoot` reachable from
  them. Flutter Web mounts its accessibility tree inside an open shadow root
  attached to `<flt-glass-pane>`, so `tapOn: "Close"` against a Flutter Web
  semantics node now resolves to the actual element. Closed shadow roots
  remain unreachable (same constraint every WebDriver-class tool has — no
  fix possible without privileged access). Reported by
  [@richjun](https://github.com/richjun) ([#71](https://github.com/devicelab-dev/maestro-runner/issues/71)).
- **`tapOn text + index` enumerates across iframes / shadow roots** —
  completes the [#67](https://github.com/devicelab-dev/maestro-runner/issues/67) fix from 1.1.13.
  Previously the resolver enumerated matches only within the top frame, so
  asking for index 1 when matches 0..N-1 lived in the top frame and the
  real target lived in an iframe silently re-tapped the in-range top-frame
  match — green test, wrong button. Now walks every same-origin root via
  `_collectRoots()`, sorts by document order, and indexes deterministically.
  Out-of-range returns a precise error with the actual match count instead
  of falling back. Reported by [@richjun](https://github.com/richjun)
  ([#72](https://github.com/devicelab-dev/maestro-runner/issues/72)).
- **`tapOn` dispatches at top-frame coordinates for iframe-nested targets** —
  Rod's `Element.Click()` used iframe-LOCAL viewport coordinates from
  `getBoundingClientRect()`; CDP `Input.dispatchMouseEvent` operates in
  TOP-FRAME viewport coordinates. The click landed at the wrong place and
  `tapOn` reported success silently. Now ports Playwright's
  `_checkFrameIsHitTarget` walk: from the target outward, adds each
  ancestor `<iframe>` element's box plus its content-area inset (border +
  padding) to convert iframe-local → top-frame viewport coordinates.
  Hit-target verification runs as both static pre-flight (rejects
  occluded / wrong-element clicks before dispatch) and post-click trusted-
  event capture (verifies the click landed on the target's frame tree).
  Contributed by [@richjun](https://github.com/richjun) in
  [#73](https://github.com/devicelab-dev/maestro-runner/pull/73).
- **`doubleTapOn` / `longPressOn` / `scrollUntilVisible` inherit the
  iframe-coord-translated path** — same root cause as `tapOn` had. Now
  routed through a shared `dispatchCrossRoot` helper. `scrollUntilVisible`
  for iframe-nested targets calls native `Element.scrollIntoView()` inside
  the element's own document (the previous page-level `Mouse.Scroll` only
  scrolled the outer document and never reached iframe content).
- **Visibility check intersects iframe content viewport** —
  `_isElementVisible` used to do intrinsic-only checks (computed style +
  `getBoundingClientRect()` dimensions) and reported elements scrolled or
  clipped outside their iframe's content viewport as "visible." This made
  `assertVisible` / `waitForVisible` / `extendedWaitUntil` silently pass
  on iframe-clipped elements, and made `scrollUntilVisible`'s loop exit
  on iteration 0 (the new `scrollIntoView` branch was unreachable in
  practice). Now walks the iframe ancestor chain at each level,
  intersecting with the iframe's content viewport. Empty intersection
  returns false; surviving rect is translated to parent coordinates and
  rechecked. Top-frame "below the fold" elements stay visible — only
  iframe clipping is added.
- **`tapOn` into Flutter Web semantics** — three orthogonal fixes for
  Flutter Web targets. `findBySearch` now rejects non-tappable text
  containers (`<script>` / `<style>` / `<template>` / etc.) because CDP
  `DOM.performSearch` matches against serialized HTML and Flutter Web
  pages whose JS source contains the button label as a string literal
  silently returned the `<script>` element. The hit-target pre-flight
  and post-click verifier both accept the Flutter `<flutter-view>` glass-
  pane occlusion case (target + topmost hit both inside `<flutter-view>`);
  Flutter intercepts trusted pointer events at the document/glass-pane
  capture layer and routes them through its own internal pointer router
  for semantics dispatch, so the verifier's one-shot listener never fires
  and a strict same-element walk-up always reports false occlusion. Non-
  Flutter occlusion (overlay div, modal, genuine z-stack) continues to
  fail-fast — the Occluded and Transformed regression tests still reject.
  Contributed by [@richjun](https://github.com/richjun) in
  [#74](https://github.com/devicelab-dev/maestro-runner/pull/74).

### Fixed
- **`runScript` per-call scope + persistent `output` mutations** — two
  related bugs. (a) top-level `const` / `let` / `function` declarations
  collided across `runScript` calls because the JS engine reused a single
  Goja runtime's global scope, surfacing as
  `SyntaxError: Identifier 'word' has already been declared` on the second
  invocation. Each `runScript` now executes inside an IIFE so top-level
  declarations are function-scoped to that invocation. (b) Mutations like
  `output.list.push(x)` did not persist across `runScript` calls because
  the `output` proxy returned a snapshot Go map per call — only whole-
  value reassignment (`output.list = [...]`) survived. The `output` bag
  is now a Goja-native `Object` shared across invocations so mutations
  persist. Reported by [@Sina-KH](https://github.com/Sina-KH)
  ([#70](https://github.com/devicelab-dev/maestro-runner/issues/70)).
- **iOS `openLink` on simulator** — `POST /session/<sid>/url` on
  WebDriverAgent v12+ returns `Unhandled endpoint: /url`. Users who ran
  `maestro-runner wda update` and got the newer WDA hit a hard failure
  on every `openLink` step, blocking Expo dev client flows where deep
  linking loads the JS bundle from Metro. Bypassed entirely on
  simulators by shelling out to `xcrun simctl openurl <udid> <url>` —
  same primitive Maestro CLI uses, faster, no WDA version coupling.
  Real iOS devices keep the existing WDA `/url` path (`simctl` can't
  reach them). Reported by [@jongbelegen](https://github.com/jongbelegen)
  ([#68](https://github.com/devicelab-dev/maestro-runner/issues/68)).
- **iOS `clearState` on simulator no longer requires `--app-file`** —
  the runner needs to uninstall + reinstall the app to wipe its data
  container (Apple doesn't expose a "clear data only" API). Previously
  failed with either `clearState on iOS requires --app-file` (no
  `--app-file`) or `lstat ... No such file or directory` (if
  `--app-file` pointed inside the live sim container, which the
  uninstall deleted before install could read it). Now auto-discovers
  the installed `.app` via `xcrun simctl get_app_container` and copies
  it to a temp directory before the uninstall — same approach Maestro
  CLI uses (`LocalSimulatorUtils.kt#reinstallApp`). Reported by
  [@jongbelegen](https://github.com/jongbelegen)
  ([#69](https://github.com/devicelab-dev/maestro-runner/issues/69)).

### Contributors

[@richjun](https://github.com/richjun)
1. Reported selectors not piercing shadow DOM ([#71](https://github.com/devicelab-dev/maestro-runner/issues/71))
2. Reported `tapOn text+index` not spanning iframes ([#72](https://github.com/devicelab-dev/maestro-runner/issues/72))
3. Contributed iframe + shadow-root coord-translated `tapOn` with hit-target verification ([#73](https://github.com/devicelab-dev/maestro-runner/pull/73))
4. Contributed Flutter Web semantics support — finder rejection, pre-flight and post-click glass-pane concession ([#74](https://github.com/devicelab-dev/maestro-runner/pull/74))

[@Sina-KH](https://github.com/Sina-KH)
1. Reported `runScript` top-level declaration collisions and non-persistent `output` mutations ([#70](https://github.com/devicelab-dev/maestro-runner/issues/70))

[@jongbelegen](https://github.com/jongbelegen)
1. Reported iOS `openLink` failing on simulator after WDA upgrade ([#68](https://github.com/devicelab-dev/maestro-runner/issues/68))
2. Reported iOS `clearState` on simulator failing without / with `--app-file` ([#69](https://github.com/devicelab-dev/maestro-runner/issues/69))

## [1.1.13] - 2026-05-05

### Added
- **Same-origin iframe traversal on web** — text/CSS/ID/attribute selectors now
  walk into same-origin `<iframe>` content (e.g. Flutter Web embedded under a
  host page). Cross-origin / OOPIF iframes are still skipped, but the
  not-found error now surfaces a clear `(skipped N cross-origin iframes — full
  OOPIF support not implemented yet)` hint so users debugging a missing
  selector can tell the cause is frame isolation, not a typo. Reported by
  [@richjun](https://github.com/richjun) ([#65](https://github.com/devicelab-dev/maestro-runner/issues/65)).
- **Mobile-style `index` selector on web** — `tapOn: { text: "Help", index: 1 }`
  now picks the second match instead of being silently dropped as
  unsupported. The web finder accepts both `index` (string, mobile-style) and
  `nth` (int) via a single `EffectiveNth()` helper, so the same flow YAML
  works across Android, iOS, and web. Reported by
  [@richjun](https://github.com/richjun) ([#67](https://github.com/devicelab-dev/maestro-runner/issues/67)).
- **Sauce Labs job context per flow** — the runner now posts
  `sauce:context` to Sauce on every flow start so jobs surface the YAML
  basename in the Sauce UI, and renames empty / "Default Appium Test" jobs
  on completion using the first flow's filename. Real-device caps without
  `appium:jobUuid` fall back to VMS + session id so REST status updates
  still target the right job. Contributed by
  [@eyaly](https://github.com/eyaly) ([#66](https://github.com/devicelab-dev/maestro-runner/pull/66)).

### Fixed
- **`onFlowStart` hook with default `appId`** — `launchApp` (and other app
  lifecycle steps) inside `onFlowStart` / `onFlowComplete` now resolve the
  flow's default `appId` the same way as top-level steps. Previously the
  hook ran with an empty `AppID`, causing a silent no-op on Android. Fixes
  [#62](https://github.com/devicelab-dev/maestro-runner/issues/62), reported
  by [@zcsteele](https://github.com/zcsteele).
- **`copyTextFrom` on Appium 3.x** — stop pushing the captured text to the
  device clipboard via `POST /appium/device/set_clipboard`, which Appium 3
  returns 404 for. The runner already keeps the value in memory (matching
  Maestro's design) so `pasteText` continues to work. Fixes
  [#61](https://github.com/devicelab-dev/maestro-runner/issues/61), reported
  by [@kavithamahesh](https://github.com/kavithamahesh).
- **iOS permission dialogs blocking real-device flows** — WDA's alerts
  monitor only registers when `defaultAlertAction` is in the session-creation
  capabilities; the runner now defaults to `accept` so notification (and
  other) permission dialogs auto-dismiss out of the box. Fixes
  [#64](https://github.com/devicelab-dev/maestro-runner/issues/64), reported
  by [@j-ezeh](https://github.com/j-ezeh).
- **assertVisible silently wrong for state filters / nth / role** — the JS
  fast path bypassed several capabilities the Go finder already implemented,
  so selectors with `enabled` / `checked` / `focused` / `nth` / `role` /
  ID-cascade hit the fast path and produced wrong answers. Centralised
  routing now sends those selectors to the Go finder; the JS path's `id`
  case also runs the same `data-testid` / `name` / `aria-label` cascade.

### Contributors

[@richjun](https://github.com/richjun)
1. Reported same-origin iframe selector failures with Flutter Web ([#65](https://github.com/devicelab-dev/maestro-runner/issues/65))
2. Reported `index` selector being silently dropped on web ([#67](https://github.com/devicelab-dev/maestro-runner/issues/67))

[@zcsteele](https://github.com/zcsteele)
1. Reported `onFlowStart` hook unable to reference default `appId` ([#62](https://github.com/devicelab-dev/maestro-runner/issues/62))

[@kavithamahesh](https://github.com/kavithamahesh)
1. Reported `copyTextFrom` failing on Appium 3.x with 404 ([#61](https://github.com/devicelab-dev/maestro-runner/issues/61))

[@j-ezeh](https://github.com/j-ezeh)
1. Reported iOS permission dialogs not auto-accepted on real devices ([#64](https://github.com/devicelab-dev/maestro-runner/issues/64))

[@eyaly](https://github.com/eyaly)
1. Improved Sauce Labs job naming + per-flow context ([#66](https://github.com/devicelab-dev/maestro-runner/pull/66))

## [1.1.12] - 2026-04-22

### Added
- **Tap options** — `repeat`, `delay`, `retryTapIfNoChange`, and `waitToSettleTimeoutMs` now
  honored during execution on all drivers (uiautomator2, wda, devicelab, appium, cdp).
  Implemented at the executor layer, zero driver-side changes.
  ([#52](https://github.com/devicelab-dev/maestro-runner/issues/52), [#53](https://github.com/devicelab-dev/maestro-runner/pull/53))
  ```yaml
  - tapOn:
      id: "login-button"
      repeat: 3
      delay: 500
      retryTapIfNoChange: true
      waitToSettleTimeoutMs: 2000
  ```
- **runFlow timeout** — `timeout:` parameter on `runFlow` steps with context propagation
  into driver polling loops. Element-finding cancels immediately on expiry, and failures
  are classified as `TIMEOUT` in reports. Ref
  [#29](https://github.com/devicelab-dev/maestro-runner/issues/29), thanks to
  [@maraujop](https://github.com/maraujop) for the suggestion.
  ```yaml
  - runFlow:
      file: common/login.yaml
      timeout: 5000
      env:
        username: devicelab
  ```
- **Cloud Provider lifecycle hooks** — `Provider` interface now exposes `OnRunStart`,
  `OnFlowStart`, and `OnFlowEnd` alongside the existing `ExtractMeta` and `ReportResult`.
  Cloud integrations can update dashboards live per-flow instead of only at run end.
  Sauce Labs ships with no-op placeholders for the new hooks.
- **UI.waitForSettle RPC** — on-device tree-comparison settle detection on the DeviceLab
  Android driver, used as an auto-settle before `inputText` / `eraseText` to avoid key
  events firing mid-transition.
- **Clickable-ancestor promotion** — when a DeviceLab tap matches text on a non-clickable
  descendant (e.g. `"Sign In"` TextView inside a clickable login-button `ViewGroup`), the
  agent now walks up to the nearest clickable ancestor.
- **hintText matching** — `hintContains` / `hintMatches` UiSelector extensions on the
  DeviceLab driver match an `EditText`'s `android:hint` placeholder. Lets
  `tapOn: "Email"` find an empty email field by its hint.
- **Case-insensitive text matching on Android** — `textContains` / `descriptionContains`
  now fall back to case-insensitive match when case-sensitive fails, fixing Android dialog
  buttons where `textAllCaps` displays `"CANCEL"` but the view hierarchy text is
  `"Cancel"`. Reported by [@satya164](https://github.com/satya164).
- **Appium parallel execution** — run flows across N Appium sessions concurrently. Each
  session connects to the same Appium URL; the server allocates devices.
  ([#47](https://github.com/devicelab-dev/maestro-runner/pull/47))
- **`--wda-bundle-id` flag** — custom WebDriverAgent bundle identifier for signing
  scenarios where the default bundle id isn't usable.
  ([#48](https://github.com/devicelab-dev/maestro-runner/pull/48))
- **Device info in Appium reports** — device info and session ID now surface in console
  output and JUnit/Allure reports for Appium runs.

### Changed
- **Simpler `inputText` without selector** — DeviceLab and UIAutomator2 drivers now send
  key events directly via `SendKeyActions` instead of attempting
  `findFocused` / `ActiveElement` fallbacks. Matches Maestro's "type into whatever the OS
  has focused" behavior.
- Updated DeviceLab Android driver APK to ship `UI.waitForSettle`, clickable-ancestor
  promotion, and hintText predicate support.
- Appium parallel session count is capped at the number of flows (prints a warning
  when parallel count exceeds flow count).

### Fixed
- **iOS install hang on iOS 17+ / iOS 26** — prefer `xcrun devicectl device install app`
  over the legacy `go-ios` zipconduit path on real devices. Both paths now run under a
  3-minute context timeout so a stuck install surfaces as an error instead of an infinite
  spinner. Escape hatch via `MAESTRO_RUNNER_IOS_INSTALLER=zipconduit|devicectl`. Fixes
  [#54](https://github.com/devicelab-dev/maestro-runner/issues/54), thanks to
  [@ptmkenny](https://github.com/ptmkenny) for the clear repro.
- **`clearKeychain` on iOS** — standalone `clearKeychain` step and
  `launchApp { clearKeychain: true }` both now work. Previously the step erred with
  `Step type '*flow.ClearKeychainStep' is not supported on iOS`, and the `launchApp`
  flag was a silent no-op (users stayed logged in). On simulators runs
  `xcrun simctl keychain <udid> reset`; on real devices returns a clear unsupported
  message pointing to `clearState` as the alternative. Fixes
  [#57](https://github.com/devicelab-dev/maestro-runner/issues/57), thanks to
  [@ross-aker](https://github.com/ross-aker) for reporting.
- **Swipe `LEFT` / `RIGHT` on Android** — use screen coordinates directly instead of the
  previous element-relative computation that misbehaved.
- **`when: { true: <expr> }` silently always-true** — the `true:` field wasn't parsed
  (YAML tag bound to the internal `scriptCondition` name instead), so conditions were
  ignored and commands always ran. Fixes
  [#60](https://github.com/devicelab-dev/maestro-runner/issues/60), reported by
  [@satya164](https://github.com/satya164) and
  [@kavithamahesh](https://github.com/kavithamahesh).
- **Env var default syntax** — `${VAR || "default"}` and `${VAR ?? "fallback"}` now
  resolve correctly. Undefined JS variables auto-define as `undefined` on
  `ReferenceError`, matching Maestro's GraalJS Proxy behavior. Fixes
  [#49](https://github.com/devicelab-dev/maestro-runner/issues/49),
  [#50](https://github.com/devicelab-dev/maestro-runner/issues/50).

### Contributors

[@ptmkenny](https://github.com/ptmkenny)
1. Reported the iOS install hang on iOS 17+/26 with a clear repro ([#54](https://github.com/devicelab-dev/maestro-runner/issues/54))

[@ross-aker](https://github.com/ross-aker)
1. Reported `clearKeychain` not working on iOS Simulator ([#57](https://github.com/devicelab-dev/maestro-runner/issues/57))

[@satya164](https://github.com/satya164)
1. Reported Android dialog `textAllCaps` case mismatch (`CANCEL` vs `Cancel`)
2. Reported `when: { true: <expr> }` parsing bug (duplicated by [#60](https://github.com/devicelab-dev/maestro-runner/issues/60))

[@kavithamahesh](https://github.com/kavithamahesh)
1. Reported `when.true` condition ignored ([#60](https://github.com/devicelab-dev/maestro-runner/issues/60))

[@maraujop](https://github.com/maraujop)
1. Suggested `runFlow` timeout ([#29](https://github.com/devicelab-dev/maestro-runner/issues/29))

## [1.1.1] - 2026-04-06

### Added
- **Cloud provider abstraction** — automatic detection and result reporting for cloud device providers (Sauce Labs, BrowserStack, LambdaTest, etc.) when using the Appium driver. Test pass/fail status, flow results, and metadata are reported to the provider after the run completes. Based on [@eyaly](https://github.com/eyaly)'s Sauce Labs integration ([#43](https://github.com/devicelab-dev/maestro-runner/pull/43), [#45](https://github.com/devicelab-dev/maestro-runner/pull/45))
  ```bash
  # Sauce Labs — automatically detected from the Appium URL
  maestro-runner --driver appium --appium-url "https://ondemand.us-west-1.saucelabs.com/wd/hub" \
    --caps caps.json test flows/
  ```
- **Source file path in FlowResult** — each flow result now includes the path to the source YAML file, used by cloud providers and report consumers

### Changed
- Updated DeviceLab Android driver APK with latest on-device agent
- Airplane mode commands now use `cmd connectivity airplane-mode enable/disable` (Android 11+) instead of the legacy `settings put global airplane_mode_on` approach

### Fixed
- **CDP `waitForPageReady` crash** — replaced panicking `MustWaitLoad()` with error-handling `WaitLoad()` in the browser CDP driver, preventing test run crashes on pages with deeply nested object references
- Removed unused `freePort()` function from DeviceLab WebView driver
- Removed unused regex variables (`reLabel`, `reHint`, `reValue`) from Flutter semantics parser
- Tightened variable scope in Flutter widget tree parser

### Contributors

[@eyaly](https://github.com/eyaly)
1. Implemented original Sauce Labs pass/fail reporting integration ([#43](https://github.com/devicelab-dev/maestro-runner/pull/43)), which formed the basis for the cloud provider abstraction in [#45](https://github.com/devicelab-dev/maestro-runner/pull/45)

## [1.1.0] - 2026-03-25

### Added
- **WebView CDP support for Android** — the DeviceLab driver now connects to WebViews via Chrome DevTools Protocol for element finding and JavaScript execution, instead of relying solely on the native UiAutomator accessibility tree
  ```bash
  # Automatic — when a WebView is detected, CDP is used transparently
  maestro-runner --driver devicelab test webview-flow.yaml
  ```
- **Chrome browser CDP on Android** — the DeviceLab driver can now automate Chrome browser on Android devices via CDP, enabling web testing on real Android devices
- **`evalWebViewScript` command** — execute inline JavaScript in a mobile WebView via CDP. Returns the result as a string, optionally stored in an output variable
  ```yaml
  # Inline script
  - evalWebViewScript: "return document.title"

  # With output variable
  - evalWebViewScript:
      script: "return document.querySelector('#price').textContent"
      output: price

  # Use the result
  - assertTrue: ${price == '$7.50'}
  ```
- **`runWebViewScript` command** — load and execute a JavaScript file in a mobile WebView via CDP. Supports environment variables injected as `window.__env`
  ```yaml
  # Simple file execution
  - runWebViewScript: scripts/extract-data.js

  # With environment variables and output
  - runWebViewScript:
      file: scripts/validate-cart.js
      env:
        EXPECTED_TOTAL: "29.99"
      output: validationResult
  ```
- **Network idle detection and DOM stability waits** — after navigations (in both browser and WebView contexts), maestro-runner now waits for network idle and DOM stability before proceeding, reducing flakiness on pages with async loading
- **CDP RAF-based visibility polling** — browser commands now use `requestAnimationFrame`-based polling for element visibility, improving reliability for dynamically rendered content
- **CDP `<select>` option support** — `tapOn` with option elements now correctly selects the option via JavaScript instead of attempting a click
- **CDP JS click fallback** — when a native click fails on a browser element, falls back to JavaScript `.click()` for better reliability with overlapping elements

### Changed
- Default WDA swipe duration changed from 300ms to 100ms for faster, more responsive swipe gestures on iOS
- JavaScript helper code extracted from Go string literals into dedicated embedded `.js` files for easier maintenance ([#37](https://github.com/devicelab-dev/maestro-runner/pull/37))

### Fixed
- **Swipe coordinates now match Maestro behavior** across all drivers (UIAutomator2, DeviceLab, WDA, Appium) — previously, swipe start/end positions differed from Maestro's implementation
- **`assertNotVisible` now correctly polls for disappearance** instead of polling for appearance — previously, the command would pass immediately if the element wasn't visible, without waiting for it to disappear after an action
- **Filter out-of-bounds elements from page source searches** — elements with coordinates outside the visible screen bounds are now excluded from search results, preventing false matches on off-screen elements ([#39](https://github.com/devicelab-dev/maestro-runner/issues/39))
- **Text node attribute error** — fixed `TypeError: this.getAttribute is not a function` when browser CDP encounters text nodes that don't have HTML attributes ([#35](https://github.com/devicelab-dev/maestro-runner/issues/35), [#36](https://github.com/devicelab-dev/maestro-runner/pull/36))
- **iOS WDA session lifecycle** — improved driver reliability with better session creation, cleanup, and error recovery
- **`--team-id` no longer required for auto-detected simulators** — when a booted simulator is auto-detected, `--team-id` is automatically skipped since simulators don't need code signing
  ```bash
  # Before: required --team-id even when simulator is already booted
  # Now: just works
  maestro-runner --platform ios test flow.yaml
  ```
- **Flutter reconnection** — skip retries for non-Flutter apps instead of wasting time on connection attempts. Non-Flutter apps now pay zero retry cost
- **WebView CDP forwarder** — wired `SetWebViewForwarder` in the DeviceLab driver, which was never connected — elements were previously found only via native UiAutomator accessibility tree even when a WebView was present
- **hideKeyboard reliability** — on-device agent now uses `KEYCODE_ESCAPE` first (keyboard-only, no navigation side-effects), falls back to `KEYCODE_BACK` if needed. Retries up to 3 times with keyboard visibility polling
- **In-WebView navigation** — when visibility check fails during in-WebView page navigation (JS context destroyed), refreshes page reference and retries instead of skipping CDP entirely
- **CDP text match filtering** — text-based visibility checks (`text`, `textContains`, `textRegex`) now filter to the deepest matching element, preventing false positives from ancestor elements whose `textContent` includes hidden children's text

### Contributors

[@tmahesh](https://github.com/tmahesh)
1. Fixed text node attribute error in browser CDP ([#36](https://github.com/devicelab-dev/maestro-runner/pull/36))
2. Refactored JS helper code into embedded files ([#37](https://github.com/devicelab-dev/maestro-runner/pull/37))

[@mahesh-e27](https://github.com/mahesh-e27)
1. Reported text node attribute bug in browser CDP ([#35](https://github.com/devicelab-dev/maestro-runner/issues/35))

[@sircharleswatson](https://github.com/sircharleswatson)
1. Reported `assertVisible` passing for off-screen text in browser ([#39](https://github.com/devicelab-dev/maestro-runner/issues/39))

[@satishs22](https://github.com/satishs22)
1. Reported `tapOn` timeout issue on Android emulator ([#25](https://github.com/devicelab-dev/maestro-runner/issues/25))

[@chrisjin-swipe](https://github.com/chrisjin-swipe)
1. Reported `inputText` character skipping on Android ([#32](https://github.com/devicelab-dev/maestro-runner/issues/32))

## [1.0.9] - 2026-03-11

### Added
- **Desktop browser testing** — new `--platform web` with built-in CDP driver for Chrome/Chromium. Headless by default, `--headed` for visible browser. Supports parallel browser execution
  ```bash
  maestro-runner --platform web test flow.yaml
  maestro-runner --platform web --headed --browser chrome test flow.yaml
  maestro-runner --platform web test --parallel 3 flows/
  ```
- **Browser-specific commands** — `evalBrowserScript`, `setCookies`, `getCookies`, `saveAuthState`, `loadAuthState`, `openTab`, `switchTab`, `closeTab`, `mockNetwork`, `blockNetwork`, `setNetworkConditions`, `waitForRequest`, `clearNetworkMocks`, `uploadFile`, `waitForDownload`, `grantPermissions`, `resetPermissions`, `getConsoleLogs`, `clearConsoleLogs`, `assertNoJSErrors`, `runBrowserScript`
- **Browser selectors** — `css` and `xpath` selectors for web elements, in addition to `text` and `id`
  ```yaml
  - tapOn:
      css: "button.submit"
  - inputText:
      id: "username"
      text: "hello"
  ```
- `--no-app-install` flag — skip app installation even if `--app-file` is provided. Useful when the app is already installed
  ```bash
  maestro-runner --no-app-install --app-file app.apk test flow.yaml
  ```
- `--no-driver-install` flag — skip driver installation (UIAutomator2, WDA, DeviceLab). Useful when drivers are already installed on the device
  ```bash
  maestro-runner --no-driver-install test flow.yaml
  ```
- Flutter VM Service fallback for element finding — when the native driver (WDA/UIAutomator2) can't find a Flutter element, automatically discovers the Dart VM Service and searches the semantics/widget trees in parallel. Works on Android and iOS simulators. Non-Flutter apps pay only one log read on first miss, then fully bypassed. Disable with `--no-flutter-fallback`
- Flutter widget tree cross-reference — when semantics tree search fails, falls back to widget tree analysis (hint text, identifiers, suffix icons) and cross-references with semantics nodes for coordinates
- DeviceLab Android driver — WebSocket-based on-device automation with bounds stabilization for animated elements and special character handling. ~2x faster than UIAutomator2
  ```bash
  maestro-runner --driver devicelab --platform android test flow.yaml
  ```
- `setAirplaneMode` and `toggleAirplaneMode` commands for iOS (WDA) — automates the Settings app to toggle airplane mode on real devices. Supports both mapping and scalar syntax
  ```yaml
  # Mapping syntax
  - setAirplaneMode:
      enabled: true

  # Scalar syntax
  - setAirplaneMode: enabled
  - setAirplaneMode: disabled

  # Toggle (flips current state)
  - toggleAirplaneMode
  ```
- `maxTypingFrequency` support for WDA (iOS) — configurable typing speed via `--typing-frequency` flag. Default: 30 keys/sec (WDA default is 60). Useful for React Native apps where the JS bridge can't keep up at full speed
  ```bash
  maestro-runner --typing-frequency 15 test flow.yaml
  ```
  ```yaml
  # Or set per-flow in YAML config section:
  appId: com.example.app
  typingFrequency: 20
  ---
  - inputText: "hello world"
  ```
- `maxScrolls` and `timeout` fields wired up in `scrollUntilVisible` for all 4 drivers — previously parsed but ignored, now each driver uses dual-condition loop (max scrolls AND timeout)
  ```yaml
  - scrollUntilVisible:
      element:
        text: "Sign Out"
      direction: "down"
      maxScrolls: 5
      timeout: 10000
  ```
- On-failure WebView detection with CDP-aware error enrichment — background CDP socket monitor with push event architecture
- Regex pattern support for ID selectors across all drivers — use regex patterns like wildcards, alternation, and character classes in `id` selectors
  ```yaml
  # Wildcard
  - tapOn:
      id: "username-.*"

  # Alternation
  - assertVisible:
      id: "(username|email)-input"

  # Suffix anchor
  - tapOn:
      id: "login.*-button$"
  ```
- `repeat` with `while` condition now loops correctly instead of executing only once. Supports configurable timeout for the condition check
  ```yaml
  - repeat:
      while:
        visible: "Delete"
        timeout: 2000    # ms to wait before declaring element gone
      commands:
        - tapOn: "Delete"
  ```
- Cloud Providers section in README with TestingBot setup guide

### Fixed
- iOS simulator no longer requires `--team-id` — simulators don't need code signing, so the validation now only enforces `--team-id` for real devices
  ```bash
  # Before: required --team-id even for simulators
  # Now: just works
  maestro-runner --platform ios --start-simulator <UDID> test flow.yaml
  ```
- `runFlow: when` conditions with variable expressions (e.g., `${output.element.id}`) were never expanded, causing conditions to always evaluate as false and silently skip conditional blocks
- iOS real device: `acceptAlertButtonSelector` matched "Don't Allow" instead of "Allow" — `CONTAINS[c] 'Allow'` matched both buttons, causing WDA to reject permission dialogs. Changed to `BEGINSWITH[c] 'Allow'` with `OK` fallback for older iOS versions
- `AllocatePort` was ignoring existing port allocations and `assertCondition` had duplicate `timeout` yaml tag
- `repeat` with `while` condition executed only once instead of looping
- `repeat-while` condition check timeout reduced from 17s to 7s default
- Implicit wait warning resolved by using Appium settings endpoint
- `assertVisible` optional timeout and optimized tap element finding
- WDA `launchApp` optimized: parallel permissions and removed sleeps
- Element finding consolidated: single query with prefetched element name, merged WDA session settings into single HTTP call
- Android `setAirplaneMode`/`toggleAirplaneMode` failed with `SecurityException: Permission Denial` on Android 7+ — `am broadcast` requires system-level permissions. Now uses `cmd connectivity airplane-mode` on Android 11+ (no root needed), with `settings put` + broadcast fallback for older versions ([#27](https://github.com/devicelab-dev/maestro-runner/issues/27))

### Contributors

[@gdealmeida1885](https://github.com/gdealmeida1885)
1. Fixed variable expansion in `runFlow` `when` conditions ([#10](https://github.com/devicelab-dev/maestro-runner/pull/10))

[@maggialejandro](https://github.com/maggialejandro)
1. Fixed `acceptAlertButtonSelector` matching "Don't Allow" instead of "Allow" ([#24](https://github.com/devicelab-dev/maestro-runner/pull/24))

[@7ammer](https://github.com/7ammer)
1. Reported `repeat` with `while` condition executing only once ([#23](https://github.com/devicelab-dev/maestro-runner/issues/23))
2. Reported implicit wait warning with Appium settings endpoint

[@wrench7](https://github.com/wrench7)
1. Reported `setAirplaneMode` scalar syntax parsing issue ([#27](https://github.com/devicelab-dev/maestro-runner/issues/27))
2. Reported `setAirplaneMode` broadcast permission denied on Android 7+ ([#27](https://github.com/devicelab-dev/maestro-runner/issues/27))

[@AkashRajvanshi](https://github.com/AkashRajvanshi)
1. Reported regex pattern support for ID selectors ([#22](https://github.com/devicelab-dev/maestro-runner/issues/22))

[@jochen-testingbot](https://github.com/jochen-testingbot)
1. Added TestingBot cloud provider documentation ([#20](https://github.com/devicelab-dev/maestro-runner/pull/20))

## [1.0.7] - 2026-02-20

### Added
- Appium driver: `newSession` option for `launchApp` — creates a fresh Appium session, useful when `clearState` fails on real iOS devices (`mobile: clearApp` unsupported). On iOS real devices with `newSession: true`, `clearState` is skipped since a fresh session already provides clean state ([#14](https://github.com/devicelab-dev/maestro-runner/issues/14))
  ```yaml
  - launchApp:
      appId: com.example.app
      newSession: true
  ```
- Bundled UIAutomator2 server upgraded from v9.9.0 to v9.11.1 with new LaunchApp endpoint (`getLaunchIntentForPackage` + `startActivity`)
- Android: classify error types in report (`element_not_found`, `timeout`, `assertion`, `keyboard_covering`, etc.) for better debugging
- Android: detect keyboard covering elements after `inputText`/`inputRandom` — when the soft keyboard covers a target element, taps land on the keyboard instead of the element. Now detects this with a clear error message suggesting `- hideKeyboard`
- Auto-create iOS simulators when not enough shutdown simulators exist for `--parallel` — created simulators are automatically deleted on shutdown
- Parallel device selection: in-use detection via WDA port check (iOS) and socket check (Android) to skip devices already claimed by another maestro-runner instance

### Fixed
- iOS real device: `clearState` no longer kills WDA connection — replaced `go-ios` (`installationproxy`/`zipconduit` over usbmuxd) with `xcrun devicectl` (over Apple's `remoted` daemon), which doesn't interfere with USB port forwarding
- Android: `scroll` and `scrollUntilVisible` direction was inverted — `scroll down` was scrolling up because `/appium/gestures/scroll` already uses scroll semantics, no inversion needed ([#9](https://github.com/devicelab-dev/maestro-runner/issues/9))
- Android: `launchApp` failed with "No apps can perform this action" on certain devices — `resolve-activity` was called without `-a android.intent.action.MAIN -c android.intent.category.LAUNCHER` flags. New three-tier launch strategy: (1) UIAutomator2 server `getLaunchIntentForPackage()` on-device, (2) shell fallback with proper flags + `dumpsys` parsing + API-level-aware `am start`, (3) monkey fallback ([#15](https://github.com/devicelab-dev/maestro-runner/issues/15))
- Android: server APK install now checks version and handles signing conflicts (uninstall + reinstall when version mismatches)
- `index` selector was ignored in simple (non-relative) selectors — `tapOn: text: X, index: 1` always tapped the first match because native driver APIs return only a single element. Now selectors with a non-zero `index` route through page source parsing, which returns all matches and picks the Nth one
- `-e` env variables were not expanding in flow config `appId` — `appId: ${APP_ID}` with `-e APP_ID=com.myapp` sent the literal `${APP_ID}` to adb. Now expands using `ExpandVariables()` before setting as a variable ([#12](https://github.com/devicelab-dev/maestro-runner/issues/12))
- Parallel device selection: devices are now filtered by platform (excludes tvOS/watchOS/xrOS) and in-use devices are skipped ([#11](https://github.com/devicelab-dev/maestro-runner/issues/11))
- Android: emulator port allocation skipped ports occupied by running emulators
- CLI: flags must come before flow paths in command examples

### Contributors

[@ditzdragos](https://github.com/ditzdragos)
1. Reported `launchApp` "No apps can perform this action" on Android ([#15](https://github.com/devicelab-dev/maestro-runner/issues/15))

[@popatre](https://github.com/popatre)
1. Reported `clearState` failing on real iOS devices via Appium ([#14](https://github.com/devicelab-dev/maestro-runner/issues/14))

[@hyry2024](https://github.com/hyry2024)
1. Reported `-e` env variables not expanding in flow config `appId` ([#12](https://github.com/devicelab-dev/maestro-runner/issues/12))

[@DouweBos](https://github.com/DouweBos)
1. Reported parallel device selection issues — non-iOS simulators selected and in-use devices not skipped ([#11](https://github.com/devicelab-dev/maestro-runner/issues/11))

[@janfreund](https://github.com/janfreund)
1. Reported scroll direction inversion with video evidence ([#9](https://github.com/devicelab-dev/maestro-runner/issues/9))

[@SuperRoach](https://github.com/SuperRoach)
1. Reported keyboard covering elements after input steps on Android
2. Reported `index` selector being ignored in simple selectors

## [1.0.6] - 2026-02-17

### Fixed
- iOS WDA: off-screen elements no longer returned by `findElement` — `assertVisible`, `tapOn`, `scrollUntilVisible`, and all element commands now correctly reject elements not visible in the viewport
- iOS WDA: `scrollUntilVisible` no longer skips scrolling when the target element exists in the accessibility tree but is off-screen
- iOS WDA: `scrollUntilVisible` direction matching is now case-insensitive (e.g., `direction: "DOWN"` works)
- iOS WDA: `waitForIdleTimeout` now works on iOS via WDA quiescence
- `when: platform` condition was ignored in `runFlow` blocks ([#8](https://github.com/devicelab-dev/maestro-runner/issues/8))

### Contributors

[@janfreund](https://github.com/janfreund)
1. Reported `scrollUntilVisible` and element visibility issues on iOS ([#9](https://github.com/devicelab-dev/maestro-runner/issues/9))

[@kavithamahesh](https://github.com/kavithamahesh)
1. Reported `when: platform` condition being ignored ([#8](https://github.com/devicelab-dev/maestro-runner/issues/8))

## [1.0.5] - 2026-02-16

### Added
- `tapOn: point` now supports absolute pixel coordinates (e.g., `point: "286, 819"`) in addition to percentages
- Coordinate validation: negative values, out-of-bounds pixels, and percentage range (0-100%) are all rejected with clear error messages
- Screen size cached at session startup instead of fetching on every tap/swipe/scroll
- `launchApp: environment` for passing environment variables via WDA `launchEnvironment`

### Changed
- Extracted shared helpers (`ParsePointCoords`, `ParsePercentageCoords`, `RandomString`, `SuccessResult`, etc.) from drivers into `pkg/core`
- Removed hardcoded 1080x1920 screen size fallback in UIAutomator2 scroll/swipe

### Fixed
- `launchApp: arguments` silently failed on real iOS devices — early return after session creation, unpopulated env map, activate vs launch, missing variable expansion
- Removed unused AI flags (`--analyze`, `--api-url`, `--api-key`)

### Contributors

[@mahesh-e27](https://github.com/mahesh-e27)
1. Reported `tapOn: point` not supporting absolute pixel coordinates ([#6](https://github.com/devicelab-dev/maestro-runner/issues/6))
2. Spotted unused AI flags (`--analyze`, `--api-url`, `--api-key`)

[@majdukovic](https://github.com/majdukovic)
1. Reported `launchApp: arguments` not working on real iOS devices ([#7](https://github.com/devicelab-dev/maestro-runner/issues/7))

## [1.0.4] - 2026-02-13

### Added
- `keyPress` option for character-by-character text input on Android
- Stale socket cleanup on force-stop (Ctrl+C / kill -9) with PID-based locking

### Fixed
- iOS Appium driver: element finding and tap reliability (use `label` instead of `content-desc` for accessibility)
- iOS Appium driver: `pressKey` command support
- iOS Appium driver: `tapOn` and `inputText` reliability improvements
- iOS Appium driver: skip `--app-file` and `--team-id` pre-checks (not needed for Appium)
- iOS Appium driver: skip `clearState` on real devices (`mobile: clearApp` only works on simulators)
- iOS WDA driver: auto-alert handling on simulators (accept/dismiss permission dialogs)
- `takeScreenshot` command now correctly saves PNG files
- GitHub star link in HTML report
- All `errcheck` violations fixed with proper error logging

### Contributors

[@SuperRoach](https://github.com/SuperRoach)
1. Suggested the `keyPress` feature for character-by-character input
2. Suggested the `--team-id` pre-check for WDA driver
3. Reported the `takeScreenshot` bug

[u/Healthy_Carpet_26](https://www.reddit.com/user/Healthy_Carpet_26/)
1. Reported the stale socket issue on force-stop (Ctrl+C)

[@kavithamahesh](https://github.com/kavithamahesh)
1. Reported iOS element finding issue — `label` instead of `content-desc` ([#3](https://github.com/devicelab-dev/maestro-runner/issues/3))
2. Reported `pressKey` not working for iOS on Saucelabs ([#4](https://github.com/devicelab-dev/maestro-runner/issues/4))

[@janfreund](https://github.com/janfreund)
1. Reported clearState and iOS permission dialog handling issues ([#2](https://github.com/devicelab-dev/maestro-runner/issues/2))

## [0.1.0] - 2026-01-27

### Added
- CLI with `validate` and `run` commands
- Configuration loading from `config.yaml`
- YAML flow parser with support for all Maestro commands
- Flow validator with dependency resolution
- Tag-based test filtering (include/exclude)
- UIAutomator2 driver with native element waiting
- Appium driver with per-flow sessions and capabilities file support
- WDA driver for iOS via WebDriverAgent
- JavaScript scripting engine (`evalScript`, `assertTrue`, `runScript`)
- Regex pattern matching for element selectors (`assertVisible`, `copyTextFrom`)
- Coordinate-based swipe and percentage-based tap support
- Nested relative selector support
- Step-level and command-level configurable timeouts
- Context-based timeout management
- Configurable `waitForIdleTimeout` for UIAutomator2
- `inputRandom` with DataType support
- JSON report output with real-time updates
- HTML report generator with sub-command expansion for `runFlow`, `repeat`, `retry`
- Clickable element prioritization for Appium

### Fixed
- JS `evalScript` and `assertTrue` parsing for Maestro `${...}` syntax
- Step counting accuracy in reports
- Appium driver regex matching
