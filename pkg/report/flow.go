package report

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/devicelab-dev/maestro-runner/pkg/logger"
)

// LiveWriteInterval is the shortest time between two writes of the flow's
// file for a running command's sub-commands (CommandSubs).
const LiveWriteInterval = 250 * time.Millisecond

// FlowWriter writes updates for a single flow.
// Each flow goroutine has its own FlowWriter. A running command's
// sub-commands may also be written from a timer (CommandSubs), so the methods
// that change or write the flow hold mu.
type FlowWriter struct {
	mu        sync.Mutex
	flow      *FlowDetail
	path      string
	assetsDir string
	index     *IndexWriter

	// The sub-commands CommandSubs was given last and has not written yet,
	// and the timer that writes them once liveEvery has passed since the
	// last write; liveGen tells a timer that fires after it was superseded.
	liveEvery time.Duration
	live      *liveList
	liveTimer *time.Timer
	liveGen   int
	lastWrite time.Time
	writes    int
	ended     bool
}

// liveList is a running command's sub-commands as CommandSubs was given them.
type liveList struct {
	cmd  int
	subs func() []Command
}

// NewFlowWriter creates a new FlowWriter for a flow.
func NewFlowWriter(flowDetail *FlowDetail, outputDir string, index *IndexWriter) *FlowWriter {
	flowPath := filepath.Join(outputDir, "flows", flowDetail.ID+".json")
	assetsDir := filepath.Join(outputDir, "assets", flowDetail.ID)

	// Ensure assets directory exists
	if err := ensureDir(assetsDir); err != nil {
		logger.Warn("failed to create assets directory %s: %v", assetsDir, err)
	}

	return &FlowWriter{
		flow:      flowDetail,
		path:      flowPath,
		assetsDir: assetsDir,
		index:     index,
		liveEvery: LiveWriteInterval,
	}
}

// Start marks the flow as started.
func (w *FlowWriter) Start() {
	w.lock()
	defer w.mu.Unlock()
	now := time.Now()
	w.flow.StartTime = now

	w.flush()
	w.updateIndex(StatusRunning, &now, nil, nil)
}

// CommandStart marks a command as started.
func (w *FlowWriter) CommandStart(cmdIndex int) {
	w.lock()
	defer w.mu.Unlock()
	if cmdIndex < 0 || cmdIndex >= len(w.flow.Commands) {
		return
	}

	now := time.Now()
	cmd := &w.flow.Commands[cmdIndex]
	cmd.Status = StatusRunning
	cmd.StartTime = &now

	w.flush()
	w.updateIndexProgress()
}

// CommandEnd marks a command as complete.
func (w *FlowWriter) CommandEnd(cmdIndex int, status Status, element *Element, err *Error, artifacts CommandArtifacts) {
	w.CommandEndWithSubs(cmdIndex, status, element, err, artifacts, nil)
}

// CommandEndWithSubs marks a command as complete with optional sub-commands.
func (w *FlowWriter) CommandEndWithSubs(cmdIndex int, status Status, element *Element, err *Error, artifacts CommandArtifacts, subCommands []Command) {
	w.lock()
	defer w.mu.Unlock()
	if cmdIndex < 0 || cmdIndex >= len(w.flow.Commands) {
		return
	}

	now := time.Now()
	cmd := &w.flow.Commands[cmdIndex]
	cmd.Status = status
	cmd.EndTime = &now

	if cmd.StartTime != nil {
		duration := now.Sub(*cmd.StartTime).Milliseconds()
		cmd.Duration = &duration
	}

	cmd.Element = element
	cmd.Error = err
	cmd.Artifacts = artifacts
	cmd.SubCommands = subCommands

	w.flush()
	w.updateIndexProgress()
}

// CommandSubs writes a running command's sub-commands so far: the steps of a
// runFlow, repeat or retry that ended, and the ones running now, so a reader
// of the report sees them before the command ends. CommandEndWithSubs writes
// the final list.
//
// The file is written at most once every liveEvery for them: a call within
// that time of the last write leaves its list to a timer, which writes the
// list of the last call when the time is up, unless another write took it
// first. So a long repeat does not rewrite the whole file at each of its
// steps, and a step that runs long after short ones still finds them in the
// file. subs builds the list when it is written, which may be later and on
// the timer's goroutine, so it must read only what no longer changes.
func (w *FlowWriter) CommandSubs(cmdIndex int, subs func() []Command) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if cmdIndex < 0 || cmdIndex >= len(w.flow.Commands) || w.ended {
		return
	}
	w.live = &liveList{cmd: cmdIndex, subs: subs}
	if wait := w.liveEvery - time.Since(w.lastWrite); wait > 0 {
		if w.liveTimer == nil {
			gen := w.liveGen
			w.liveTimer = time.AfterFunc(wait, func() { w.writeLive(gen) })
		}
		return
	}
	w.writeSubs()
}

