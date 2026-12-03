// Package report provides JSON-based test reporting with real-time updates.
//
// Architecture:
//   - report.json: Main index file (small, frequently updated, mutex-protected)
//   - flows/flow-XXX.json: Per-flow detail files (no lock needed)
//   - assets/flow-XXX/: Per-flow artifacts (screenshots, videos, logs)
//
// The index file serves as single source of truth for status and change tracking.
// Consumers poll report.json and only fetch changed flow details as needed.
package report

import (
	"fmt"
	"time"
)

// Version is the report schema version.
const Version = "1.0.0"

// Status represents the execution status.
type Status string

// Status values.
const (
	StatusPending Status = "pending"
	StatusRunning Status = "running"
	StatusPassed  Status = "passed"
	StatusFailed  Status = "failed"
	StatusSkipped Status = "skipped"
)

// IsTerminal returns true if the status is a final state.
func (s Status) IsTerminal() bool {
	return s == StatusPassed || s == StatusFailed || s == StatusSkipped
}

// ============================================================================
// INDEX (report.json)
// ============================================================================

// Index is the main report file that binds everything together.
// It contains minimal info for efficient polling and change detection.
type Index struct {
	Version       string      `json:"version"`
	UpdateSeq     uint64      `json:"updateSeq"`
	Status        Status      `json:"status"`
	StartTime     time.Time   `json:"startTime"`
	EndTime       *time.Time  `json:"endTime,omitempty"`
	LastUpdated   time.Time   `json:"lastUpdated"`
	Device        Device      `json:"device"`
	App           App         `json:"app"`
	CI            *CI         `json:"ci,omitempty"`
	MaestroRunner RunnerInfo  `json:"maestroRunner"`
	Summary       Summary     `json:"summary"`
	Flows         []FlowEntry `json:"flows"`
}

// Device contains device information.
type Device struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Platform    string `json:"platform"` // ios, android
	OSVersion   string `json:"osVersion"`
	Model       string `json:"model,omitempty"`
	SessionID   string `json:"sessionId,omitempty"` // Appium session ID
	IsSimulator bool   `json:"isSimulator"`
}

// App contains application information.
type App struct {
	ID      string `json:"id"` // Bundle ID or package name
	Name    string `json:"name,omitempty"`
	Version string `json:"version,omitempty"` // Version name, e.g. "1.16.0"
	// Build is the build number behind the version name — Android's
	// versionCode, iOS's CFBundleVersion. Reports outlive the run that produced
	// them, and a shared report site holds many runs of the same version, so
	// the build number is what identifies which binary was actually tested.
	Build string `json:"build,omitempty"`
}

// VersionLabel renders the app version for display, including the build number
// when it is known: "v1.16.0 (10009107)".
//
// The build number alone is still worth showing — an app can ship without a
// marketing version, and "which build" is the question the label exists to
// answer — so that case reads "build 10009107" rather than a bare parenthetical.
// Empty when neither is known, so callers can omit the field entirely.
func (a App) VersionLabel() string {
	switch {
	case a.Version != "" && a.Build != "":
		return fmt.Sprintf("v%s (%s)", a.Version, a.Build)
	case a.Version != "":
		return "v" + a.Version
	case a.Build != "":
		return "build " + a.Build
	default:
		return ""
	}
}

// CI contains CI/CD build information.
type CI struct {
	Provider      string `json:"provider,omitempty"`
	BuildID       string `json:"buildId,omitempty"`
	BuildURL      string `json:"buildUrl,omitempty"`
	Branch        string `json:"branch,omitempty"`
	Commit        string `json:"commit,omitempty"`
	CommitMessage string `json:"commitMessage,omitempty"`
}

// RunnerInfo contains maestro-runner information.
type RunnerInfo struct {
	Version string `json:"version"`
	Driver  string `json:"driver"` // appium, native, detox
}

// Summary contains aggregated counts.
type Summary struct {
	Total   int `json:"total"`
	Passed  int `json:"passed"`
	Failed  int `json:"failed"`
	Skipped int `json:"skipped"`
	Running int `json:"running"`
	Pending int `json:"pending"`
}

