package executor

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/devicelab-dev/maestro-runner/pkg/core"
	"github.com/devicelab-dev/maestro-runner/pkg/flow"
	"github.com/devicelab-dev/maestro-runner/pkg/logger"
	"github.com/devicelab-dev/maestro-runner/pkg/report"
)

// FlowRunner executes a single flow.
type FlowRunner struct {
	ctx         context.Context
	flow        flow.Flow
	detail      *report.FlowDetail
	driver      core.Driver
	config      RunnerConfig
	indexWriter *report.IndexWriter
	flowWriter  *report.FlowWriter
	script      *ScriptEngine
	depth       int // Nesting depth for runFlow reporting
	flowIdx     int // Current flow index (0-based)
	totalFlows  int // Total number of flows
	// Step counters
	stepsPassed  int
	stepsFailed  int
	stepsSkipped int

	// Set when a runFlow's or runScript's when: skipped it: the step is
	// reported skipped, and markInteraction consumes it
	conditionSkipped bool
	// Sub-command tracking for compound steps (runFlow, repeat, retry)
	subCommands []report.Command
	// live is the top-level compound step that runs now, whose steps go to
	// the report as they start and end (liveSubs); nil between them.
	live *liveSteps
	// nestedArtifactSeq numbers failure artifacts captured for nested steps
	// (runFlow / repeat / retry), which have no top-level command index.
	nestedArtifactSeq int
	// Effective wait-for-idle timeout (0 = disabled, used to skip settle)
	waitForIdleTimeout int
	// Active runFlow timeout label (e.g. "3s") for enriching sub-step errors
	runFlowTimeout string
}

// Run executes the flow and returns the result.
func (fr *FlowRunner) Run() FlowResult {
	flowStart := time.Now()

	logger.Info("=== Starting flow: %s ===", fr.detail.Name)
	logger.Info("Flow file: %s", fr.flow.SourcePath)
	logger.Info("Total steps: %d", len(fr.flow.Steps))

	// Create flow writer for this flow's updates
	fr.flowWriter = newFlowWriter(fr.detail, fr.config.OutputDir, fr.indexWriter)
	// A step that panics skips End below: Stop writes the running step's
	// sub-commands as far as they got, once, and nothing is written for
	// them after Run returns.
	defer fr.flowWriter.Stop()

	// Initialize script engine
	fr.script = NewScriptEngine()
	defer fr.script.Close()

	// Set parent context on driver so element-finding respects cancellation
	fr.driver.SetContext(fr.ctx)

	// A flow's disableAnimations overrides the run's setting for this flow.
	if want := fr.flow.Config.DisableAnimations; want != nil && *want != fr.config.DisableAnimations {
		setAnimationsDisabled(fr.driver, *want)
		defer setAnimationsDisabled(fr.driver, fr.config.DisableAnimations)
	}

	// Import system environment variables
	fr.script.ImportSystemEnv()

	// Apply CLI environment variables (from -e flags)
	// These take precedence over system env, but flow-level env takes precedence over these
	fr.script.SetExternalVariables(fr.config.Env)

	// DEVICE_UDID: the device this flow runs on. The flow's own env: can
	// still override it.
	fr.setDeviceVariables()

	// Set flow directory for relative path resolution
	if fr.flow.SourcePath != "" {
		fr.script.SetFlowDir(filepath.Dir(fr.flow.SourcePath))
	}

	// Set platform in JS engine
	if info := fr.driver.GetPlatformInfo(); info != nil {
		fr.script.SetPlatform(info.Platform)
	}

	fr.applyFlowConfigVariables()

	// Default find timeout: the flow's commandTimeout, else --find-timeout,
	// else the driver's own default (left untouched).
	if findTimeout := effectiveFindTimeout(fr.flow.Config.CommandTimeout, fr.config.FindTimeout); findTimeout > 0 {
		fr.driver.SetFindTimeout(findTimeout)
	}

	// Apply the global condition-check timeout for when:/while: checks. 0 keeps
	// the engine's fast default; --condition-timeout / config overrides it (#110).
	fr.script.SetConditionTimeout(fr.config.ConditionTimeout)
	fr.script.SetInsecureHTTP(fr.config.Insecure)

	// Apply waitForIdleTimeout with priority:
	// Flow config > CLI flag > Workspace config > Cap file > Default (5000ms)
	// fr.config.WaitForIdleTimeout already has CLI > Workspace > Cap > Default applied
	// Here we apply flow-level override if specified
	waitForIdleTimeout := fr.config.WaitForIdleTimeout
	if fr.flow.Config.WaitForIdleTimeout != nil {
		waitForIdleTimeout = *fr.flow.Config.WaitForIdleTimeout // flow override (highest priority)
	}
	fr.waitForIdleTimeout = waitForIdleTimeout
	if err := fr.driver.SetWaitForIdleTimeout(waitForIdleTimeout); err != nil {
		// Log warning but continue - some drivers don't support this
		_ = err // ignore error, just continue
	}

	// Apply typingFrequency with priority: Flow config > CLI flag > Default (0 = WDA default 60)
	if configurer, ok := core.Unwrap(fr.driver).(core.TypingFrequencyConfigurer); ok {
		typingFrequency := fr.config.TypingFrequency
		if fr.flow.Config.TypingFrequency != nil {
			typingFrequency = *fr.flow.Config.TypingFrequency
		}
		if typingFrequency > 0 {
			_ = configurer.SetTypingFrequency(typingFrequency)
		}
	}

	// Ensure a WDA session exists before execution starts.
	// If launchApp runs later, it reuses this session and updates settings.
	// Use Unwrap to reach through wrapper layers (e.g. FlutterDriver).
	innerDriver := core.Unwrap(fr.driver)
	// Let the driver inspect the flow before session creation. The WDA
	// driver uses this to register XCTest's alert monitor only when the
	// flow contains a launchApp step (matches maestro's behavior of
	// auto-handling permission alerts only when permissions are configured).
	if preparer, ok := innerDriver.(core.FlowAware); ok {
		preparer.PrepareForFlow(fr.collectStepsForPrepare())
	}
	if ensurer, ok := innerDriver.(core.SessionEnsurer); ok {
		// Expand ${VAR} placeholders in top-level appId so CLI -e variables
		// substitute correctly (the YAML's appId field doesn't go through
		// ExpandStep — that runs on step selectors, not flow config).
		appID := fr.script.ExpandVariables(fr.flow.Config.EffectiveAppID())
		if appID != "" {
			if err := ensurer.EnsureSession(appID); err != nil {
				logger.Warn("failed to ensure session: %v", err)
			}
		}
	}

	// Notify flow start
	flowName := fr.detail.Name
	flowFile := filepath.Base(fr.flow.SourcePath)
	if fr.config.OnFlowStart != nil {
		fr.config.OnFlowStart(fr.flowIdx, fr.totalFlows, flowName, flowFile)
	}

	// Mark flow as started
	fr.flowWriter.Start()

	// Declared before the recording defer below so that defer can read the
	// outcome — a recording kept only on failure cannot know, at the time it
	// starts, whether it will be wanted.
	flowStatus := report.StatusPassed

	// --record: capture the whole flow, onFlowComplete hooks included. This
	// defer runs when Run returns, after the hooks. Best-effort
	// throughout: a driver that can't record must not fail the flow.
	if fr.config.Record {
		if recorder, ok := innerDriver.(core.ScreenRecorder); ok {
			if err := recorder.StartScreenRecording(); err != nil {
				logger.Warn("--record: %v — continuing without recording", err)
			} else {
				recordingStart := time.Now()
				defer func() {
					target := fr.flowWriter.RecordingTarget()
					if err := recorder.StopScreenRecording(target); err != nil {
						logger.Warn("--record: failed to save recording: %v", err)
						return
					}
					// A recording can only be made while the flow runs, so
					// on-failure retention is a decision taken afterwards:
					// record everything, keep what turned out to matter.
					if fr.config.RecordMode == "on-failure" && flowStatus == report.StatusPassed {
						if err := os.Remove(target); err != nil && !os.IsNotExist(err) {
							logger.Warn("--video on-failure: could not discard the recording: %v", err)
						}
						return
					}
					fr.flowWriter.SetVideoStart(recordingStart)
					fr.flowWriter.SetVideo()
				}()
			}
		} else {
			logger.Warn("--record: the %s driver does not support screen recording", fr.config.DriverName)
		}
	}

	// Reset any console / page-error noise captured before the first step
	// ran. The CDP browser driver subscribes to Runtime events during
	// construction and the initial navigation to cfg.URL fires events
	// before the user's flow begins — we don't want those polluting the
	// flow's report or double-counting alongside the launchApp navigation.
	// No-op for drivers that don't implement consoleLogReporter.
	resetConsoleLogs(fr.driver)

	// Execute all steps
	var flowError string

	// onFlowComplete runs before the result is final, below. When a panic
	// skips that, it still runs here, as Maestro runs it in a finally
	// (Orchestra.kt:236-272).
	flowCompleteRan := false
	defer func() {
		if !flowCompleteRan {
			// The step that panicked left its steps live: the hooks'
			// steps are not its own.
			fr.live = nil
			fr.runFlowCompleteHooks()
		}
	}()

	// Execute onFlowStart hooks
	if len(fr.flow.Config.OnFlowStart) > 0 {
		fr.subCommands = nil
		for _, step := range fr.flow.Config.OnFlowStart {
			result := fr.executeNestedStep(step)
			if !result.Success && !optionalFailure(step, result) {
				// onFlowStart failed - fail the flow
				errMsg := fmt.Sprintf("onFlowStart failed: %v", result.Error)
				flowStatus = report.StatusFailed
				// The hook's steps go into the report, with the one that
				// failed, and the flow's own commands did not run.
				fr.recordHook(report.HookOnFlowStart)
				fr.flowWriter.SkipRemainingCommands(0)
				// onFlowComplete still runs, as in Maestro, and the flow
				// keeps this error whatever the hook does.
				flowCompleteRan = true
				fr.runFlowCompleteHooks()
				fr.flowWriter.End(report.StatusFailed, errMsg)
				if fr.config.OnFlowEnd != nil {
					fr.config.OnFlowEnd(flowName, false, time.Since(flowStart).Milliseconds(), errMsg)
				}
				return FlowResult{
					ID:           fr.detail.ID,
					Name:         fr.detail.Name,
					SourceFile:   fr.flow.SourcePath,
					Status:       report.StatusFailed,
					Duration:     time.Since(flowStart).Milliseconds(),
					Error:        errMsg,
					StepsTotal:   fr.stepsPassed + fr.stepsFailed + fr.stepsSkipped,
					StepsPassed:  fr.stepsPassed,
					StepsFailed:  fr.stepsFailed,
					StepsSkipped: fr.stepsSkipped,
				}
			}
		}
	}

	fr.recordHook(report.HookOnFlowStart)

	// Pause between top-level steps (--step-delay / flow stepDelay, flow wins).
	stepDelay := fr.config.StepDelay
	if fr.flow.Config.StepDelay != nil {
		stepDelay = *fr.flow.Config.StepDelay
	}

	for i, step := range fr.flow.Steps {
		if i > 0 && stepDelay > 0 {
			time.Sleep(time.Duration(stepDelay) * time.Millisecond)
		}
		// Check context cancellation
		if fr.ctx.Err() != nil {
			fr.flowWriter.SkipRemainingCommands(i)
			flowStatus = report.StatusSkipped
			flowError = "execution cancelled"
			break
		}

		// Counts before the step, for a retry from a pause to start again from.
		passedBefore, failedBefore, skippedBefore := fr.stepsPassed, fr.stepsFailed, fr.stepsSkipped

		stepStatus, stepError, desc, optionalFailed := fr.runTopLevelStep(i, step)

		// --pause-on-failure (#246): a failure that would fail the flow waits
		// here, with the device as it left it, and may be run again.
		for attempt := 1; stepStatus == report.StatusFailed && !optionalFailed &&
			fr.pauseOnFailure(i, desc, stepError, attempt); attempt++ {
			fr.stepsPassed, fr.stepsFailed, fr.stepsSkipped = passedBefore, failedBefore, skippedBefore
			stepStatus, stepError, desc, optionalFailed = fr.runTopLevelStep(i, step)
		}

		// Handle step result
		if stepStatus == report.StatusFailed {
			if optionalFailed {
				// Optional step failure doesn't fail flow
				continue
			}
			// Required step failed - skip remaining and fail flow
			fr.flowWriter.SkipRemainingCommands(i + 1)
			// Count remaining non-compound steps as skipped
			for j := i + 1; j < len(fr.flow.Steps); j++ {
				switch fr.flow.Steps[j].(type) {
				case *flow.RepeatStep, *flow.RetryStep, *flow.RunFlowStep:
					// Compound steps don't count themselves
				default:
					fr.stepsSkipped++
				}
			}
			flowStatus = report.StatusFailed
			flowError = stepError
			break
		}
	}

	// onFlowComplete runs before the result is final. As in Maestro
	// (Orchestra.kt:236-272), a failing hook fails a flow that had passed,
	// and a flow that had failed keeps its own error.
	flowCompleteRan = true
	if hookErr := fr.runFlowCompleteHooks(); hookErr != "" && flowStatus == report.StatusPassed {
		flowStatus = report.StatusFailed
		flowError = hookErr
	}

	// Pull console / page error entries from the driver (web only).
	// Any driver that exposes ConsoleLogReport() — the CDP browser driver
	// does today, others return nothing — surfaces its captured entries
	// into the flow report so users see JS errors without writing an
	// explicit `assertNoJSErrors` / `getConsoleLogs` step.
	consoleLogs := collectConsoleLogs(fr.driver)
	if len(consoleLogs) > 0 {
		fr.flowWriter.SetConsoleLogs(consoleLogs)
	}

	// Opt-in stricter mode: fail the flow if the captured console contains
	// any error / exception entries. Equivalent to running `assertNoJSErrors`
	// at flow end, without requiring the user to add the step explicitly.
	// Only takes effect when the flow's `failOnConsoleError: true` config is
	// set AND the flow didn't already fail for another reason (we don't want
	// to flip status from failed back to a different failure shape).
	if fr.flow.Config.FailOnConsoleError && flowStatus != report.StatusFailed {
		if msg := jsErrorSummary(consoleLogs); msg != "" {
			flowStatus = report.StatusFailed
			flowError = msg
		}
	}

	// Mark flow as complete. Pass the flow-level error so the report picks
	// up failures that didn't originate from a command (e.g.
	// failOnConsoleError or runFlow timeout) — End() falls back to this
	// when no command-level error is present.
	fr.flowWriter.End(flowStatus, flowError)

	// Calculate duration
	flowDuration := time.Since(flowStart).Milliseconds()

	// Notify flow end
	if fr.config.OnFlowEnd != nil {
		fr.config.OnFlowEnd(flowName, flowStatus == report.StatusPassed, flowDuration, flowError)
	}

	logger.Info("=== Flow completed: %s (status: %s, duration: %dms, passed: %d, failed: %d, skipped: %d) ===",
		flowName, flowStatus, flowDuration, fr.stepsPassed, fr.stepsFailed, fr.stepsSkipped)

	return FlowResult{
		ID:           fr.detail.ID,
		Name:         fr.detail.Name,
		SourceFile:   fr.flow.SourcePath,
		Status:       flowStatus,
		Duration:     flowDuration,
		Error:        flowError,
		StepsTotal:   fr.stepsPassed + fr.stepsFailed + fr.stepsSkipped,
		StepsPassed:  fr.stepsPassed,
		StepsFailed:  fr.stepsFailed,
		StepsSkipped: fr.stepsSkipped,
	}
}