// writeLive is CommandSubs' timer: it writes the list waiting, unless a
// write took it meanwhile (liveGen moved) or the flow ended.
func (w *FlowWriter) writeLive(gen int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if gen != w.liveGen || w.live == nil || w.ended {
		return
	}
	w.writeSubs()
}

// writeSubs writes the list waiting and updates the index. The next interval
// starts once both are done: a write that takes longer than the interval (a
// large flow on a slow machine) still leaves the flow that long to run.
func (w *FlowWriter) writeSubs() {
	w.applyLive()
	w.flush()
	w.updateIndexProgress()
	w.lastWrite = time.Now()
}

// lock takes mu and puts the list CommandSubs left waiting into the flow, so
// the write the caller makes carries it.
func (w *FlowWriter) lock() {
	w.mu.Lock()
	w.applyLive()
}

// applyLive puts the waiting list, if any, into the flow and stops its timer.
func (w *FlowWriter) applyLive() {
	if w.liveTimer != nil {
		w.liveTimer.Stop()
		w.liveTimer = nil
	}
	w.liveGen++
	if w.live != nil {
		w.flow.Commands[w.live.cmd].SubCommands = w.live.subs()
		w.live = nil
	}
}

// Stop writes the list CommandSubs left waiting, once, and stops its timer,
// so nothing more is written for a running command's sub-commands: not by
// the timer once Stop returns, nor for a later call. End does the same with
// its write; Stop is for a flow that may not reach End (a step that
// panicked), whose file then shows the nested step that was running. It may
// be called more than once, and after End, and writes only the first time
// a list waits.
func (w *FlowWriter) Stop() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.live != nil && !w.ended {
		w.writeSubs()
	}
	w.ended = true
	w.live = nil
	if w.liveTimer != nil {
		w.liveTimer.Stop()
		w.liveTimer = nil
	}
	w.liveGen++
}

// Writes returns how many times the flow's file was written so far.
func (w *FlowWriter) Writes() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.writes
}

// CommandYAML replaces the command's description, written when the report
// was built, with the one known once it ran.
func (w *FlowWriter) CommandYAML(cmdIndex int, yaml string) {
	w.lock()
	defer w.mu.Unlock()
	if cmdIndex < 0 || cmdIndex >= len(w.flow.Commands) {
		return
	}
	w.flow.Commands[cmdIndex].YAML = yaml
	w.flush()
}

// CommandLogs attaches what the command's scripts printed with console.log,
// warn or error.
func (w *FlowWriter) CommandLogs(cmdIndex int, logs []string) {
	w.lock()
	defer w.mu.Unlock()
	if cmdIndex < 0 || cmdIndex >= len(w.flow.Commands) || len(logs) == 0 {
		return
	}
	w.flow.Commands[cmdIndex].Logs = logs
	w.flush()
}

// CommandMessage records what a passed command reports about its outcome.
func (w *FlowWriter) CommandMessage(cmdIndex int, msg string) {
	w.lock()
	defer w.mu.Unlock()
	if cmdIndex < 0 || cmdIndex >= len(w.flow.Commands) || msg == "" {
		return
	}
	w.flow.Commands[cmdIndex].Message = msg
	w.flush()
}

// End marks the flow as complete. flowLevelError, when non-empty, is used
// as the failure message when no individual command recorded one — covers
// flow-level failures like failOnConsoleError.
func (w *FlowWriter) End(status Status, flowLevelError ...string) {
	w.lock()
	defer w.mu.Unlock()
	w.ended = true
	now := time.Now()
	w.flow.EndTime = &now

	var duration int64
	if !w.flow.StartTime.IsZero() {
		duration = now.Sub(w.flow.StartTime).Milliseconds()
		w.flow.Duration = &duration
	}

	// Summarise per-step latency now that every command has its duration, so
	// the shape of a slow run is visible in the report rather than only its
	// total. Omitted when nothing ran (a fully skipped flow has no data).
	if latency := ComputeStepLatency(w.flow.Commands); latency.Count > 0 {
		w.flow.StepLatency = &latency
	}

	w.flush()

	var errMsg *string
	if status == StatusFailed {
		// Find first error
		for _, cmd := range w.flow.Commands {
			if cmd.Error != nil {
				errMsg = &cmd.Error.Message
				break
			}
		}
		// Fall back to flow-level error (no command failed but the flow did
		// — e.g. failOnConsoleError).
		if errMsg == nil && len(flowLevelError) > 0 && flowLevelError[0] != "" {
			fle := flowLevelError[0]
			errMsg = &fle
		}
	}

	w.updateIndex(status, nil, &now, &duration)
	if errMsg != nil {
		w.index.UpdateFlow(w.flow.ID, &FlowUpdate{
			Status:   status,
			EndTime:  &now,
			Duration: &duration,
			Commands: w.commandSummary(),
			Error:    errMsg,
			Device:   w.flow.Device, // Include actual device
		})
	}
}