// FlowEntry is the index entry for a flow (minimal info).
type FlowEntry struct {
	Index          int            `json:"index"`            // Original position
	ID             string         `json:"id"`               // Unique flow ID
	Name           string         `json:"name"`             // Display name
	SourceFile     string         `json:"sourceFile"`       // Path to YAML file
	Tags           []string       `json:"tags,omitempty"`   // Tags for filtering
	Device         *Device        `json:"device,omitempty"` // Device that ran this flow (for multi-device runs)
	DataFile       string         `json:"dataFile"`         // Path to flow detail JSON
	AssetsDir      string         `json:"assetsDir"`        // Path to assets directory
	Status         Status         `json:"status"`
	UpdateSeq      uint64         `json:"updateSeq"`
	StartTime      *time.Time     `json:"startTime,omitempty"`
	EndTime        *time.Time     `json:"endTime,omitempty"`
	Duration       *int64         `json:"duration,omitempty"` // milliseconds
	LastUpdated    *time.Time     `json:"lastUpdated,omitempty"`
	Commands       CommandSummary `json:"commands"`
	Attempts       int            `json:"attempts"`
	AttemptHistory []AttemptEntry `json:"attemptHistory,omitempty"`
	Error          *string        `json:"error,omitempty"`
}

// CommandSummary contains command counts for a flow.
type CommandSummary struct {
	Total   int  `json:"total"`
	Passed  int  `json:"passed"`
	Failed  int  `json:"failed"`
	Skipped int  `json:"skipped"`
	Running int  `json:"running"`
	Pending int  `json:"pending"`
	Current *int `json:"current,omitempty"` // Currently running command index
}

// AttemptEntry tracks retry attempts.
type AttemptEntry struct {
	Attempt  int    `json:"attempt"`
	DataFile string `json:"dataFile"`
	Status   Status `json:"status"`
	Duration int64  `json:"duration"` // milliseconds
	Error    string `json:"error,omitempty"`
}

// ============================================================================
// FLOW DETAIL (flows/flow-XXX.json)
// ============================================================================

// FlowDetail contains full flow execution details.
type FlowDetail struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	SourceFile string   `json:"sourceFile"`
	Tags       []string `json:"tags,omitempty"`
	// Properties are the flow's custom `properties:` map, emitted as JUnit
	// testcase properties so flows can carry test-tracking ids into CI.
	Properties map[string]string `json:"properties,omitempty"`
	Device     *Device           `json:"device,omitempty"` // Device that ran this flow (for multi-device runs)
	StartTime  time.Time         `json:"startTime"`
	EndTime    *time.Time        `json:"endTime,omitempty"`
	Duration   *int64            `json:"duration,omitempty"` // milliseconds
	Commands   []Command         `json:"commands"`
	// OnFlowStart and OnFlowComplete are the steps the flow's hooks ran, kept
	// apart from Commands so the body's commands keep their indexes. Empty
	// when the flow has no such hook or it did not run.
	OnFlowStart    []Command     `json:"onFlowStart,omitempty"`
	OnFlowComplete []Command     `json:"onFlowComplete,omitempty"`
	StepLatency    *StepLatency  `json:"stepLatency,omitempty"` // p50/p95/max over this flow's commands
	Artifacts      FlowArtifacts `json:"artifacts"`
	ConsoleLogs    []ConsoleLog  `json:"consoleLogs,omitempty"` // Browser console / page errors captured during the flow (web only)
}

// Hook names, as written in a flow's config and as the type of the group
// CommandsWithHooks puts a hook's steps under.
const (
	HookOnFlowStart    = "onFlowStart"
	HookOnFlowComplete = "onFlowComplete"
)

// CommandsWithHooks is the flow's commands with each hook's steps as one
// group command around them: onFlowStart first, onFlowComplete last. The
// reports that list a flow's steps in order (JUnit, Allure) read this; the
// flow's JSON keeps the three lists apart.
func (d *FlowDetail) CommandsWithHooks() []Command {
	if len(d.OnFlowStart) == 0 && len(d.OnFlowComplete) == 0 {
		return d.Commands
	}
	all := make([]Command, 0, len(d.Commands)+2)
	if len(d.OnFlowStart) > 0 {
		all = append(all, hookGroup(HookOnFlowStart, d.OnFlowStart))
	}
	all = append(all, d.Commands...)
	if len(d.OnFlowComplete) > 0 {
		all = append(all, hookGroup(HookOnFlowComplete, d.OnFlowComplete))
	}
	return all
}