// runTopLevelStep runs the flow's step idx, reports it and counts it. It
// returns the step's status and error, its title as the console shows it, and
// whether a failure lets the flow go on because the step is optional.
func (fr *FlowRunner) runTopLevelStep(idx int, step flow.Step) (report.Status, string, string, bool) {
	// Describe before executing: expansion rewrites the step in place, and
	// the description is what the console shows.
	describe, desc := fr.stepNames(step)

	// Execute step
	stepStatus, stepError, stepDuration, optionalFailed := fr.executeStep(idx, step)

	// The report described the step before the run, with every ${NAME}
	// as written; give it the flow values that are known now.
	if describe != step.Describe() {
		fr.flowWriter.CommandYAML(idx, describe)
	}

	// Notify step complete
	if fr.config.OnStepComplete != nil {
		fr.config.OnStepComplete(idx, desc, stepStatus != report.StatusFailed, stepDuration, stepError)
	}

	// Track step counts (compound steps like runFlow/repeat/retry don't count themselves,
	// their sub-steps are counted individually in executeNestedStep)
	isCompoundStep := false
	switch step.(type) {
	case *flow.RepeatStep, *flow.RetryStep, *flow.RunFlowStep:
		isCompoundStep = true
	}
	if !isCompoundStep {
		switch stepStatus {
		case report.StatusPassed:
			fr.stepsPassed++
		case report.StatusFailed:
			fr.stepsFailed++
		case report.StatusSkipped:
			fr.stepsSkipped++
		}
	}
	return stepStatus, stepError, desc, optionalFailed
}

// runFlowCompleteHooks runs the flow's onFlowComplete steps and returns why
// they failed, or "" when they passed. Maestro runs the hook through
// executeCommands (Orchestra.kt:237-256), which stops at the first failing
// step that is not optional, and so does this.
func (fr *FlowRunner) runFlowCompleteHooks() string {
	if len(fr.flow.Config.OnFlowComplete) == 0 {
		return ""
	}
	// The hook's steps are its own: a step that panicked may have left the
	// steps of its runFlow here, and they stay that step's.
	stepSubs := fr.subCommands
	fr.subCommands = nil
	defer func() {
		fr.recordHook(report.HookOnFlowComplete)
		fr.subCommands = stepSubs
	}()
	for _, step := range fr.flow.Config.OnFlowComplete {
		result := fr.executeNestedStep(step)
		if !result.Success && !optionalFailure(step, result) {
			errMsg := fmt.Sprintf("onFlowComplete failed: %v", result.Error)
			logger.Warn("%s", errMsg)
			return errMsg
		}
	}
	return ""
}

// recordHook puts the steps a hook has just run into the flow's report and
// clears them, so they are not taken for the next step's.
func (fr *FlowRunner) recordHook(hook string) {
	if len(fr.subCommands) > 0 && fr.flowWriter != nil {
		fr.flowWriter.SetHookCommands(hook, fr.subCommands)
	}
	fr.subCommands = nil
}

// expressionError is a ${...} that threw. Unlike a command's own failure, it
// fails the flow even when the step is optional: Maestro turns only a
// MaestroException into a warning, not a JsEvaluationException.
type expressionError struct{ error }

func (e expressionError) Unwrap() error { return e.error }

// expressionFailed is the result of a step whose ${...} threw: the step fails
// with the JavaScript error and does not run, as in Maestro. A timeout whose
// ${...} is not a number fails it the same way, but an optional step's
// failure lets the flow go on, as Maestro's InvalidCommand does (a warning
// there): see numberError.
func expressionFailed(err error) *core.CommandResult {
	var number numberError
	if !errors.As(err, &number) || !number.optionalForgives {
		err = expressionError{err}
	}
	return &core.CommandResult{Success: false, Error: err, Message: err.Error()}
}

// optionalFailure reports whether a failed step lets its flow go on because
// it is optional. One whose ${...} threw does not (see expressionError).
func optionalFailure(step flow.Step, result *core.CommandResult) bool {
	return step.IsOptional() && !errors.As(result.Error, new(expressionError))
}