// SetFlowArtifacts sets flow-level artifacts (video, logs).
func (w *FlowWriter) SetFlowArtifacts(artifacts FlowArtifacts) {
	w.lock()
	defer w.mu.Unlock()
	w.flow.Artifacts = artifacts
	w.flush()
}

// SetConsoleLogs records browser console / page error entries captured during
// the flow. Web flows only — mobile / native drivers leave this nil.
func (w *FlowWriter) SetConsoleLogs(logs []ConsoleLog) {
	w.lock()
	defer w.mu.Unlock()
	w.flow.ConsoleLogs = logs
	w.flush()
}

// AddVideoTimestamp adds a video timestamp mapping.
func (w *FlowWriter) AddVideoTimestamp(cmdIndex int, videoTimeMs int64) {
	w.lock()
	defer w.mu.Unlock()
	w.flow.Artifacts.VideoTimestamps = append(w.flow.Artifacts.VideoTimestamps, VideoTimestamp{
		CommandIndex: cmdIndex,
		VideoTimeMs:  videoTimeMs,
	})
	w.flush()
}

// SaveScreenshot saves a screenshot and returns the relative path.
func (w *FlowWriter) SaveScreenshot(cmdIndex int, timing string, data []byte) (string, error) {
	filename := fmt.Sprintf("cmd-%03d-%s.png", cmdIndex, timing)
	absPath := filepath.Join(w.assetsDir, filename)

	if err := os.WriteFile(absPath, data, 0o644); err != nil {
		return "", err
	}

	// Return relative path for JSON
	return filepath.Join("assets", w.flow.ID, filename), nil
}

// SaveNamedScreenshot saves a screenshot with a user-specified name, prefixed with cmd index.
// If name is empty, defaults to "screenshot.png".
func (w *FlowWriter) SaveNamedScreenshot(cmdIndex int, name string, data []byte) (string, error) {
	if name == "" {
		name = "screenshot.png"
	}
	filename := fmt.Sprintf("cmd-%03d-%s", cmdIndex, name)
	// Ensure .png extension
	if filepath.Ext(filename) == "" {
		filename += ".png"
	}
	absPath := filepath.Join(w.assetsDir, filename)

	if err := os.WriteFile(absPath, data, 0o644); err != nil {
		return "", err
	}

	return filepath.Join("assets", w.flow.ID, filename), nil
}

// SaveViewHierarchy saves view hierarchy and returns the relative path.
func (w *FlowWriter) SaveViewHierarchy(cmdIndex int, data []byte) (string, error) {
	// Pick the extension from the content: the uiautomator2 / wda / appium page
	// source is XML, but the devicelab_ios driver returns a JSON snapshot. A
	// `.xml` file holding JSON confuses editors and any tooling that reads the
	// report by extension.
	ext := "xml"
	if trimmed := bytes.TrimSpace(data); len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[') {
		ext = "json"
	}
	filename := fmt.Sprintf("cmd-%03d-hierarchy.%s", cmdIndex, ext)
	absPath := filepath.Join(w.assetsDir, filename)

	if err := os.WriteFile(absPath, data, 0o644); err != nil {
		return "", err
	}

	return filepath.Join("assets", w.flow.ID, filename), nil
}

// SaveNestedScreenshot saves the after-screenshot for a failed nested step
// (inside runFlow / repeat / retry). Nested steps have no top-level command
// index, so these use a `nested-NNN` sequence that cannot collide with the
// `cmd-NNN` names top-level steps use.
func (w *FlowWriter) SaveNestedScreenshot(seq int, data []byte) (string, error) {
	filename := fmt.Sprintf("nested-%03d-after.png", seq)
	if err := os.WriteFile(filepath.Join(w.assetsDir, filename), data, 0o644); err != nil {
		return "", err
	}
	return filepath.Join("assets", w.flow.ID, filename), nil
}

// SaveNestedHierarchy saves the view hierarchy for a failed nested step, with
// the extension picked from the content (XML page source vs JSON snapshot),
// same as SaveViewHierarchy.
func (w *FlowWriter) SaveNestedHierarchy(seq int, data []byte) (string, error) {
	ext := "xml"
	if trimmed := bytes.TrimSpace(data); len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[') {
		ext = "json"
	}
	filename := fmt.Sprintf("nested-%03d-hierarchy.%s", seq, ext)
	if err := os.WriteFile(filepath.Join(w.assetsDir, filename), data, 0o644); err != nil {
		return "", err
	}
	return filepath.Join("assets", w.flow.ID, filename), nil
}