// hookGroup is a hook's steps as one command: failed when a step failed,
// lasting as long as its steps together.
func hookGroup(name string, steps []Command) Command {
	group := Command{ID: name, Type: name, YAML: name, Status: StatusPassed, SubCommands: steps}
	var total int64
	for i := range steps {
		if steps[i].Status == StatusFailed {
			group.Status = StatusFailed
		}
		if steps[i].Duration != nil {
			total += *steps[i].Duration
		}
	}
	group.StartTime = steps[0].StartTime
	group.EndTime = steps[len(steps)-1].EndTime
	group.Duration = &total
	return group
}

// ConsoleLog represents a single browser console message or uncaught JS
// exception captured during a web flow. Levels: "log", "warn", "error",
// "info", "debug", "exception".
type ConsoleLog struct {
	Level   string `json:"level"`
	Message string `json:"message"`
}

// Command represents a single command execution.
type Command struct {
	ID        string         `json:"id"`
	Index     int            `json:"index"`
	Type      string         `json:"type"`
	Label     string         `json:"label,omitempty"` // Human-readable description from YAML label field
	YAML      string         `json:"yaml,omitempty"`
	Status    Status         `json:"status"`
	StartTime *time.Time     `json:"startTime,omitempty"`
	EndTime   *time.Time     `json:"endTime,omitempty"`
	Duration  *int64         `json:"duration,omitempty"` // milliseconds
	Params    *CommandParams `json:"params,omitempty"`
	Element   *Element       `json:"element,omitempty"`
	Error     *Error         `json:"error,omitempty"`
	// Message is what a passed step reports about its outcome when passing
	// alone does not say it ("Airplane mode already enabled"). Most steps
	// leave it empty.
	Message     string           `json:"message,omitempty"`
	Artifacts   CommandArtifacts `json:"artifacts"`
	SubCommands []Command        `json:"subCommands,omitempty"` // For runFlow, repeat, retry
	Logs        []string         `json:"logs,omitempty"`        // console.log/warn/error output of the step's scripts
}

// CommandParams contains command-specific parameters.
type CommandParams struct {
	Selector  *Selector `json:"selector,omitempty"`
	Text      string    `json:"text,omitempty"`
	Direction string    `json:"direction,omitempty"`
	Timeout   int       `json:"timeout,omitempty"`
}

// Selector represents an element selector.
type Selector struct {
	Type     string `json:"type"` // id, text, accessibilityId, xpath, class, index
	Value    string `json:"value"`
	Optional bool   `json:"optional,omitempty"`
}

// Element contains information about the found element.
type Element struct {
	Found  bool    `json:"found"`
	ID     string  `json:"id,omitempty"`
	Text   string  `json:"text,omitempty"`
	Class  string  `json:"class,omitempty"`
	Bounds *Bounds `json:"bounds,omitempty"`
}

// Bounds represents element bounds.
type Bounds struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

// Error contains error details.
type Error struct {
	Type       string `json:"type"` // assertion, timeout, element_not_found, app_crash, network, unknown
	Message    string `json:"message"`
	Details    string `json:"details,omitempty"`
	Suggestion string `json:"suggestion,omitempty"`
}

// ============================================================================
// ARTIFACTS (paths only, never inline data)
// ============================================================================

// FlowArtifacts contains flow-level artifact paths.
type FlowArtifacts struct {
	Video string `json:"video,omitempty"`
	// VideoStartTime is when the recording started, so a step's start time
	// can be placed on the video. Within about a second: a recorder takes a
	// moment to produce its first frame.
	VideoStartTime  *time.Time       `json:"videoStartTime,omitempty"`
	VideoTimestamps []VideoTimestamp `json:"videoTimestamps,omitempty"`
	DeviceLog       string           `json:"deviceLog,omitempty"`
	AppLog          string           `json:"appLog,omitempty"`
}

// VideoTimestamp maps command index to video time.
type VideoTimestamp struct {
	CommandIndex int   `json:"commandIndex"`
	VideoTimeMs  int64 `json:"videoTimeMs"`
}

// CommandArtifacts contains command-level artifact paths.
type CommandArtifacts struct {
	ScreenshotBefore string `json:"screenshotBefore,omitempty"`
	ScreenshotAfter  string `json:"screenshotAfter,omitempty"`
	ViewHierarchy    string `json:"viewHierarchy,omitempty"`
}

// ============================================================================
// UPDATE TYPES
// ============================================================================

// FlowUpdate contains the fields to update in index for a flow.
type FlowUpdate struct {
	Status    Status
	StartTime *time.Time
	EndTime   *time.Time
	Duration  *int64
	Commands  CommandSummary
	Error     *string
	Device    *Device // Actual device that ran this flow (for parallel execution)
}