// runStep routes an expanded step to its handler. A takeScreenshot puts the
// picture it saved in artifacts.
func (fr *FlowRunner) runStep(idx int, step flow.Step, artifacts *report.CommandArtifacts) *core.CommandResult {
	// Execute step - route to appropriate handler
	var result *core.CommandResult

	switch s := step.(type) {
	// JS/Scripting steps - handled by ScriptEngine
	case *flow.DefineVariablesStep:
		result = fr.script.ExecuteDefineVariables(s)
	case *flow.RunScriptStep:
		result = fr.executeRunScript(s)
	case *flow.RunShellStep:
		result = fr.executeRunShell(s)
	case *flow.EvalScriptStep:
		result = fr.script.ExecuteEvalScript(s)
	case *flow.AssertTrueStep:
		result = fr.script.ExecuteAssertTrue(s)
	case *flow.AssertConditionStep:
		result = fr.script.ExecuteAssertCondition(fr.ctx, s, fr.driver)

	// Flow control steps - handled by FlowRunner
	// Clear sub-commands before compound step execution
	case *flow.RepeatStep:
		fr.subCommands = nil
		result = fr.executeRepeat(s)
	case *flow.RetryStep:
		fr.subCommands = nil
		result = fr.executeRetry(s)
	case *flow.RunFlowStep:
		fr.subCommands = nil
		result = fr.executeRunFlow(s)

	// App lifecycle steps - inject flow's appId/url if not specified.
	// executeStep's ExpandStep runs BEFORE the config copy, so any ${VAR} in the
	// flow's top-level `appId:` would otherwise leak through unexpanded.
	// Re-expand after the copy so CLI -e variables substitute correctly.
	case *flow.LaunchAppStep:
		if s.AppID == "" {
			s.AppID = fr.flow.Config.EffectiveAppID()
		}
		s.AppID = fr.script.ExpandVariables(s.AppID)
		result = fr.driver.Execute(step)
	case *flow.StopAppStep:
		if s.AppID == "" {
			s.AppID = fr.flow.Config.EffectiveAppID()
		}
		s.AppID = fr.script.ExpandVariables(s.AppID)
		result = fr.driver.Execute(step)
	case *flow.KillAppStep:
		if s.AppID == "" {
			s.AppID = fr.flow.Config.EffectiveAppID()
		}
		s.AppID = fr.script.ExpandVariables(s.AppID)
		result = fr.driver.Execute(step)
	case *flow.ClearStateStep:
		if s.AppID == "" {
			s.AppID = fr.flow.Config.EffectiveAppID()
		}
		s.AppID = fr.script.ExpandVariables(s.AppID)
		result = fr.driver.Execute(step)
	case *flow.SetPermissionsStep:
		// Same defaulting as the steps above. Without it a `setPermissions`
		// that omits appId — the form the docs show, since the flow already
		// declares one — reached the driver with an empty app and failed.
		if s.AppID == "" {
			s.AppID = fr.flow.Config.EffectiveAppID()
		}
		s.AppID = fr.script.ExpandVariables(s.AppID)
		result = fr.driver.Execute(step)

	// EvalBrowserScript - execute JS in browser, store output variable
	case *flow.EvalBrowserScriptStep:
		result = fr.driver.Execute(step)
		if result.Success && s.Output != "" {
			if val, ok := result.Data.(string); ok {
				fr.script.SetVariable(s.Output, val)
			}
		}

	// RunBrowserScript - execute JS file in browser, store output variable
	case *flow.RunBrowserScriptStep:
		result = fr.driver.Execute(step)
		if result.Success && s.Output != "" {
			if val, ok := result.Data.(string); ok {
				fr.script.SetVariable(s.Output, val)
			}
		}

	// EvalWebViewScript - execute JS in mobile WebView, store output variable
	case *flow.EvalWebViewScriptStep:
		result = fr.driver.Execute(step)
		if result.Success && s.Output != "" {
			if val, ok := result.Data.(string); ok {
				fr.script.SetVariable(s.Output, val)
			}
		}

	// RunWebViewScript - execute JS file in mobile WebView, store output variable
	case *flow.RunWebViewScriptStep:
		result = fr.driver.Execute(step)
		if result.Success && s.Output != "" {
			if val, ok := result.Data.(string); ok {
				fr.script.SetVariable(s.Output, val)
			}
		}

	// GetConsoleLogs - execute and store output variable
	case *flow.GetConsoleLogsStep:
		result = fr.driver.Execute(step)
		if result.Success && s.Output != "" {
			if val, ok := result.Data.(string); ok {
				fr.script.SetVariable(s.Output, val)
			}
		}

	// GetCookies - execute and store output variable
	case *flow.GetCookiesStep:
		result = fr.driver.Execute(step)
		if result.Success && s.Output != "" {
			if val, ok := result.Data.(string); ok {
				fr.script.SetVariable(s.Output, val)
			}
		}

	// WaitForRequest - execute and store output variable (request body)
	case *flow.WaitForRequestStep:
		result = fr.driver.Execute(step)
		if result.Success && s.Output != "" {
			if val, ok := result.Data.(string); ok {
				fr.script.SetVariable(s.Output, val)
			}
		}

	// CopyTextFrom - delegate to driver and sync copied text to script engine
	case *flow.CopyTextFromStep:
		result = fr.driver.Execute(step)
		if result.Success && result.Data != nil {
			if text, ok := result.Data.(string); ok {
				fr.script.SetCopiedText(text)
			}
		}

	// TakeScreenshot - delegate to driver, then save the returned PNG data
	case *flow.TakeScreenshotStep:
		var reportPath string
		result, reportPath = fr.executeTakeScreenshot(s, idx)
		if reportPath != "" {
			artifacts.ScreenshotAfter = reportPath
		}

	case *flow.AssertScreenshotStep:
		result = fr.executeAssertScreenshot(s, idx)

	// SetClipboard - set it on the device and keep the text for pasteText
	case *flow.SetClipboardStep:
		result = fr.executeSetClipboard(s)

	// PasteText - use in-memory copiedText first, clipboard as fallback
	case *flow.PasteTextStep:
		result = fr.executePasteText(s)

	// Tap steps - apply repeat/delay/retry/settle options
	case *flow.TapOnStep, *flow.DoubleTapOnStep, *flow.LongPressOnStep:
		opts, _ := extractTapOptions(step)
		result = fr.executeTapWithOptions(step, opts)

	// travel - walked here with setLocation, so every driver that can set
	// the location can travel.
	case *flow.TravelStep:
		result = fr.executeTravel(s)

	// Plain time delay - handled here, no driver involved. Honours run
	// cancellation so Ctrl-C during a long wait stops the run promptly.
	case *flow.WaitStep:
		result = fr.executeWait(s)

	// All other steps - delegate to driver
	default:
		result = fr.driver.Execute(step)
	}
	return result
}

// executeStep executes a single step and updates the report.
// Returns status, error message, duration in milliseconds, and whether a
// failure lets the flow go on because the step is optional (optionalFailure).
func (fr *FlowRunner) executeStep(idx int, step flow.Step) (report.Status, string, int64, bool) {
	stepStart := time.Now()
	defer fr.markInteraction(step)

	logger.Debug("Executing step %d: %s", idx, fr.maskTypedName(step, step.Describe()))

	// Mark step as started
	fr.flowWriter.CommandStart(idx)

	// Step-level platform gate: a step with `platform: ios|android|web` runs
	// only on that platform and is skipped elsewhere (Maestro #1353).
	if gate := step.PlatformGate(); gate != "" {
		if info := fr.driver.GetPlatformInfo(); info != nil && !strings.EqualFold(info.Platform, gate) {
			logger.Debug("Skipping step %d: platform gate %q != driver platform %q", idx, gate, info.Platform)
			fr.flowWriter.CommandEnd(idx, report.StatusSkipped, nil, nil, report.CommandArtifacts{})
			return report.StatusSkipped, "", time.Since(stepStart).Milliseconds(), false
		}
	}

	// Determine what artifacts to capture
	captureAlways := fr.config.Artifacts == ArtifactAlways
	captureOnFailure := fr.config.Artifacts == ArtifactOnFailure

	// Capture before screenshot if configured
	var artifacts report.CommandArtifacts
	if captureAlways {
		artifacts = fr.captureArtifacts(idx, "before", false)
	}

	// Expand variables in a copy: the flow keeps the ${...} template for the
	// next time this step runs (a count: rerun reuses the parsed flow). A
	// ${...} that throws fails the step and nothing runs, as in Maestro.
	step = cloneForRun(step)
	var result *core.CommandResult
	if err := fr.script.ExpandStep(step); err != nil {
		result = expressionFailed(err)
	} else {
		switch step.(type) {
		case *flow.RepeatStep, *flow.RetryStep, *flow.RunFlowStep:
			fr.live = &liveSteps{cmd: idx}
		}
		result = fr.runStep(idx, step, &artifacts)
		fr.live = nil
	}
	result = fr.maskTypedResult(step, result)

	stepDuration := time.Since(stepStart).Milliseconds()

	// Determine status and error
	var status report.Status
	var errorInfo *report.Error
	var errorMsg string

	if result.Success && fr.conditionSkipped {
		// Its when: was false. Maestro reports the step skipped, not passed
		// (CommandSkipped in Orchestra.kt's runFlowCommand and runScriptCommand).
		status = report.StatusSkipped
		logger.Debug("Step %d skipped (when condition not met): %s", idx, fr.maskTypedName(step, step.Describe()))
	} else if result.Success {
		status = report.StatusPassed
		logger.Debug("Step %d completed successfully (%dms): %s", idx, stepDuration, fr.maskTypedName(step, step.Describe()))
	} else {
		status = report.StatusFailed
		errorInfo = commandResultToError(result)
		if errorInfo != nil {
			errorMsg = errorInfo.Message
		}
		// Enrich error with WebView/CDP context
		if errorInfo != nil {
			cdpAvailable := false
			if provider, ok := fr.driver.(core.CDPStateProvider); ok {
				if cdp := provider.CDPState(); cdp != nil && cdp.Available {
					enrichErrorWithCDP(errorInfo, cdp)
					cdpAvailable = true
				}
			}
			// If CDP is not available, do an on-demand WebView check.
			// This is ~30ms (accessibility tree scan) — acceptable on failure.
			if !cdpAvailable {
				if detector, ok := fr.driver.(core.WebViewDetector); ok {
					if wv, err := detector.DetectWebView(); err == nil && wv != nil {
						enrichErrorWithWebView(errorInfo, wv)
					}
				}
			}
		}
		logger.Error("Step %d failed (%dms): %s - Error: %s", idx, stepDuration, fr.maskTypedName(step, step.Describe()), errorMsg)
	}

	// Capture after screenshot (on failure or always). The view hierarchy is
	// only worth the extra device round-trips on a FAILED step — it is the
	// post-mortem for a failure — so `--artifacts always` no longer dumps a
	// hierarchy on every passing step.
	shouldCaptureAfter := captureAlways || (captureOnFailure && !result.Success)
	if shouldCaptureAfter {
		afterArtifacts := fr.captureArtifacts(idx, "after", !result.Success)
		// Don't clobber a screenshot a takeScreenshot step already produced
		// for this command with the generic after-capture.
		if artifacts.ScreenshotAfter == "" {
			artifacts.ScreenshotAfter = afterArtifacts.ScreenshotAfter
		}
		artifacts.ViewHierarchy = afterArtifacts.ViewHierarchy
	}

	// Convert element info
	var element *report.Element
	if result.Element != nil {
		element = commandResultToElement(result)
	}

	fr.flowWriter.CommandLogs(idx, fr.script.TakeConsoleLogs())
	fr.flowWriter.CommandMessage(idx, outcomeMessage(step, result))

	// Update report - use CommandEndWithSubs for compound steps
	switch step.(type) {
	case *flow.RepeatStep, *flow.RetryStep, *flow.RunFlowStep:
		fr.flowWriter.CommandEndWithSubs(idx, status, element, errorInfo, artifacts, fr.subCommands)
		fr.subCommands = nil // Clear after use
	default:
		fr.flowWriter.CommandEnd(idx, status, element, errorInfo, artifacts)
	}

	return status, errorMsg, stepDuration, !result.Success && optionalFailure(step, result)
}

func (fr *FlowRunner) executeTakeScreenshot(
	step *flow.TakeScreenshotStep,
	commandIndex int,
) (*core.CommandResult, string) {
	result := fr.driver.Execute(step)
	if !result.Success {
		return result, ""
	}

	data, ok := result.Data.([]byte)
	if !ok || len(data) == 0 {
		return result, ""
	}

	requestedPath := ""
	if step.Path != "" {
		requestedPath = fr.script.ResolvePath(step.Path)
		if filepath.Ext(requestedPath) == "" {
			requestedPath += ".png"
		}
		if err := os.MkdirAll(filepath.Dir(requestedPath), 0o755); err != nil {
			err = fmt.Errorf("create screenshot directory for %q: %w", requestedPath, err)
			return &core.CommandResult{Success: false, Error: err, Message: err.Error()}, ""
		}
		if err := os.WriteFile(requestedPath, data, 0o644); err != nil {
			err = fmt.Errorf("write screenshot %q: %w", requestedPath, err)
			return &core.CommandResult{Success: false, Error: err, Message: err.Error()}, ""
		}
	}

	reportName := ""
	if step.Path != "" {
		reportName = filepath.Base(step.Path)
	}
	reportPath, reportErr := fr.flowWriter.SaveNamedScreenshot(commandIndex, reportName, data)
	if reportErr != nil {
		logger.Warn("Failed to save screenshot report artifact: %v", reportErr)
	}

	if requestedPath != "" {
		result.Message = fmt.Sprintf("Screenshot saved: %s", requestedPath)
	} else if reportErr == nil {
		result.Message = fmt.Sprintf("Screenshot saved: %s", filepath.Base(reportPath))
	}
	return result, reportPath
}

// screenshotSettleThreshold matches waitForAnimationToEnd: two frames within
// 0.5% of each other count as the same frame.
const screenshotSettleThreshold = 0.005

// screenshotSettleTimeout bounds the wait. A screen that never settles — a
// spinner, a video, a blinking caret — must not hang the step, so this falls
// through to comparing whatever was captured last rather than failing.
// A variable so tests can exercise the give-up path without a real wait.
var screenshotSettleTimeout = 2 * time.Second