// ScreenshotDiffPath returns the absolute and report-relative paths for an
// assertScreenshot comparison diff. It lives in the report's assets, keyed by
// command index, so the diff travels with the report instead of being written
// beside the reference image outside it (upstream #3572 / #3484).
func (w *FlowWriter) ScreenshotDiffPath(cmdIndex int) (absPath, relPath string) {
	filename := fmt.Sprintf("cmd-%03d-diff.png", cmdIndex)
	return filepath.Join(w.assetsDir, filename), filepath.Join("assets", w.flow.ID, filename)
}

// RecordingTarget returns the absolute path a flow screen recording should be
// written to. The file does not exist until a driver writes it.
func (w *FlowWriter) RecordingTarget() string {
	return filepath.Join(w.assetsDir, "recording.mp4")
}

// SetVideo records that a screen recording exists at RecordingTarget,
// storing the report-relative path alongside the other flow artifacts.
func (w *FlowWriter) SetVideo() {
	w.lock()
	defer w.mu.Unlock()
	w.flow.Artifacts.Video = filepath.Join("assets", w.flow.ID, "recording.mp4")
	w.flush()
}

// SetVideoStart records when the screen recording started.
func (w *FlowWriter) SetVideoStart(start time.Time) {
	w.lock()
	defer w.mu.Unlock()
	w.flow.Artifacts.VideoStartTime = &start
	w.flush()
}

// SaveDeviceLog saves device log and returns the relative path.
func (w *FlowWriter) SaveDeviceLog(data []byte) (string, error) {
	filename := "device.log"
	absPath := filepath.Join(w.assetsDir, filename)

	if err := os.WriteFile(absPath, data, 0o644); err != nil {
		return "", err
	}

	return filepath.Join("assets", w.flow.ID, filename), nil
}

// GetFlowDetail returns the current flow detail (for reading).
func (w *FlowWriter) GetFlowDetail() *FlowDetail {
	return w.flow
}

// flush writes the flow detail to disk. The caller holds mu.
func (w *FlowWriter) flush() {
	w.writes++
	if err := atomicWriteJSON(w.path, w.flow); err != nil {
		logger.Warn("failed to write flow detail to %s: %v", w.path, err)
	}
	w.lastWrite = time.Now()
}

// updateIndex updates the index with current flow state.
func (w *FlowWriter) updateIndex(status Status, startTime, endTime *time.Time, duration *int64) {
	w.index.UpdateFlow(w.flow.ID, &FlowUpdate{
		Status:    status,
		StartTime: startTime,
		EndTime:   endTime,
		Duration:  duration,
		Commands:  w.commandSummary(),
		Device:    w.flow.Device, // Include actual device that ran this flow
	})
}

// updateIndexProgress updates the index with progress only.
func (w *FlowWriter) updateIndexProgress() {
	w.index.UpdateFlow(w.flow.ID, &FlowUpdate{
		Status:   StatusRunning,
		Commands: w.commandSummary(),
	})
}

// commandSummary computes command summary.
func (w *FlowWriter) commandSummary() CommandSummary {
	var s CommandSummary
	s.Total = len(w.flow.Commands)

	for i, cmd := range w.flow.Commands {
		switch cmd.Status {
		case StatusPassed:
			s.Passed++
		case StatusFailed:
			s.Failed++
		case StatusSkipped:
			s.Skipped++
		case StatusRunning:
			s.Running++
			idx := i
			s.Current = &idx
		case StatusPending:
			s.Pending++
		}
	}

	return s
}

// SetHookCommands records the steps a hook ran (HookOnFlowStart or
// HookOnFlowComplete), with their status, error and screenshots, so a flow
// that failed in a hook shows why.
func (w *FlowWriter) SetHookCommands(hook string, commands []Command) {
	w.lock()
	defer w.mu.Unlock()
	switch hook {
	case HookOnFlowStart:
		w.flow.OnFlowStart = commands
	case HookOnFlowComplete:
		w.flow.OnFlowComplete = commands
	default:
		return
	}
	w.flush()
}

// SkipRemainingCommands marks all pending commands as skipped.
// Called when a command fails and we need to skip the rest.
func (w *FlowWriter) SkipRemainingCommands(fromIndex int) {
	w.lock()
	defer w.mu.Unlock()
	for i := fromIndex; i < len(w.flow.Commands); i++ {
		if w.flow.Commands[i].Status == StatusPending {
			w.flow.Commands[i].Status = StatusSkipped
		}
	}
	w.flush()
}