// captureSettledScreenshot re-captures until two consecutive frames agree,
// which is what makes a screenshot comparison reproducible: capturing mid
// animation produces a baseline nothing will ever match again, and the
// resulting failure looks like a real visual regression.
//
// The drivers already do this for waitForAnimationToEnd; assertScreenshot was
// simply never wired to it. Doing it here covers every driver at once.
func (fr *FlowRunner) captureSettledScreenshot(step *flow.AssertScreenshotStep) *core.CommandResult {
	deadline := time.Now().Add(screenshotSettleTimeout)

	result := fr.driver.Execute(step)
	if !result.Success {
		return result
	}
	prev, ok := result.Data.([]byte)
	if !ok || len(prev) == 0 {
		return result // let the caller report the empty-capture error
	}

	for time.Now().Before(deadline) {
		next := fr.driver.Execute(step)
		if !next.Success {
			return result // a failed re-capture is not worse than the frame we hold
		}
		curr, ok := next.Data.([]byte)
		if !ok || len(curr) == 0 {
			return result
		}
		if core.ImageDifference(prev, curr) <= screenshotSettleThreshold {
			return next
		}
		prev = curr
		result = next
	}
	return result
}

// assertScreenshotDiffPath returns where an assertScreenshot diff image should
// be written. For a top-level step (cmdIdx >= 0) it goes into the report
// assets so it travels with the report; a nested step (cmdIdx < 0) has no
// report command entry, so it keeps Maestro's sidecar-beside-the-reference
// location.
func (fr *FlowRunner) assertScreenshotDiffPath(cmdIdx int, referencePath string) (absDiff, relDiff string) {
	if cmdIdx >= 0 {
		return fr.flowWriter.ScreenshotDiffPath(cmdIdx)
	}
	p := core.DiffScreenshotPath(referencePath)
	return p, p
}

func (fr *FlowRunner) executeAssertScreenshot(step *flow.AssertScreenshotStep, cmdIdx int) *core.CommandResult {
	result := fr.captureSettledScreenshot(step)
	if !result.Success {
		return result
	}

	capturedData, ok := result.Data.([]byte)
	if !ok || len(capturedData) == 0 {
		err := fmt.Errorf("screenshot capture returned no image data")
		return &core.CommandResult{
			Success: false,
			Error:   err,
			Message: err.Error(),
		}
	}

	referencePath := fr.script.ResolvePath(step.Path)
	if filepath.Ext(referencePath) == "" {
		referencePath += ".png"
	}

	// Reject a reference path that escapes both the flow directory and the
	// project root — a baseline/diff must not be written outside the workspace
	// via `..` traversal (Maestro #3459).
	if err := validateArtifactPath(referencePath, fr.script.FlowDir()); err != nil {
		return &core.CommandResult{
			Success: false,
			Error:   err,
			Message: err.Error(),
		}
	}

	referenceData, err := os.ReadFile(referencePath)
	if err != nil {
		if !os.IsNotExist(err) {
			err = fmt.Errorf("read reference screenshot %q: %w", referencePath, err)
			return &core.CommandResult{
				Success: false,
				Error:   err,
				Message: err.Error(),
			}
		}
		if writeErr := writeScreenshotBaseline(referencePath, capturedData); writeErr != nil {
			return &core.CommandResult{
				Success: false,
				Error:   writeErr,
				Message: writeErr.Error(),
			}
		}
		return &core.CommandResult{
			Success: true,
			Message: fmt.Sprintf("Baseline screenshot created: %s", referencePath),
			Data:    capturedData,
		}
	}

	if fr.config.UpdateScreenshots {
		if writeErr := writeScreenshotBaseline(referencePath, capturedData); writeErr != nil {
			return &core.CommandResult{
				Success: false,
				Error:   writeErr,
				Message: writeErr.Error(),
			}
		}
		return &core.CommandResult{
			Success: true,
			Message: fmt.Sprintf("Baseline screenshot updated: %s", referencePath),
			Data:    capturedData,
		}
	}

	stats, err := core.CompareImages(referenceData, capturedData)
	if err != nil {
		// A comparison that never ran writes no diff image, so any _diff.png
		// left by an earlier run stays on disk — and it shows the *previous*
		// failure, or none at all. Users following the "check the diff image"
		// hint then see a picture that looks identical to the capture and
		// conclude the runner is lying (#138). Clear it so the artifact can't
		// contradict the error beside it.
		absDiff, _ := fr.assertScreenshotDiffPath(cmdIdx, referencePath)
		// Clear the managed diff (report assets for a top-level step) and any
		// legacy sidecar diff beside the reference, so neither location keeps a
		// stale image contradicting this error.
		for _, stale := range []string{absDiff, core.DiffScreenshotPath(referencePath)} {
			if rmErr := os.Remove(stale); rmErr != nil && !os.IsNotExist(rmErr) {
				logger.Warn("Failed to remove stale screenshot diff %s: %v", stale, rmErr)
			}
		}
		err = fmt.Errorf("compare screenshot with %q: %w", referencePath, err)
		msg := err.Error()
		if errors.Is(err, core.ErrScreenshotSizeMismatch) && step.CropOn == nil {
			// A whole-screen baseline only changes size with the screen: it
			// was recorded on another device, simulator or display scale.
			msg += " — the baseline was recorded on a screen of another size" +
				" (a different device, simulator or display scale); re-record it" +
				" on this device with --update-screenshots, or keep one baseline" +
				" per device"
		}
		if step.CropOn != nil {
			// A cropped baseline is only ever as stable as the element's
			// rendered size, so name that cause rather than leaving the user to
			// guess why two runs of the same flow disagree on dimensions.
			msg += " — the cropOn element rendered at a different size than when" +
				" the baseline was captured; re-record it with --update-screenshots" +
				" if the new size is correct"
		}
		return &core.CommandResult{
			Success: false,
			Error:   err,
			Message: msg,
		}
	}
	matchPercentage := stats.MatchPercentage

	if matchPercentage < step.ThresholdPercentage {
		absDiff, relDiff := fr.assertScreenshotDiffPath(cmdIdx, referencePath)
		diffHint := ""
		if writeErr := core.WriteScreenshotDiff(referenceData, capturedData, absDiff); writeErr != nil {
			logger.Warn("Failed to write screenshot diff: %v", writeErr)
		} else {
			diffHint = fmt.Sprintf(". Check the diff image at %s", relDiff)
		}
		// Print enough decimals that a near-miss can't render as "100.00% is
		// below threshold 100.00%", and name the differing pixel count so a
		// sub-rounding difference is legible as a real one (#138).
		decimals := core.MatchDecimals(matchPercentage, step.ThresholdPercentage)
		pixels := fmt.Sprintf(
			"%d of %d pixels differ",
			stats.DifferingPixels,
			stats.TotalPixels,
		)
		err = fmt.Errorf(
			"screenshot match %.*f%% is below threshold %.*f%% (%s)",
			decimals, matchPercentage,
			decimals, step.ThresholdPercentage,
			pixels,
		)
		return &core.CommandResult{
			Success: false,
			Error:   err,
			Message: fmt.Sprintf(
				"Screenshot mismatch: %.*f%% match (threshold: %.*f%%, %s)%s",
				decimals, matchPercentage,
				decimals, step.ThresholdPercentage,
				pixels,
				diffHint,
			),
		}
	}

	return &core.CommandResult{
		Success: true,
		Message: fmt.Sprintf(
			"Screenshot matches: %.2f%% (threshold: %.2f%%)",
			matchPercentage,
			step.ThresholdPercentage,
		),
		Data: capturedData,
	}
}

// validateArtifactPath rejects a screenshot baseline/diff path that escapes
// the workspace via `..` traversal. It is permitted to live under the flow
// directory or under the project root (cwd) — so a shared `../baselines`
// layout still works — but not above both (Maestro #3459). A path is only
// rejected when it demonstrably escapes; if neither root can be resolved the
// path is allowed (fail-open, since this is defense-in-depth for local YAML).
func validateArtifactPath(path, flowDir string) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil
	}
	abs = filepath.Clean(abs)

	within := func(root string) bool {
		if root == "" {
			return false
		}
		absRoot, err := filepath.Abs(root)
		if err != nil {
			return false
		}
		rel, err := filepath.Rel(absRoot, abs)
		if err != nil {
			return false
		}
		return rel == "." || !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && rel != ".."
	}

	if within(flowDir) {
		return nil
	}
	if cwd, err := os.Getwd(); err == nil && within(cwd) {
		return nil
	}
	// If we couldn't establish any root to compare against, don't block.
	if flowDir == "" {
		if _, err := os.Getwd(); err != nil {
			return nil
		}
	}
	return fmt.Errorf("screenshot path %q escapes the workspace (path traversal not allowed)", path)
}

func writeScreenshotBaseline(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create screenshot baseline directory for %q: %w", path, err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("write screenshot baseline %q: %w", path, err)
	}
	return nil
}

// maxPrepareScanDepth bounds runFlow expansion during pre-session scanning so a
// cyclic or deeply nested subflow graph can't loop forever.
const maxPrepareScanDepth = 10

// collectStepsForPrepare returns the steps a FlowAware driver should inspect
// before session creation, in execution order: the onFlowStart hook steps
// followed by the body, with runFlow subflows (inline and file-based) expanded
// inline. This lets the WDA driver find the launchApp that actually launches the
// app — and its permissions — even when it lives in onFlowStart or a runFlow
// subflow, instead of only the main body (#108). On a physical iOS device that
// gap left defaultAlertAction empty, so system permission dialogs weren't
// auto-accepted and could wedge the device; it also diverged from the simulator.
//
// onFlowStart comes first so a driver that takes the first launchApp selects the
// one reached first at runtime. runFlow wrappers are dropped and their children
// inlined; file-based subflows are parsed best-effort (parse errors are ignored
// here — they surface during execution). A visited set + depth cap guard cycles.
//
// retry and repeat are expanded the same way, and so is a runFlow's else
// branch, since a launchApp inside them runs too: a flow whose only launchApp
// sat in a retry got no alert handling. A file named inside a subflow file
// resolves against the subflow file's own directory, as it does when it runs,
// not against the top flow's.
func (fr *FlowRunner) collectStepsForPrepare() []flow.Step {
	var out []flow.Step
	seen := make(map[string]bool)

	var expand func(steps []flow.Step, dir string, depth int)
	// expandFile parses a flow file named by a flow in dir and expands its
	// steps against the file's own directory.
	expandFile := func(file, dir string, depth int) {
		if file == "" {
			return
		}
		path := file
		if !filepath.IsAbs(path) && dir != "" {
			path = filepath.Join(dir, path)
		}
		if seen[path] {
			return
		}
		seen[path] = true
		if sub, err := flow.ParseFile(path); err == nil {
			// A file run by runFlow or retry runs its own hooks around its
			// steps (executeSubFlow), so a launchApp in them is scanned too.
			expand(sub.Config.OnFlowStart, filepath.Dir(path), depth+1)
			expand(sub.Steps, filepath.Dir(path), depth+1)
			expand(sub.Config.OnFlowComplete, filepath.Dir(path), depth+1)
		}
	}
	expand = func(steps []flow.Step, dir string, depth int) {
		if depth > maxPrepareScanDepth {
			return
		}
		for _, s := range steps {
			switch st := s.(type) {
			case *flow.RunFlowStep:
				expand(st.Steps, dir, depth+1)
				expandFile(st.File, dir, depth)
				expand(st.ElseSteps, dir, depth+1)
				expandFile(st.ElseFile, dir, depth)
			case *flow.RetryStep:
				expand(st.Steps, dir, depth+1)
				expandFile(st.File, dir, depth)
			case *flow.RepeatStep:
				expand(st.Steps, dir, depth+1)
			default:
				out = append(out, s)
			}
		}
	}

	expand(fr.flow.Config.OnFlowStart, fr.script.FlowDir(), 0)
	expand(fr.flow.Steps, fr.script.FlowDir(), 0)
	return out
}

// outcomeMessage is the message of a passed step whose outcome passing alone
// does not tell: an airplane mode step that found the switch already in the
// wanted state, or was skipped on a simulator (#252). It goes in the report
// and the console output; "" for any other step.
func outcomeMessage(step flow.Step, result *core.CommandResult) string {
	if result == nil || !result.Success || result.Message == "" {
		return ""
	}
	switch step.(type) {
	case *flow.SetAirplaneModeStep, *flow.ToggleAirplaneModeStep:
		logger.Info("%s: %s", step.Type(), result.Message)
		return result.Message
	}
	return ""
}

// maxWhileIterations caps a while loop that has neither times nor timeout.
// Maestro has no cap (Int.MAX_VALUE); ours stops a loop whose condition
// never changes, and says so.
const maxWhileIterations = 1000

// executeRepeat handles repeat step execution.
//
// timeout (ms) ends the loop once that much time has passed since it
// started: no new iteration starts after it, the one running finishes, and
// the repeat passes. It works with times and with while; with while and no
// times it replaces the maxWhileIterations cap.
func (fr *FlowRunner) executeRepeat(step *flow.RepeatStep) *core.CommandResult {
	hasWhile := step.While.Visible != nil || step.While.NotVisible != nil || step.While.Script != ""

	timeoutMs, err := fr.script.ParseIntStrict(step.Timeout, 0)
	if err != nil || timeoutMs < 0 {
		if err == nil {
			err = fmt.Errorf("must not be negative, got %d", timeoutMs)
		}
		return &core.CommandResult{
			Success: false,
			Error:   err,
			Message: fmt.Sprintf("repeat: invalid 'timeout' value: %v", err),
		}
	}

	defaultTimes := 1
	capped := false
	if hasWhile && step.Times == "" {
		if timeoutMs > 0 {
			defaultTimes = math.MaxInt
		} else {
			defaultTimes = maxWhileIterations
			capped = true
		}
	}
	times, err := fr.script.ParseIntStrict(step.Times, defaultTimes)
	if err != nil {
		return &core.CommandResult{
			Success: false,
			Error:   err,
			Message: fmt.Sprintf("repeat: invalid 'times' value: %v", err),
		}
	}
	if times <= 0 {
		times = 1
	}

	start := time.Now()
	timeout := time.Duration(timeoutMs) * time.Millisecond
	ran := 0
	for ; ran < times; ran++ {
		// Check context
		if fr.ctx.Err() != nil {
			return &core.CommandResult{
				Success: false,
				Error:   fr.ctx.Err(),
				Message: "Repeat cancelled",
			}
		}

		if timeout > 0 && ran > 0 && time.Since(start) >= timeout {
			return &core.CommandResult{
				Success: true,
				Message: fmt.Sprintf("Repeat stopped at its %dms timeout (%d iterations)", timeoutMs, ran),
			}
		}

		// Check while condition. Expand a fresh copy of the condition each
		// iteration: step.While keeps the pristine ${...} template so a loop
		// body that mutates the interpolated variable is picked up next pass
		// (in-place expansion would replace the template after iteration 1).
		if hasWhile {
			whileCond := step.While
			if err := fr.script.ExpandCondition(&whileCond); err != nil {
				return expressionFailed(err)
			}
			met, err := fr.script.CheckCondition(fr.ctx, whileCond, fr.driver)
			if err != nil {
				return expressionFailed(err)
			}
			if !met {
				break // Condition no longer met
			}
		}

		// Execute nested steps
		for _, nestedStep := range step.Steps {
			result := fr.executeNestedStep(nestedStep)
			if !result.Success && !optionalFailure(nestedStep, result) {
				return result
			}
		}

		// Brief settle delay for while loops — gives the UI/accessibility tree
		// time to update after actions before re-checking the condition
		if hasWhile {
			settled := false
			if f, ok := core.Unwrap(fr.driver).(interface{ ApksimSettle() bool }); ok && f.ApksimSettle() {
				settled = true
			}
			if !settled {
				time.Sleep(300 * time.Millisecond)
			}
		}
	}

	if capped && ran == times {
		logger.Warn("repeat: while condition still true after %d iterations; stopped (set times: or timeout: to change this)", maxWhileIterations)
		return &core.CommandResult{
			Success: true,
			Message: fmt.Sprintf("Repeat stopped after %d iterations with its while condition still true", ran),
		}
	}
	return &core.CommandResult{
		Success: true,
		Message: fmt.Sprintf("Repeat completed (%d iterations)", ran),
	}
}

// maxRetriesAllowed caps retry's maxRetries, as Maestro's MAX_RETRIES_ALLOWED
// does (Orchestra.kt:1844).
const maxRetriesAllowed = 3

// retryAttempts is how many times a retry runs its commands: the first run
// plus one per retry. maxRetries is read as Maestro reads it (Orchestra.kt:934
// and 939-955): unset or not an integer is 1, more than 3 is 3, and a negative
// value runs nothing, because Maestro's `while (attempt <= maxRetries)` never
// starts.
func (fr *FlowRunner) retryAttempts(raw string) int {
	maxRetries := 1
	if expanded := fr.script.ExpandVariables(raw); expanded != "" {
		if n, err := strconv.Atoi(expanded); err == nil {
			maxRetries = n
		} else {
			logger.Warn("retry: maxRetries %q is not an integer, so it is 1, as in Maestro", expanded)
		}
	}
	if maxRetries > maxRetriesAllowed {
		maxRetries = maxRetriesAllowed
	}
	if maxRetries < 0 {
		return 0
	}
	return maxRetries + 1
}

// retryExhausted is the result of a retry that ran out of attempts. With no
// attempt at all (a negative maxRetries) Maestro's command completes without
// running anything, so that one passes.
func retryExhausted(lastErr error, attempts int) *core.CommandResult {
	if attempts == 0 {
		return &core.CommandResult{
			Success: true,
			Message: "Retry ran no attempts (maxRetries is negative)",
		}
	}
	return &core.CommandResult{
		Success: false,
		Error:   lastErr,
		Message: fmt.Sprintf("Retry failed after %d attempts", attempts),
	}
}

// executeRetry handles retry step execution.
func (fr *FlowRunner) executeRetry(step *flow.RetryStep) *core.CommandResult {
	attempts := fr.retryAttempts(step.MaxRetries)

	// Apply env variables with restore
	restore, err := fr.script.withEnvVars(step.Env)
	defer restore()
	if err != nil {
		return expressionFailed(err)
	}

	// If file is specified, load and execute that flow
	if step.File != "" && len(step.Steps) == 0 {
		filePath := fr.script.ResolvePath(step.File)
		subFlow, err := flow.ParseFile(filePath)
		if err != nil {
			return &core.CommandResult{
				Success: false,
				Error:   err,
				Message: fmt.Sprintf("Failed to parse flow file: %s", filePath),
			}
		}
		warnNestedSuite(subFlow)
		return fr.executeSubFlowWithRetry(*subFlow, attempts)
	}

	// Execute inline steps with retry
	var lastErr error
	for attempt := 1; attempt <= attempts; attempt++ {
		if fr.ctx.Err() != nil {
			return &core.CommandResult{
				Success: false,
				Error:   fr.ctx.Err(),
				Message: "Retry cancelled",
			}
		}

		success := true
		for _, nestedStep := range step.Steps {
			result := fr.executeNestedStep(nestedStep)
			if !result.Success && !optionalFailure(nestedStep, result) {
				lastErr = result.Error
				success = false
				break
			}
		}

		if success {
			return &core.CommandResult{
				Success: true,
				Message: fmt.Sprintf("Retry succeeded on attempt %d", attempt),
			}
		}
	}

	return retryExhausted(lastErr, attempts)
}

// executeRunScript runs a runScript step unless its when: condition is false,
// as Maestro does: an unmet condition skips the script.
func (fr *FlowRunner) executeRunScript(step *flow.RunScriptStep) *core.CommandResult {
	if step.When != nil {
		met, err := fr.script.CheckCondition(fr.ctx, *step.When, fr.driver)
		if err != nil {
			return expressionFailed(err)
		}
		if !met {
			fr.conditionSkipped = true
			return &core.CommandResult{
				Success: true,
				Message: "Skipped (when condition not met)",
			}
		}
	}
	return fr.script.ExecuteRunScript(step)
}

// executeRunFlow handles runFlow step execution.
func (fr *FlowRunner) executeRunFlow(step *flow.RunFlowStep) *core.CommandResult {
	// Check when condition. When false, prefer the else branch over skipping
	// if one was provided.
	if step.When != nil {
		met, err := fr.script.CheckCondition(fr.ctx, *step.When, fr.driver)
		if err != nil {
			return expressionFailed(err)
		}
		if !met {
			if step.ElseFile != "" || len(step.ElseSteps) > 0 {
				return fr.executeRunFlowElse(step)
			}
			fr.conditionSkipped = true
			return &core.CommandResult{
				Success: true,
				Message: "Skipped (when condition not met)",
			}
		}
	}

	// Apply runFlow timeout if specified
	if step.TimeoutMs > 0 {
		timeout := time.Duration(step.TimeoutMs) * time.Millisecond
		ctx, cancel := context.WithTimeout(fr.ctx, timeout)
		defer cancel()
		origCtx := fr.ctx
		origTimeout := fr.runFlowTimeout
		fr.ctx = ctx
		fr.runFlowTimeout = timeout.String()
		fr.driver.SetContext(ctx)
		defer func() {
			fr.ctx = origCtx
			fr.runFlowTimeout = origTimeout
			fr.driver.SetContext(origCtx)
		}()
	}

	// Report nested flow start
	if fr.config.OnNestedFlowStart != nil && step.File != "" {
		fr.config.OnNestedFlowStart(fr.depth+1, "Run "+step.File)
	}

	// Increment depth for nested execution
	fr.depth++
	defer func() { fr.depth-- }()

	// Apply env variables with restore
	restore, err := fr.script.withEnvVars(step.Env)
	defer restore()
	if err != nil {
		return expressionFailed(err)
	}

	// Format timeout limit for error messages
	timeoutLimit := ""
	if step.TimeoutMs > 0 {
		timeoutLimit = (time.Duration(step.TimeoutMs) * time.Millisecond).String()
	}

	// Execute inline steps if present
	if len(step.Steps) > 0 {
		var lastStep string
		for _, nestedStep := range step.Steps {
			if fr.ctx.Err() != nil {
				msg := fmt.Sprintf("runFlow timed out (%s timeout) — last completed: %s", timeoutLimit, lastStep)
				return &core.CommandResult{
					Success: false,
					Error:   fmt.Errorf("%s", msg),
					Message: msg,
				}
			}
			lastStep = nestedStep.Describe()
			result := fr.executeNestedStep(nestedStep)
			if !result.Success && !optionalFailure(nestedStep, result) {
				return fr.wrapRunFlowTimeout(result, step, lastStep, timeoutLimit)
			}
		}
		return &core.CommandResult{
			Success: true,
			Message: "Inline flow completed",
		}
	}

	// Load and execute external flow file
	if step.File == "" {
		return &core.CommandResult{
			Success: false,
			Error:   fmt.Errorf("no flow file or commands specified"),
			Message: "runFlow requires file or inline steps",
		}
	}

	filePath := fr.script.ResolvePath(step.File)
	subFlow, err := flow.ParseFile(filePath)
	if err != nil {
		return &core.CommandResult{
			Success: false,
			Error:   err,
			Message: fmt.Sprintf("Failed to parse flow file: %s", filePath),
		}
	}

	warnNestedSuite(subFlow)
	result := fr.executeSubFlow(*subFlow)
	if !result.Success {
		return fr.wrapRunFlowTimeout(result, step, "", timeoutLimit)
	}
	return result
}

// executeRunFlowElse runs the fallback branch of a runFlow step (the `else:`
// or `elseCommands:` block) when the `when:` condition evaluated false.
// Mirrors the body of executeRunFlow for the else inputs — same depth bump,
// env handling, timeout propagation, and sub-flow loading semantics.
func (fr *FlowRunner) executeRunFlowElse(step *flow.RunFlowStep) *core.CommandResult {
	// Apply runFlow timeout if specified (same as main branch).
	if step.TimeoutMs > 0 {
		timeout := time.Duration(step.TimeoutMs) * time.Millisecond
		ctx, cancel := context.WithTimeout(fr.ctx, timeout)
		defer cancel()
		origCtx := fr.ctx
		origTimeout := fr.runFlowTimeout
		fr.ctx = ctx
		fr.runFlowTimeout = timeout.String()
		fr.driver.SetContext(ctx)
		defer func() {
			fr.ctx = origCtx
			fr.runFlowTimeout = origTimeout
			fr.driver.SetContext(origCtx)
		}()
	}

	if fr.config.OnNestedFlowStart != nil && step.ElseFile != "" {
		fr.config.OnNestedFlowStart(fr.depth+1, "Run "+step.ElseFile+" (else)")
	}

	fr.depth++
	defer func() { fr.depth-- }()

	restore, err := fr.script.withEnvVars(step.Env)
	defer restore()
	if err != nil {
		return expressionFailed(err)
	}

	timeoutLimit := ""
	if step.TimeoutMs > 0 {
		timeoutLimit = (time.Duration(step.TimeoutMs) * time.Millisecond).String()
	}

	// Inline else steps take precedence over ElseFile when both are set.
	if len(step.ElseSteps) > 0 {
		var lastStep string
		for _, nestedStep := range step.ElseSteps {
			if fr.ctx.Err() != nil {
				msg := fmt.Sprintf("runFlow else timed out (%s timeout) — last completed: %s", timeoutLimit, lastStep)
				return &core.CommandResult{
					Success: false,
					Error:   fmt.Errorf("%s", msg),
					Message: msg,
				}
			}
			lastStep = nestedStep.Describe()
			result := fr.executeNestedStep(nestedStep)
			if !result.Success && !optionalFailure(nestedStep, result) {
				return fr.wrapRunFlowTimeout(result, step, lastStep, timeoutLimit)
			}
		}
		return &core.CommandResult{
			Success: true,
			Message: "Else branch completed",
		}
	}

	if step.ElseFile == "" {
		return &core.CommandResult{
			Success: false,
			Error:   fmt.Errorf("runFlow else: no fallback file or steps specified"),
			Message: "runFlow else requires file or inline steps",
		}
	}

	filePath := fr.script.ResolvePath(step.ElseFile)
	subFlow, err := flow.ParseFile(filePath)
	if err != nil {
		return &core.CommandResult{
			Success: false,
			Error:   err,
			Message: fmt.Sprintf("Failed to parse else flow file: %s", filePath),
		}
	}

	warnNestedSuite(subFlow)
	result := fr.executeSubFlow(*subFlow)
	if !result.Success {
		return fr.wrapRunFlowTimeout(result, step, "", timeoutLimit)
	}
	return result
}

// wrapRunFlowTimeout replaces cryptic context errors with a clear timeout message
// when a runFlow step fails due to its timeout expiring.
func (fr *FlowRunner) wrapRunFlowTimeout(result *core.CommandResult, step *flow.RunFlowStep, lastStep, timeoutLimit string) *core.CommandResult {
	if timeoutLimit == "" || fr.ctx.Err() == nil {
		return result // not a timeout — return original error
	}

	// Build informative message: include timeout value, flow file, and what was running
	var msg string
	if step.File != "" {
		msg = fmt.Sprintf("runFlow '%s' timed out (%s timeout)", step.File, timeoutLimit)
	} else {
		msg = fmt.Sprintf("runFlow timed out (%s timeout)", timeoutLimit)
	}
	if lastStep != "" {
		msg += fmt.Sprintf(" while executing: %s", lastStep)
	}

	return &core.CommandResult{
		Success: false,
		Error:   fmt.Errorf("%s", msg),
		Message: msg,
	}
}

// enrichTimeoutError replaces cryptic "context deadline exceeded" in sub-step errors
// with a message that references the active runFlow timeout.
func (fr *FlowRunner) enrichTimeoutError(result *core.CommandResult) *core.CommandResult {
	timeout := fr.runFlowTimeout
	enriched := *result // shallow copy

	reason := fmt.Sprintf("runFlow timeout (%s) exceeded", timeout)

	if enriched.Error != nil {
		orig := enriched.Error.Error()
		// Replace the cryptic Go context error with timeout context
		cleaned := strings.ReplaceAll(orig, "context deadline exceeded", reason)
		if cleaned == orig {
			// No replacement happened — append the timeout info
			cleaned = orig + " (" + reason + ")"
		}
		enriched.Error = fmt.Errorf("%s", cleaned)
	}

	if enriched.Message != "" {
		enriched.Message = strings.ReplaceAll(enriched.Message, "context deadline exceeded", reason)
	}

	return &enriched
}

// executeSetClipboard sets the device clipboard and keeps the text for
// pasteText, as Maestro's setClipboard does. pasteText then types the kept
// text instead of reading the device clipboard, which Android 10+ does not
// let a background app (the UiAutomator2 server) read: it comes back empty
// (#202).
func (fr *FlowRunner) executeSetClipboard(step *flow.SetClipboardStep) *core.CommandResult {
	result := fr.driver.Execute(step)
	if result.Success {
		fr.script.SetCopiedText(step.Text)
	}
	return result
}

// executePasteText pastes the text copyTextFrom or setClipboard saved, as
// Maestro does, and falls back to the device clipboard when nothing was
// copied in this flow.
func (fr *FlowRunner) executePasteText(step *flow.PasteTextStep) *core.CommandResult {
	text := fr.script.GetCopiedText()
	if text == "" {
		return fr.driver.Execute(step)
	}
	result := fr.driver.Execute(&flow.InputTextStep{Text: text})
	if result.Success {
		result.Message = fmt.Sprintf("Pasted text: %s", text)
	}
	return result
}

// runNestedStep routes an expanded nested step to its handler.
func (fr *FlowRunner) runNestedStep(step flow.Step) *core.CommandResult {
	var result *core.CommandResult
	switch s := step.(type) {
	case *flow.DefineVariablesStep:
		result = fr.script.ExecuteDefineVariables(s)
	case *flow.RunScriptStep:
		result = fr.executeRunScript(s)
	case *flow.EvalScriptStep:
		result = fr.script.ExecuteEvalScript(s)
	case *flow.AssertTrueStep:
		result = fr.script.ExecuteAssertTrue(s)
	case *flow.AssertConditionStep:
		result = fr.script.ExecuteAssertCondition(fr.ctx, s, fr.driver)
	case *flow.RepeatStep:
		result = fr.executeRepeat(s)
	case *flow.RetryStep:
		result = fr.executeRetry(s)
	case *flow.RunFlowStep:
		result = fr.executeRunFlow(s)

	// App lifecycle steps - inject flow's appId if not specified.
	// Mirrors executeStep so hooks (onFlowStart/onFlowComplete) and other nested
	// invocations resolve the default appId the same way as top-level steps.
	case *flow.LaunchAppStep:
		if s.AppID == "" {
			s.AppID = fr.flow.Config.EffectiveAppID()
		}
		s.AppID = fr.script.ExpandVariables(s.AppID)
		result = fr.driver.Execute(step)
	case *flow.StopAppStep:
		if s.AppID == "" {
			s.AppID = fr.flow.Config.EffectiveAppID()
		}
		s.AppID = fr.script.ExpandVariables(s.AppID)
		result = fr.driver.Execute(step)
	case *flow.KillAppStep:
		if s.AppID == "" {
			s.AppID = fr.flow.Config.EffectiveAppID()
		}
		s.AppID = fr.script.ExpandVariables(s.AppID)
		result = fr.driver.Execute(step)
	case *flow.SetPermissionsStep:
		if s.AppID == "" {
			s.AppID = fr.flow.Config.EffectiveAppID()
		}
		s.AppID = fr.script.ExpandVariables(s.AppID)
		result = fr.driver.Execute(step)
	case *flow.ClearStateStep:
		if s.AppID == "" {
			s.AppID = fr.flow.Config.EffectiveAppID()
		}
		s.AppID = fr.script.ExpandVariables(s.AppID)
		result = fr.driver.Execute(step)
	case *flow.TakeScreenshotStep:
		result, _ = fr.executeTakeScreenshot(s, len(fr.subCommands))
	case *flow.AssertScreenshotStep:
		result = fr.executeAssertScreenshot(s, -1)
	case *flow.EvalBrowserScriptStep:
		result = fr.driver.Execute(step)
		if result.Success && s.Output != "" {
			if val, ok := result.Data.(string); ok {
				fr.script.SetVariable(s.Output, val)
			}
		}
	case *flow.RunBrowserScriptStep:
		result = fr.driver.Execute(step)
		if result.Success && s.Output != "" {
			if val, ok := result.Data.(string); ok {
				fr.script.SetVariable(s.Output, val)
			}
		}
	case *flow.EvalWebViewScriptStep:
		result = fr.driver.Execute(step)
		if result.Success && s.Output != "" {
			if val, ok := result.Data.(string); ok {
				fr.script.SetVariable(s.Output, val)
			}
		}
	case *flow.RunWebViewScriptStep:
		result = fr.driver.Execute(step)
		if result.Success && s.Output != "" {
			if val, ok := result.Data.(string); ok {
				fr.script.SetVariable(s.Output, val)
			}
		}
	case *flow.GetConsoleLogsStep:
		result = fr.driver.Execute(step)
		if result.Success && s.Output != "" {
			if val, ok := result.Data.(string); ok {
				fr.script.SetVariable(s.Output, val)
			}
		}
	case *flow.GetCookiesStep:
		result = fr.driver.Execute(step)
		if result.Success && s.Output != "" {
			if val, ok := result.Data.(string); ok {
				fr.script.SetVariable(s.Output, val)
			}
		}
	case *flow.WaitForRequestStep:
		result = fr.driver.Execute(step)
		if result.Success && s.Output != "" {
			if val, ok := result.Data.(string); ok {
				fr.script.SetVariable(s.Output, val)
			}
		}
	// runShell and pasteText are handled here, not by the driver, exactly
	// as at the top level. Without these cases a runShell inside a runFlow
	// reached the driver and failed as unsupported (#174), and a pasteText
	// pasted the device clipboard instead of the text copyTextFrom saved.
	case *flow.RunShellStep:
		result = fr.executeRunShell(s)
	case *flow.SetClipboardStep:
		result = fr.executeSetClipboard(s)
	case *flow.PasteTextStep:
		result = fr.executePasteText(s)
	case *flow.CopyTextFromStep:
		result = fr.driver.Execute(step)
		// Sync copied text to script engine
		if result.Success && result.Data != nil {
			if text, ok := result.Data.(string); ok {
				fr.script.SetCopiedText(text)
			}
		}
	case *flow.TapOnStep, *flow.DoubleTapOnStep, *flow.LongPressOnStep:
		opts, _ := extractTapOptions(step)
		result = fr.executeTapWithOptions(step, opts)

	case *flow.WaitStep:
		result = fr.executeWait(s)

	default:
		result = fr.driver.Execute(step)
	}
	return result
}

// executeNestedStep executes a step without report tracking (for nested execution).
func (fr *FlowRunner) executeNestedStep(step flow.Step) *core.CommandResult {
	step = cloneForRun(step)
	start := time.Now()
	defer fr.markInteraction(step)
	var result *core.CommandResult
	// Describe before expansion. Top-level commands are described when the
	// report is built, so they showed `${PASSWORD}`; a sub-flow's steps were
	// described here after ExpandStep had rewritten them, so the same step
	// inside a runFlow showed the password itself.
	describe, desc := fr.stepNames(step)

	// The step as it starts, in the report while it runs (liveSubs).
	running := report.Command{
		ID:        fmt.Sprintf("sub-%d", len(fr.subCommands)),
		Index:     len(fr.subCommands),
		Type:      string(step.Type()),
		Label:     step.Label(),
		YAML:      describe,
		Status:    report.StatusRunning,
		StartTime: &start,
	}

	// For nested compound steps, we need to track their sub-commands separately
	var nestedSubCommands, parentSubCommands []report.Command
	isCompoundStep := false
	switch step.(type) {
	case *flow.RepeatStep, *flow.RetryStep, *flow.RunFlowStep:
		isCompoundStep = true
		// Save parent's subCommands and start fresh for this nested compound step
		parentSubCommands = fr.subCommands
		fr.subCommands = nil
	}
	fr.live.begin(isCompoundStep, parentSubCommands, running)
	fr.liveSubs()

	// Expand once, before the handler, as executeStep does: a ${...} that
	// throws fails the step and nothing runs.
	if err := fr.script.ExpandStep(step); err != nil {
		result = expressionFailed(err)
	} else {
		result = fr.runNestedStep(step)
	}
	result = fr.maskTypedResult(step, result)

	duration := time.Since(start).Milliseconds()

	// Enrich sub-step errors with runFlow timeout context
	if !result.Success && fr.runFlowTimeout != "" && fr.ctx.Err() != nil {
		result = fr.enrichTimeoutError(result)
	}

	// Its when: was false: skipped, as at the top level.
	skipped := result.Success && fr.conditionSkipped

	// Track nested step counts (compound steps like runFlow/repeat/retry don't count themselves)
	if !isCompoundStep {
		switch {
		case skipped:
			fr.stepsSkipped++
		case result.Success:
			fr.stepsPassed++
		default:
			fr.stepsFailed++
		}
	}

	// Report nested step progress
	if fr.config.OnNestedStep != nil && fr.depth > 0 {
		errMsg := ""
		if !result.Success && result.Error != nil {
			// The message and its cause, as for a top-level step: the raw
			// error alone was often Go's "context deadline exceeded", which
			// said nothing about what was waited for.
			errMsg = commandResultToError(result).Message
		}
		fr.config.OnNestedStep(fr.depth, desc, result.Success, duration, errMsg)
	}

	// Back to the parent's list before recording this step in it. This was a
	// defer, which ran after the append below: a runFlow, repeat or retry
	// nested in another one was appended to its own list and then dropped,
	// with its steps, from the report.
	if isCompoundStep {
		nestedSubCommands = fr.subCommands
		fr.subCommands = parentSubCommands
	}
	fr.live.end(isCompoundStep)

	// Add to parent's sub-commands for report
	status := report.StatusPassed
	if skipped {
		status = report.StatusSkipped
	} else if !result.Success {
		status = report.StatusFailed
	}

	now := time.Now()
	cmd := report.Command{
		ID:        fmt.Sprintf("sub-%d", len(fr.subCommands)),
		Index:     len(fr.subCommands),
		Type:      string(step.Type()),
		Label:     step.Label(),
		YAML:      describe,
		Status:    status,
		StartTime: &start,
		EndTime:   &now,
		Duration:  &duration,
	}

	// Add error info if failed
	if !result.Success && result.Error != nil {
		cmd.Error = commandResultToError(result)
	}

	// Add nested sub-commands for compound steps
	if isCompoundStep {
		cmd.SubCommands = nestedSubCommands
	}
	cmd.Logs = fr.script.TakeConsoleLogs()
	cmd.Message = outcomeMessage(step, result)

	// A failed nested step (inside runFlow / repeat / retry) now gets its own
	// screenshot + hierarchy, the same post-mortem a failed top-level step has.
	if !result.Success {
		seq := fr.nestedArtifactSeq
		fr.nestedArtifactSeq++
		if data, err := captureWithin("screenshot", artifactCaptureTimeout, fr.driver.Screenshot); err == nil && len(data) > 0 {
			if path, saveErr := fr.flowWriter.SaveNestedScreenshot(seq, data); saveErr == nil {
				cmd.Artifacts.ScreenshotAfter = path
			}
		}
		if data, err := captureWithin("view hierarchy", artifactCaptureTimeout, fr.driver.Hierarchy); err == nil && len(data) > 0 {
			if path, saveErr := fr.flowWriter.SaveNestedHierarchy(seq, data); saveErr == nil {
				cmd.Artifacts.ViewHierarchy = path
			}
		}
	}

	fr.subCommands = append(fr.subCommands, cmd)
	fr.liveSubs()

	return result
}

// liveSteps is a top-level runFlow, repeat or retry while it runs: the
// compound steps running inside it, outermost first, each with the list it
// goes into once it ends, and the step running in the innermost one.
type liveSteps struct {
	cmd    int
	frames []liveFrame
	step   *report.Command
}

type liveFrame struct {
	parent []report.Command
	cmd    report.Command
}

// begin records a nested step that starts: a compound one with the list it
// goes into (its parent's), another as the step running.
func (l *liveSteps) begin(compound bool, parent []report.Command, c report.Command) {
	if l == nil {
		return
	}
	if compound {
		l.frames = append(l.frames, liveFrame{parent: parent[:len(parent):len(parent)], cmd: c})
	} else {
		l.step = &c
	}
}

// end forgets the nested step begin recorded last, which ended.
func (l *liveSteps) end(compound bool) {
	if l == nil {
		return
	}
	if compound {
		l.frames = l.frames[:len(l.frames)-1]
	} else {
		l.step = nil
	}
}

// liveSubs writes the steps of the top-level compound step that runs now to
// the report as far as they got: those that ended and those running, so a
// runFlow's steps can be followed while it runs and not only once it ended.
//
// The writer writes at most every so often (CommandSubs), and builds the
// list only then, maybe on its timer's goroutine, so what it is built from is
// taken here as it is now, without copying the steps: a step that ended is
// never changed, and the next ones are appended past the lengths taken here.
func (fr *FlowRunner) liveSubs() {
	l := fr.live
	if l == nil || fr.flowWriter == nil {
		return
	}
	done := fr.subCommands[:len(fr.subCommands):len(fr.subCommands)]
	var step *report.Command
	if l.step != nil {
		s := *l.step
		step = &s
	}
	frames := slices.Clone(l.frames)
	fr.flowWriter.CommandSubs(l.cmd, func() []report.Command {
		list := slices.Clone(done)
		if step != nil {
			list = append(list, *step)
		}
		for i := len(frames) - 1; i >= 0; i-- {
			c := frames[i].cmd
			c.SubCommands = list
			list = append(slices.Clone(frames[i].parent), c)
		}
		return list
	})
}

// newFlowWriter makes a flow's writer; a variable so tests can see it.
var newFlowWriter = report.NewFlowWriter

// warnNestedSuite says in the log that a file a runFlow or retry runs is one
// sub-flow, even when its header says suite: true: the key splits only a file
// the run starts with. It is called once each time the runFlow or retry runs,
// not once per retry attempt.
func warnNestedSuite(subFlow *flow.Flow) {
	if subFlow.Config.Suite {
		logger.Warn("%s has suite: true, but a runFlow or retry runs it: running it as one sub-flow (suite: true splits only a top-level flow file)", subFlow.SourcePath)
	}
}

// executeSubFlow executes a sub-flow without separate report tracking.
func (fr *FlowRunner) executeSubFlow(subFlow flow.Flow) *core.CommandResult {
	// Save current flow dir
	prevDir := fr.script.flowDir
	if subFlow.SourcePath != "" {
		fr.script.SetFlowDir(filepath.Dir(subFlow.SourcePath))
	}
	defer func() { fr.script.flowDir = prevDir }()

	// Apply sub-flow env
	restore, err := fr.script.withEnvVars(subFlow.Config.Env)
	defer restore()
	if err != nil {
		return expressionFailed(err)
	}

	// The file's own onFlowStart runs before its steps and its onFlowComplete
	// after them, as Maestro's runSubFlow runs the file of a runFlow or a
	// retry (Orchestra.kt): a failing onFlowStart skips the steps, the steps
	// failing still run onFlowComplete, and the sub-flow fails when a hook
	// fails. The first failure is the sub-flow's, as for a flow's own hooks.
	// Once the run is cancelled or a runFlow's timeout: has passed,
	// runSubFlowSteps runs nothing more, onFlowComplete included; Maestro too
	// skips it on a cancel. Maestro also skips the steps when onFlowStart
	// changed nothing on screen (runSubFlow reads executeSubflowCommands'
	// "screen changed" as success); here they run.
	result := fr.runSubFlowSteps(subFlow, subFlow.Config.OnFlowStart, "onFlowStart failed: ")
	if result == nil {
		result = fr.runSubFlowSteps(subFlow, subFlow.Steps, "")
	}
	if done := fr.runSubFlowSteps(subFlow, subFlow.Config.OnFlowComplete, "onFlowComplete failed: "); result == nil {
		result = done
	}
	if result != nil {
		return result
	}
	return &core.CommandResult{
		Success: true,
		Message: fmt.Sprintf("Sub-flow '%s' completed", subFlow.Config.Name),
	}
}

// runSubFlowSteps runs steps of subFlow as nested steps and returns the
// result of the first that fails it (its message after prefix), or nil.
func (fr *FlowRunner) runSubFlowSteps(subFlow flow.Flow, steps []flow.Step, prefix string) *core.CommandResult {
	var lastStepDesc string
	for _, step := range steps {
		if fr.ctx.Err() != nil {
			msg := "Sub-flow cancelled"
			if lastStepDesc != "" {
				msg = fmt.Sprintf("Sub-flow cancelled after: %s", lastStepDesc)
			}
			return &core.CommandResult{
				Success: false,
				Error:   fr.ctx.Err(),
				Message: msg,
			}
		}
		lastStepDesc = fr.maskTypedName(step, step.Describe())

		// Inject subflow's appId/url into app lifecycle steps (same as executeStep does for main flow)
		switch s := step.(type) {
		case *flow.LaunchAppStep:
			if s.AppID == "" {
				s.AppID = subFlow.Config.EffectiveAppID()
			}
		case *flow.StopAppStep:
			if s.AppID == "" {
				s.AppID = subFlow.Config.EffectiveAppID()
			}
		case *flow.KillAppStep:
			if s.AppID == "" {
				s.AppID = subFlow.Config.EffectiveAppID()
			}
		case *flow.ClearStateStep:
			if s.AppID == "" {
				s.AppID = subFlow.Config.EffectiveAppID()
			}
		}

		result := fr.executeNestedStep(step)
		if !result.Success && !optionalFailure(step, result) {
			if prefix != "" {
				result = &core.CommandResult{Success: false, Error: result.Error, Message: prefix + result.Message}
			}
			return result
		}
	}
	return nil
}

// hookNamedError is a failed sub-flow's error, led by the hook that failed
// ("onFlowComplete failed: ") when one did. runSubFlowSteps puts the hook's
// name only in the result's Message, and a retry's final result keeps only
// the last attempt's Error, so without this the name was lost.
func hookNamedError(result *core.CommandResult) error {
	for _, prefix := range []string{"onFlowStart failed: ", "onFlowComplete failed: "} {
		if strings.HasPrefix(result.Message, prefix) {
			if result.Error == nil {
				return errors.New(result.Message)
			}
			if !strings.HasPrefix(result.Error.Error(), prefix) {
				return fmt.Errorf("%s%w", prefix, result.Error)
			}
		}
	}
	return result.Error
}

// executeSubFlowWithRetry runs a sub-flow up to attempts times, until it passes.
func (fr *FlowRunner) executeSubFlowWithRetry(subFlow flow.Flow, attempts int) *core.CommandResult {
	var lastErr error

	for attempt := 1; attempt <= attempts; attempt++ {
		if fr.ctx.Err() != nil {
			return &core.CommandResult{
				Success: false,
				Error:   fr.ctx.Err(),
				Message: "Retry cancelled",
			}
		}

		result := fr.executeSubFlow(subFlow)
		if result.Success {
			return &core.CommandResult{
				Success: true,
				Message: fmt.Sprintf("Retry succeeded on attempt %d", attempt),
			}
		}
		lastErr = hookNamedError(result)
	}

	return retryExhausted(lastErr, attempts)
}

// captureArtifacts captures the step screenshot and, when captureHierarchy is
// set, the view hierarchy. The hierarchy is a per-failure post-mortem, so
// callers pass captureHierarchy=true only for a failed step — not for every
// passing step under `--artifacts always`, where it would cost extra device
// round-trips for a dump nobody reads.
// artifactCaptureTimeout bounds each screenshot or hierarchy read taken as
// evidence around a step. A hung agent answers neither; each read then waited
// out its driver's own timeouts (DeviceLab: 30s for the screenshot, 30s for
// the snapshot and 30s for its fallback), on every failing step.
var artifactCaptureTimeout = 10 * time.Second

// captureWithin runs read, giving up after d. A read that has not answered is
// left to finish in the background; its result is dropped.
func captureWithin(what string, d time.Duration, read func() ([]byte, error)) ([]byte, error) {
	type result struct {
		data []byte
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		data, err := read()
		ch <- result{data, err}
	}()
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case r := <-ch:
		return r.data, r.err
	case <-timer.C:
		logger.Warn("%s for the report did not answer within %v; skipped", what, d)
		return nil, fmt.Errorf("%s: no answer within %v", what, d)
	}
}

func (fr *FlowRunner) captureArtifacts(cmdIdx int, timing string, captureHierarchy bool) report.CommandArtifacts {
	var artifacts report.CommandArtifacts

	// Capture screenshot
	if data, err := captureWithin("screenshot", artifactCaptureTimeout, fr.driver.Screenshot); err == nil && len(data) > 0 {
		path, saveErr := fr.flowWriter.SaveScreenshot(cmdIdx, timing, data)
		if saveErr == nil {
			if timing == "before" {
				artifacts.ScreenshotBefore = path
			} else {
				artifacts.ScreenshotAfter = path
			}
		}
	}

	if captureHierarchy {
		if data, err := captureWithin("view hierarchy", artifactCaptureTimeout, fr.driver.Hierarchy); err == nil && len(data) > 0 {
			path, saveErr := fr.flowWriter.SaveViewHierarchy(cmdIdx, data)
			if saveErr == nil {
				artifacts.ViewHierarchy = path
			}
		}
	}

	return artifacts
}

// consoleLogReporter is a duck-typed interface drivers can optionally
// implement to surface browser console / page error entries into the flow
// report. The CDP browser driver implements it (see
// pkg/driver/browser/cdp). Mobile / native drivers don't, and that's fine
// — the type assertion fails and we leave ConsoleLogs nil.
//
// ClearConsoleLogReport is called at the start of each top-level flow so
// noise captured during driver construction (initial navigation before any
// user step ran) doesn't pollute the flow's report.
type consoleLogReporter interface {
	ConsoleLogReport() []report.ConsoleLog
	ClearConsoleLogReport()
}

// collectConsoleLogs extracts console entries from a driver if it
// implements consoleLogReporter, returning nil otherwise.
func collectConsoleLogs(d core.Driver) []report.ConsoleLog {
	provider, ok := core.Unwrap(d).(consoleLogReporter)
	if !ok {
		return nil
	}
	return provider.ConsoleLogReport()
}

// resetConsoleLogs clears the driver's captured-console buffer if it
// supports it. Called at flow start so pre-flow events (driver
// construction's initial navigation) are discarded — only events the
// flow's own steps trigger are included in the per-flow report.
func resetConsoleLogs(d core.Driver) {
	if provider, ok := core.Unwrap(d).(consoleLogReporter); ok {
		provider.ClearConsoleLogReport()
	}
}

// jsErrorSummary returns a human-readable string listing the error- and
// exception-level entries in a captured console buffer, or "" if there are
// none. Used by the failOnConsoleError flow config to produce the failure
// message. Mirrors what `assertNoJSErrors` produces.
func jsErrorSummary(logs []report.ConsoleLog) string {
	if len(logs) == 0 {
		return ""
	}
	var errs []string
	for _, e := range logs {
		if e.Level == "error" || e.Level == "exception" {
			errs = append(errs, fmt.Sprintf("[%s] %s", e.Level, e.Message))
		}
	}
	if len(errs) == 0 {
		return ""
	}
	return fmt.Sprintf("failOnConsoleError: %d JS error(s) detected:\n%s",
		len(errs), strings.Join(errs, "\n"))
}

// executeWait pauses the flow for the step's duration. It waits on the run
// context so a cancelled run (Ctrl-C) stops the wait immediately instead of
// blocking for the full duration. A zero duration is a no-op success.
func (fr *FlowRunner) executeWait(step *flow.WaitStep) *core.CommandResult {
	if step.DurationMs <= 0 {
		return &core.CommandResult{Success: true, Message: "wait: 0ms"}
	}
	d := time.Duration(step.DurationMs) * time.Millisecond
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return &core.CommandResult{Success: true, Message: fmt.Sprintf("Waited %dms", step.DurationMs)}
	case <-fr.ctx.Done():
		return &core.CommandResult{
			Success: false,
			Message: fmt.Sprintf("wait interrupted after %dms", step.DurationMs),
			Error:   fr.ctx.Err(),
		}
	}
}

// markInteraction restarts the clock a when: check's budget is measured from,
// after a step that may have changed the app, as Maestro does. Asserts,
// waits, screenshots, variables, retry/repeat themselves (their steps count)
// and a runFlow whose condition skipped it leave the clock alone: marking
// them gave back-to-back checks for absent dialogs a fresh 7s each.
func (fr *FlowRunner) markInteraction(step flow.Step) {
	switch step.(type) {
	case *flow.RunFlowStep, *flow.RunScriptStep:
		if fr.conditionSkipped {
			fr.conditionSkipped = false
			return
		}
	}
	switch step.(type) {
	case *flow.AssertVisibleStep, *flow.AssertNotVisibleStep, *flow.AssertTrueStep,
		*flow.AssertConditionStep, *flow.AssertWithAIStep, *flow.AssertNoDefectsWithAIStep,
		*flow.ExtractTextWithAIStep, *flow.AssertDarkModeStep, *flow.AssertLightModeStep,
		*flow.AssertNoJSErrorsStep, *flow.WaitUntilStep, *flow.WaitForDownloadStep,
		*flow.WaitForRequestStep, *flow.TakeScreenshotStep, *flow.StartRecordingStep,
		*flow.StopRecordingStep, *flow.DefineVariablesStep, *flow.RetryStep, *flow.RepeatStep:
		return
	}
	fr.script.MarkInteraction()
}

// setDeviceVariables sets DEVICE_UDID to the serial (Android) or UDID (iOS)
// of the device this flow runs on. Under --parallel each device keeps its own
// value for the whole run, so a flow can hand the app a per-device id (#187):
// `launchApp: {arguments: {deviceId: ${DEVICE_UDID}}}`. A DEVICE_UDID the user
// set (shell environment or -e) is kept.
func (fr *FlowRunner) setDeviceVariables() {
	if id := fr.deviceID(); id != "" {
		if _, set := fr.script.Variables()["DEVICE_UDID"]; !set {
			fr.script.SetVariable("DEVICE_UDID", id)
		}
	}
}

// deviceID is the serial or UDID of the device this flow runs on: the
// worker's own device under --parallel (DeviceInfo), else the run's device,
// else what the driver reports.
func (fr *FlowRunner) deviceID() string {
	if fr.config.DeviceInfo != nil && fr.config.DeviceInfo.ID != "" {
		return fr.config.DeviceInfo.ID
	}
	if fr.config.Device.ID != "" {
		return fr.config.Device.ID
	}
	if info := fr.driver.GetPlatformInfo(); info != nil {
		return info.DeviceID
	}
	return ""
}

// stepNames returns the step's description and its console line: its label
// when the flow gives one, as the report and the summary show it, else its
// description. Both fill in the ${NAME}s defined in the flow files, never
// the ones given from outside (see ScriptEngine.DisplayText).
func (fr *FlowRunner) stepNames(step flow.Step) (describe, title string) {
	describe = fr.maskTypedName(step, fr.script.DisplayText(step.Describe()))
	if label := step.Label(); label != "" {
		return describe, fr.maskTypedName(step, fr.script.DisplayText(label))
	}
	return describe, describe
}

// applyFlowConfigVariables applies the flow's env: block and its appId.
// Flow env values take precedence over -e / --env-file values (they are set
// after them, as in Maestro) and may use them: ${VAR || "default"}.
// The appId is expanded after the env: block so `appId: ${X}` can use an X
// the same flow defines. APP_ID then holds the appId, unless the flow's env:
// sets APP_ID itself.
func (fr *FlowRunner) applyFlowConfigVariables() {
	for k, v := range fr.flow.Config.Env {
		fr.script.SetVariable(k, fr.script.ExpandVariables(v))
	}
	if fr.flow.Config.AppID != "" {
		fr.flow.Config.AppID = fr.script.ExpandVariables(fr.flow.Config.AppID)
	}
	if _, ok := fr.flow.Config.Env["APP_ID"]; ok {
		return
	}
	if appID := fr.flow.Config.EffectiveAppID(); appID != "" {
		fr.script.SetVariable("APP_ID", appID)
	}
}

// effectiveFindTimeout picks the default element lookup timeout (ms) for a
// flow: its own commandTimeout wins over the run-wide --find-timeout. 0 means
// neither is set and the driver keeps its default.
func effectiveFindTimeout(flowCommandTimeout, runFindTimeout int) int {
	if flowCommandTimeout > 0 {
		return flowCommandTimeout
	}
	if runFindTimeout > 0 {
		return runFindTimeout
	}
	return 0
}
