package executor

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/devicelab-dev/maestro-runner/pkg/core"
	"github.com/devicelab-dev/maestro-runner/pkg/flow"
	"github.com/devicelab-dev/maestro-runner/pkg/jsengine"
)

// envVarPattern matches ALL_CAPS identifiers that look like env variables
var envVarPattern = regexp.MustCompile(`\b([A-Z][A-Z0-9_]{2,})\b`)

// A `when:`/`while:` visible/notVisible check with no timeout of its own gets
// Maestro's budget: the 7s optional-find timeout less the time since the last
// step ended, so a check right after a slow step resolves quickly while one
// right after a quick step still waits for UI that is on its way (duckduckgo
// shows its saved-login prompt more than 1s after the page loads). The budget
// never drops below minConditionTimeoutMs. A present element resolves at
// once either way. --condition-timeout / SetConditionTimeout sets a fixed
// budget instead, and `timeout:` overrides per condition. (#110)
const (
	maestroConditionTimeoutMs = 7000
	minConditionTimeoutMs     = 1000
)

// ScriptEngine handles JavaScript execution and variable management.
type ScriptEngine struct {
	js                 *jsengine.Engine
	variables          map[string]string
	flowDir            string // Directory of current flow (for resolving relative paths)
	conditionTimeoutMs int    // fixed timeout for when/while condition checks; 0 = Maestro's budget
	lastInteraction    time.Time
	// external names the variables that came from outside the flow files
	// (-e, --env-file, workspace config, the shell). Step names never show
	// their values, which may be secrets.
	external map[string]bool
}

// NewScriptEngine creates a new script engine.
func NewScriptEngine() *ScriptEngine {
	return &ScriptEngine{
		js:        jsengine.New(),
		variables: make(map[string]string),
	}
}

// MarkInteraction records that a step just ended, the point Maestro measures
// a condition's budget from.
func (se *ScriptEngine) MarkInteraction() {
	se.lastInteraction = time.Now()
}

// conditionBudgetMs is the timeout for a when/while check with none of its own.
func (se *ScriptEngine) conditionBudgetMs() int {
	if se.conditionTimeoutMs > 0 {
		return se.conditionTimeoutMs
	}
	budget := maestroConditionTimeoutMs
	if !se.lastInteraction.IsZero() {
		budget -= int(time.Since(se.lastInteraction).Milliseconds())
	}
	if budget < minConditionTimeoutMs {
		return minConditionTimeoutMs
	}
	return budget
}

// SetConditionTimeout sets a fixed timeout (ms) for `when:`/`while:` condition
// checks that don't specify their own. A non-positive value keeps Maestro's
// budget.
func (se *ScriptEngine) SetConditionTimeout(ms int) {
	if ms > 0 {
		se.conditionTimeoutMs = ms
	}
}

// SetInsecureHTTP toggles TLS verification skipping for runScript http.* calls
// (the --insecure flag). A per-request `insecure` option still overrides it.
func (se *ScriptEngine) SetInsecureHTTP(v bool) {
	if se.js != nil {
		se.js.SetInsecureHTTP(v)
	}
}

// Close cleans up the script engine.
func (se *ScriptEngine) Close() {
	if se.js != nil {
		se.js.Close()
	}
}

// SetFlowDir sets the current flow directory for relative path resolution.
func (se *ScriptEngine) SetFlowDir(dir string) {
	se.flowDir = dir
	if se.js != nil {
		se.js.SetRequireBaseDir(dir)
	}
}

// FlowDir returns the current flow directory used for relative path resolution.
func (se *ScriptEngine) FlowDir() string {
	return se.flowDir
}

// SetVariable sets a variable in both Go map and JS engine.
func (se *ScriptEngine) SetVariable(name, value string) {
	se.variables[name] = value
	se.js.SetVariable(name, value)
}

// SetVariables sets multiple variables.
func (se *ScriptEngine) SetVariables(vars map[string]string) {
	for k, v := range vars {
		se.SetVariable(k, v)
	}
}

// SetExternalVariables sets variables that came from outside the flow files
// (-e, --env-file, workspace config). Step names never show their values.
func (se *ScriptEngine) SetExternalVariables(vars map[string]string) {
	for k, v := range vars {
		se.SetVariable(k, v)
		se.markExternal(k)
	}
}

func (se *ScriptEngine) markExternal(name string) {
	if se.external == nil {
		se.external = map[string]bool{}
	}
	se.external[name] = true
}

// displayVarRef is a plain ${NAME} reference, the only kind step names expand.
var displayVarRef = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// DisplayText expands the plain ${NAME} references in a step's name whose
// values were defined in the flow files: a flow's env:, a runFlow's env:,
// defineVariables, a command's output. A variable from outside the flow
// (-e, --env-file, workspace config, the shell) stays ${NAME}, and so does a
// flow value that contains one of their values (env: {PASS: ${PASSWORD}}),
// since either may be a secret. Expressions other than a plain name are left
// as written.
func (se *ScriptEngine) DisplayText(text string) string {
	if se == nil || !strings.Contains(text, "${") {
		return text
	}
	return displayVarRef.ReplaceAllStringFunc(text, func(ref string) string {
		name := ref[2 : len(ref)-1]
		value, ok := se.variables[name]
		if !ok || se.external[name] || se.carriesExternal(value) {
			return ref
		}
		return value
	})
}

// carriesExternal reports whether value holds the value of an external
// variable: all of it, or (for values long enough to be a secret) part of it.
func (se *ScriptEngine) carriesExternal(value string) bool {
	for name := range se.external {
		ext := se.variables[name]
		if ext == "" {
			continue
		}
		if value == ext || (len(ext) >= 6 && strings.Contains(value, ext)) {
			return true
		}
	}
	return false
}

// UnsetVariable removes a variable from both the Go map and the JS engine.
func (se *ScriptEngine) UnsetVariable(name string) {
	delete(se.variables, name)
	se.js.UnsetVariable(name)
}

// ImportSystemEnv imports system environment variables into the script engine.
// Only imports variables matching the pattern (uppercase with underscores).
func (se *ScriptEngine) ImportSystemEnv() {
	for _, env := range os.Environ() {
		parts := strings.SplitN(env, "=", 2)
		if len(parts) == 2 {
			name := parts[0]
			value := parts[1]
			// Import if it matches env var pattern (uppercase like THING, MY_VAR)
			if envVarPattern.MatchString(name) {
				se.SetVariable(name, value)
				se.markExternal(name)
			}
		}
	}
}

// GetVariable returns a variable value.
func (se *ScriptEngine) GetVariable(name string) string {
	return se.variables[name]
}

// Variables returns a copy of every variable currently defined, for callers
// that need to hand the whole set to something outside the engine — a shell
// command's environment, for instance.
func (se *ScriptEngine) Variables() map[string]string {
	out := make(map[string]string, len(se.variables))
	for name, value := range se.variables {
		out[name] = value
	}
	return out
}

// SetPlatform sets the platform in the JS engine.
func (se *ScriptEngine) SetPlatform(platform string) {
	se.js.SetPlatform(platform)
}

// SetCopiedText sets the copied text in the JS engine.
func (se *ScriptEngine) SetCopiedText(text string) {
	se.js.SetCopiedText(text)
}

// GetCopiedText returns the stored copied text.
func (se *ScriptEngine) GetCopiedText() string {
	return se.js.GetCopiedText()
}

// GetOutput returns the JS output variables.
func (se *ScriptEngine) GetOutput() map[string]interface{} {
	return se.js.GetOutput()
}

// SyncOutputToVariables copies JS output back to variables.
func (se *ScriptEngine) SyncOutputToVariables() {
	for k, v := range se.js.GetOutput() {
		se.SetVariable(k, fmt.Sprintf("%v", v))
	}
}

// ExpandVariables expands ${expr} and $VAR syntax in text. A ${expr} that
// throws is left as written; expand returns its error instead.
func (se *ScriptEngine) ExpandVariables(text string) string {
	text, _ = se.expand(text)
	return text
}

// expand is ExpandVariables that also returns the error of the first ${expr}
// that threw. A step fails with it: Maestro evaluates a command's scripts as
// part of running it and fails the command with the JavaScript error
// (Orchestra.kt executeCommands), even when the command is optional.
func (se *ScriptEngine) expand(text string) (string, error) {
	// First pass: JS engine for ${expression} syntax
	text, err := se.js.ExpandVariables(text)

	// Second pass: expand $VAR syntax (without braces)
	// Sort by length (longest first) to avoid partial matches
	names := make([]string, 0, len(se.variables))
	for name := range se.variables {
		names = append(names, name)
	}
	sort.Slice(names, func(i, j int) bool {
		return len(names[i]) > len(names[j])
	})

	for _, name := range names {
		value := se.variables[name]
		text = expandDollarVar(text, name, value)
	}

	return text, err
}

// expandDollarVar replaces $VAR with value, checking word boundaries.
func expandDollarVar(text, name, value string) string {
	pattern := "$" + name
	idx := 0
	for {
		pos := strings.Index(text[idx:], pattern)
		if pos == -1 {
			break
		}
		pos += idx

		// Check if followed by alphanumeric (would be different variable)
		endPos := pos + len(pattern)
		if endPos < len(text) {
			next := text[endPos]
			if (next >= 'a' && next <= 'z') || (next >= 'A' && next <= 'Z') ||
				(next >= '0' && next <= '9') || next == '_' {
				idx = endPos
				continue
			}
		}

		// Replace
		text = text[:pos] + value + text[endPos:]
		idx = pos + len(value)
	}
	return text
}

// RunScript executes a JavaScript script.
//
// The user's script body runs inside an IIFE so that top-level `const`/`let`/
// `var`/`function` declarations are function-scoped to this invocation. This
// matches Maestro CLI semantics (each runScript gets a fresh scope) and
// avoids the `SyntaxError: Identifier 'foo' has already been declared`
// collision that hits any flow that runs the same script — or two scripts
// declaring the same name — more than once (issue #70). State that should
// outlive a single runScript call still goes through the global `output`
// bag, exactly as documented.
func (se *ScriptEngine) RunScript(script string, env map[string]string) error {
	// The script runs as written. Flow variables reach it as plain names
	// (testID, platform); ${...} in a script is JavaScript, a template
	// literal, as in Maestro. Expanding it as a flow variable turned Expo's
	// `${SERVER_URL}/process` into "/process" before the script ran.

	// Apply env variables for the duration of THIS script only, expanded so
	// values like "mockoon-cli start --port ${output.port}" resolve before the
	// script reads them (#107). Scoped via save/restore so a value set here
	// doesn't leak into later runScript calls — matching Maestro's per-script
	// env scope (#109). restore() reverts each var to its prior value, or
	// unsets it entirely if it didn't exist before this run.
	restore, err := se.applyScopedEnv(env)
	defer restore()
	if err != nil {
		return err
	}

	// Pre-define any referenced-but-undeclared identifier as undefined so the
	// script can use optional env vars via `someVar || default` or
	// `typeof someVar` without a ReferenceError — matching Maestro, where
	// undeclared variables evaluate to undefined rather than throwing (#109).
	// DefineUndefinedIfMissing is conservative (it skips real globals/builtins
	// and already-defined vars), and a local declaration in the script shadows
	// the predefined undefined, so this can't clobber the script's own
	// functions or variables.
	for _, name := range referencedIdentifiers(script) {
		se.js.DefineUndefinedIfMissing(name)
	}

	// Execute the user script inside an IIFE for fresh-scope semantics.
	// The leading newline preserves source-line numbers in error messages.
	wrapped := "(function(){\n" + script + "\n})()"
	if err := se.js.RunScript(wrapped); err != nil {
		return err
	}

	// Sync output back to variables
	se.SyncOutputToVariables()
	return nil
}

// applyScopedEnv sets env vars (with their values variable-expanded) for one
// script run and returns a restore func. Each var is reverted to its prior
// value afterward — or unset if it had none — so runScript env never persists
// into a subsequent script. The error is the first value whose ${...} threw;
// the restore func undoes the scope either way.
func (se *ScriptEngine) applyScopedEnv(env map[string]string) (func(), error) {
	type prev struct {
		val     string
		existed bool
	}
	saved := make(map[string]prev, len(env))
	for k := range env {
		v, ok := se.variables[k]
		saved[k] = prev{val: v, existed: ok}
	}
	x := &expansion{se: se}
	for k, v := range env {
		se.SetVariable(k, x.text(v))
	}
	return func() {
		for k, p := range saved {
			if p.existed {
				se.SetVariable(k, p.val)
			} else {
				se.UnsetVariable(k)
			}
		}
	}, x.err
}

// jsIdentifierPattern matches JavaScript identifiers. The scan is deliberately
// liberal (it also matches property names and tokens inside strings) — that's
// harmless because DefineUndefinedIfMissing only ever defines names that aren't
// already real globals or declared variables.
var jsIdentifierPattern = regexp.MustCompile(`[A-Za-z_$][A-Za-z0-9_$]*`)

// jsHardKeywords are reserved words that can never be a variable reference, so
// there's no point predefining them. Contextual keywords that ARE valid
// identifiers (async, await, let, of, yield, from, …) are intentionally NOT
// here — e.g. a script may use `async` as an optional env var name.
var jsHardKeywords = map[string]bool{
	"var": true, "const": true, "function": true, "return": true,
	"if": true, "else": true, "for": true, "while": true, "do": true,
	"switch": true, "case": true, "default": true, "break": true,
	"continue": true, "new": true, "delete": true, "typeof": true,
	"instanceof": true, "in": true, "void": true, "this": true,
	"true": true, "false": true, "null": true, "undefined": true,
	"try": true, "catch": true, "finally": true, "throw": true,
	"class": true, "extends": true, "super": true, "import": true,
	"export": true,
}

// referencedIdentifiers returns the distinct identifier-like tokens in a script
// worth predefining as undefined (keywords removed). See RunScript for why
// over-matching here is safe.
func referencedIdentifiers(script string) []string {
	seen := make(map[string]bool)
	var out []string
	for _, name := range jsIdentifierPattern.FindAllString(script, -1) {
		if jsHardKeywords[name] || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}

// EvalCondition evaluates a script condition and returns true/false.
func (se *ScriptEngine) EvalCondition(script string) (bool, error) {
	// Extract JS from ${...} wrapper if present
	script = extractJS(script)
	// Expand any remaining $VAR style variables
	script = se.expandDollarVars(script)

	// An undeclared name is undefined, not a ReferenceError, as in Maestro's
	// JS engine (GraalJsEngine.kt:198-204).
	for _, name := range referencedIdentifiers(script) {
		se.js.DefineUndefinedIfMissing(name)
	}

	result, err := se.js.Eval(script)
	if err != nil {
		return false, err
	}

	// Convert result to boolean
	switch v := result.(type) {
	case bool:
		return v, nil
	case string:
		return maestroTruthy(v), nil
	case int64:
		return v != 0, nil
	case float64:
		return v != 0, nil
	default:
		return result != nil, nil
	}
}

// maestroTruthy is how Maestro reads the value of a `true:` condition or an
// assertTrue: false when it is blank, "false" in any case, "undefined",
// "null" or a number equal to zero, and true otherwise, so "abc" is true
// (Orchestra.kt:1030-1052).
func maestroTruthy(value string) bool {
	if strings.TrimSpace(value) == "" || strings.EqualFold(value, "false") ||
		value == "undefined" || value == "null" {
		return false
	}
	if f, err := strconv.ParseFloat(strings.TrimSpace(value), 64); err == nil && f == 0 {
		return false
	}
	return true
}

// isWholeExpression reports whether text is one ${...} and nothing else.
func isWholeExpression(text string) bool {
	s := strings.TrimSpace(text)
	if !strings.HasPrefix(s, "${") {
		return false
	}
	depth := 0
	for i := 1; i < len(s); i++ {
		switch s[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i == len(s)-1
			}
		}
	}
	return false
}

// ResolvePath resolves a relative path against the flow directory.
func (se *ScriptEngine) ResolvePath(path string) string {
	if filepath.IsAbs(path) || se.flowDir == "" {
		return path
	}
	return filepath.Join(se.flowDir, path)
}

// ============================================
// Step Execution Helpers
// ============================================

// ExecuteDefineVariables handles defineVariables step.
func (se *ScriptEngine) ExecuteDefineVariables(step *flow.DefineVariablesStep) *core.CommandResult {
	for k, v := range step.Env {
		se.SetVariable(k, se.ExpandVariables(v))
	}
	return &core.CommandResult{
		Success: true,
		Message: fmt.Sprintf("Defined %d variable(s)", len(step.Env)),
	}
}

// ExecuteRunScript handles runScript step.
func (se *ScriptEngine) ExecuteRunScript(step *flow.RunScriptStep) *core.CommandResult {
	script := step.ScriptPath()

	// Check if it's a file path (ends with .js)
	isFile := strings.HasSuffix(script, ".js")
	scriptDir := ""
	if isFile {
		filePath := se.ResolvePath(script)
		content, err := os.ReadFile(filePath)
		if err != nil {
			return &core.CommandResult{
				Success: false,
				Error:   err,
				Message: fmt.Sprintf("Cannot read script file: %s", filePath),
			}
		}
		script = string(content)
		scriptDir = filepath.Dir(filePath)
	}

	// A script file's relative require() looks beside the script first, then
	// in the flow's directory (#253); an inline script (scriptDir "") uses
	// the flow's directory only.
	err := se.js.WithRequireScriptDir(scriptDir, func() error {
		return se.RunScript(script, step.Env)
	})
	if err != nil {
		return &core.CommandResult{
			Success: false,
			Error:   err,
			Message: fmt.Sprintf("Script execution failed: %v", err),
		}
	}

	return &core.CommandResult{
		Success: true,
		Message: "Script executed successfully",
	}
}

// ExecuteEvalScript handles evalScript step.
func (se *ScriptEngine) ExecuteEvalScript(step *flow.EvalScriptStep) *core.CommandResult {
	script := extractJS(step.Script)
	if err := se.js.RunScript(script); err != nil {
		return &core.CommandResult{
			Success: false,
			Error:   err,
			Message: fmt.Sprintf("Eval failed: %v", err),
		}
	}

	// Sync output back to variables
	se.SyncOutputToVariables()

	return &core.CommandResult{
		Success: true,
		Message: "Eval completed",
	}
}

// extractJS extracts JavaScript from ${...} wrapper if present.
// Maestro uses ${...} syntax to indicate JavaScript expressions.
func extractJS(script string) string {
	script = strings.TrimSpace(script)
	if strings.HasPrefix(script, "${") && strings.HasSuffix(script, "}") {
		return script[2 : len(script)-1]
	}
	return script
}

// expandDollarVars expands $VAR syntax (without braces) using stored variables.
func (se *ScriptEngine) expandDollarVars(text string) string {
	// Sort by length (longest first) to avoid partial matches
	names := make([]string, 0, len(se.variables))
	for name := range se.variables {
		names = append(names, name)
	}
	sort.Slice(names, func(i, j int) bool {
		return len(names[i]) > len(names[j])
	})

	for _, name := range names {
		value := se.variables[name]
		text = expandDollarVar(text, name, value)
	}

	return text
}

// ExecuteAssertTrue handles assertTrue step.
func (se *ScriptEngine) ExecuteAssertTrue(step *flow.AssertTrueStep) *core.CommandResult {
	result, err := se.EvalCondition(step.Script)
	if err != nil {
		return &core.CommandResult{
			Success: false,
			Error:   err,
			Message: fmt.Sprintf("Assertion evaluation failed: %v", err),
		}
	}

	if !result {
		return &core.CommandResult{
			Success: false,
			Error:   fmt.Errorf("assertion failed"),
			Message: fmt.Sprintf("assertTrue failed: %s", step.Script),
		}
	}

	return &core.CommandResult{
		Success: true,
		Message: "Assertion passed",
	}
}

// TakeConsoleLogs returns the console.log/warn/error lines scripts printed
// since the last call, for the step that ran them.
func (se *ScriptEngine) TakeConsoleLogs() []string {
	if se == nil || se.js == nil {
		return nil
	}
	return se.js.TakeLogs()
}

// ExecuteAssertCondition handles assertCondition step.
func (se *ScriptEngine) ExecuteAssertCondition(ctx context.Context, step *flow.AssertConditionStep, driver core.Driver) *core.CommandResult {
	cond := step.Condition

	// Check platform condition
	if cond.Platform != "" {
		info := driver.GetPlatformInfo()
		if info != nil && !strings.EqualFold(info.Platform, cond.Platform) {
			// Skip on wrong platform (not a failure)
			return &core.CommandResult{
				Success: true,
				Message: fmt.Sprintf("Skipped on platform %s", info.Platform),
			}
		}
	}

	// Check visible condition
	if cond.Visible != nil {
		visibleStep := &flow.AssertVisibleStep{Selector: *cond.Visible}
		// Assertion: keep the driver's full optional-find wait (fallback 0).
		visibleStep.TimeoutMs = conditionTimeout(cond, cond.Visible, 0)
		result := driver.Execute(visibleStep)
		if !result.Success {
			return &core.CommandResult{
				Success: false,
				Error:   fmt.Errorf("visible condition failed"),
				Message: "assertCondition: visible element not found",
			}
		}
	}

	// Check notVisible condition
	if cond.NotVisible != nil {
		notVisibleStep := &flow.AssertNotVisibleStep{Selector: *cond.NotVisible}
		notVisibleStep.TimeoutMs = conditionTimeout(cond, cond.NotVisible, 0)
		result := driver.Execute(notVisibleStep)
		if !result.Success {
			return &core.CommandResult{
				Success: false,
				Error:   fmt.Errorf("notVisible condition failed"),
				Message: "assertCondition: element is still visible",
			}
		}
	}

	// Check script condition
	if cond.Script != "" {
		result, err := se.EvalCondition(cond.Script)
		if err != nil {
			return &core.CommandResult{
				Success: false,
				Error:   err,
				Message: fmt.Sprintf("Script condition evaluation failed: %v", err),
			}
		}
		if !result {
			return &core.CommandResult{
				Success: false,
				Error:   fmt.Errorf("script condition returned false"),
				Message: fmt.Sprintf("assertCondition: %s returned false", cond.Script),
			}
		}
	}

	return &core.CommandResult{
		Success: true,
		Message: "Condition passed",
	}
}

// CheckCondition evaluates a flow.Condition and returns true if met. The error
// is a `true:` ${...} that threw: Maestro fails the command with it rather
// than reading it as false.
func (se *ScriptEngine) CheckCondition(ctx context.Context, cond flow.Condition, driver core.Driver) (bool, error) {
	// Check platform (first — no device call needed)
	if cond.Platform != "" {
		if info := driver.GetPlatformInfo(); info != nil {
			if !strings.EqualFold(cond.Platform, info.Platform) {
				return false, nil
			}
		}
	}

	// Check visible
	if cond.Visible != nil {
		visibleStep := &flow.AssertVisibleStep{Selector: *cond.Visible}
		// when/while: an unmet condition should fail fast (#110).
		visibleStep.TimeoutMs = conditionTimeout(cond, cond.Visible, se.conditionBudgetMs())
		visibleStep.Optional = true
		result := driver.Execute(visibleStep)
		if !result.Success {
			return false, nil
		}
	}

	// Check notVisible
	if cond.NotVisible != nil {
		notVisibleStep := &flow.AssertNotVisibleStep{Selector: *cond.NotVisible}
		notVisibleStep.TimeoutMs = conditionTimeout(cond, cond.NotVisible, se.conditionBudgetMs())
		notVisibleStep.Optional = true
		result := driver.Execute(notVisibleStep)
		if !result.Success {
			return false, nil
		}
	}

	// Check script condition. A script with no ${...} is text Maestro never
	// evaluates, so an error running it as JavaScript stays a false condition.
	if cond.Script != "" {
		result, err := se.EvalCondition(cond.Script)
		if err != nil && isWholeExpression(cond.Script) {
			return false, fmt.Errorf("%s: %w", strings.TrimSpace(cond.Script), err)
		}
		if err != nil || !result {
			return false, nil
		}
	}

	return true, nil
}

// conditionTimeout returns the timeout to use for a condition check.
// Priority: 1) Condition.Timeout, 2) Selector.Timeout, 3) the caller's fallback.
// A fallback of 0 lets the driver apply its OptionalFindTimeout (7s) — used for
// assertCondition, where an asserted element should be waited for. The when/
// while path passes conditionBudgetMs() so an unmet condition fails
// fast instead of blocking 7s (#110).
func conditionTimeout(cond flow.Condition, sel *flow.Selector, fallback int) int {
	if cond.Timeout > 0 {
		return cond.Timeout
	}
	if sel != nil && sel.Timeout > 0 {
		return sel.Timeout
	}
	return fallback
}

// withEnvVars applies environment variables and returns a restore function.
// Values are expanded through ExpandVariables to support ${VAR || "default"} syntax.
// The restore puts back what each key held and removes a key that was not set
// before, as Maestro's leaveEnvScope does (GraalJsEngine.kt:223-238), rather
// than leaving it set to "". The error is the first value whose ${...} threw.
func (se *ScriptEngine) withEnvVars(env map[string]string) (func(), error) {
	return se.applyScopedEnv(env)
}

// parseBoolExpr converts the resolved value of an `enabled:` argument into a
// boolean. Accepts "true"/"false", "enabled"/"disabled", "on"/"off",
// "yes"/"no", "1"/"0" (case-insensitive); anything else is treated as false.
func parseBoolExpr(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "true", "enabled", "on", "yes", "1", "dark":
		return true
	}
	return false
}

// ParseInt parses an integer from string, supporting variable expansion.
// Invalid or empty input silently yields defaultVal. Callers that need to
// reject malformed input (e.g. `times: abc`) should use ParseIntStrict.
func (se *ScriptEngine) ParseInt(s string, defaultVal int) int {
	val, _ := se.ParseIntStrict(s, defaultVal)
	return val
}

// ParseIntStrict parses an integer from string with variable expansion and
// "10_000" grouping. An empty value (field unspecified) yields defaultVal with
// no error; a non-empty value that is not a valid integer yields defaultVal and
// an error, so callers can surface a clear message instead of silently falling
// back to the default.
func (se *ScriptEngine) ParseIntStrict(s string, defaultVal int) (int, error) {
	expanded, err := se.expand(s)
	if err != nil {
		return defaultVal, err
	}
	expanded = strings.ReplaceAll(expanded, "_", "")
	if strings.TrimSpace(expanded) == "" {
		return defaultVal, nil
	}
	val, err := strconv.Atoi(expanded)
	if err != nil {
		return defaultVal, fmt.Errorf("%q is not a valid integer", strings.TrimSpace(expanded))
	}
	return val, nil
}

// expansion expands the fields of one step or condition and keeps the first
// error, so a step whose ${...} threw fails with it, as in Maestro (see
// expand). It goes on expanding after an error: the step keeps every field
// that could be read, and the one that threw stays as written.
type expansion struct {
	se  *ScriptEngine
	err error
}

func (x *expansion) text(s string) string {
	out, err := x.se.expand(s)
	if x.err == nil {
		x.err = err
	}
	return out
}

// numberError is a number field whose ${...} resolved to something that is
// not a number the field takes. The step fails with it without running.
// optionalForgives is true where Maestro lets an optional step's failure go
// (a warning there; here the step is reported failed and the flow goes on):
// its timeout error is an InvalidCommand, which optional downgrades; a bad
// scroll speed is an InvalidNumericFieldValue, which it never does, and
// waitForAnimationToEnd's timeout fails as a NumberFormatException
// (Orchestra.kt executeCommands, Commands.kt).
type numberError struct {
	msg              string
	optionalForgives bool
}

func (e numberError) Error() string { return e.msg }

// number expands a number field's ${...} expression and returns its value,
// trimmed. ok is false when the expression threw; the error is kept.
func (x *expansion) number(expr string) (string, bool) {
	out, err := x.se.expand(expr)
	if err != nil {
		if x.err == nil {
			x.err = err
		}
		return "", false
	}
	return strings.TrimSpace(out), true
}

func (x *expansion) fail(err error) {
	if x.err == nil {
		x.err = err
	}
}

// timeout resolves a `timeout:` written as a ${...} expression into
// TimeoutMs, read as Maestro's parseTimeoutMs reads it: a whole number of
// milliseconds, `_` allowed (Maestro's extendedWaitUntil drops it; its
// scrollUntilVisible and waitForAnimationToEnd fail on it, so there this is
// lenient), surrounding spaces trimmed. A non-positive one is then the
// step's default, as when it is written as a literal. The expression is
// kept, so the step resolves it again each time it runs.
func (x *expansion) timeout(b *flow.BaseStep, optionalForgives bool) {
	if b.TimeoutExpr == "" {
		return
	}
	v, ok := x.number(b.TimeoutExpr)
	if !ok {
		return
	}
	ms, err := strconv.Atoi(strings.ReplaceAll(v, "_", ""))
	if err != nil {
		x.fail(numberError{
			msg:              fmt.Sprintf("%s timeout: %s is %q, not a number of milliseconds", b.StepType, b.TimeoutExpr, v),
			optionalForgives: optionalForgives,
		})
		return
	}
	b.TimeoutMs = ms
}

// scrollSpeed resolves scrollUntilVisible's `speed:` written as a ${...}
// expression into Speed: a whole number from 0 to 100, as Maestro's
// parseScrollSpeed takes and as a literal speed is checked at parse time.
func (x *expansion) scrollSpeed(s *flow.ScrollUntilVisibleStep) {
	if s.SpeedExpr == "" {
		return
	}
	v, ok := x.number(s.SpeedExpr)
	if !ok {
		return
	}
	speed, err := strconv.Atoi(v)
	if err != nil || speed < 0 || speed > 100 {
		x.fail(numberError{msg: fmt.Sprintf("scrollUntilVisible speed: %s is %q, not a number between 0 and 100", s.SpeedExpr, v)})
		return
	}
	s.Speed = speed
}

// envMap expands `${VAR}` / `${VAR || "default"}` in every value of a YAML
// `env:` map, in place.
func (x *expansion) envMap(env map[string]string) {
	for k, v := range env {
		env[k] = x.text(v)
	}
}

// stringMap returns a copy of m with variables expanded in both keys and
// values. Keys are expanded too so a permission name can itself be `${VAR}`
// (Maestro #3428). Returns m unchanged when empty.
func (x *expansion) stringMap(m map[string]string) map[string]string {
	if len(m) == 0 {
		return m
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[x.text(k)] = x.text(v)
	}
	return out
}

// ExpandStep expands variables in all string fields of a step.
// Note: This modifies the step in place. For steps used in loops,
// the parser creates fresh instances each iteration. The error is the first
// ${...} that threw: the step fails with it instead of running.
func (se *ScriptEngine) ExpandStep(step flow.Step) error {
	x := &expansion{se: se}
	switch s := step.(type) {
	case *flow.InputTextStep:
		s.Text = x.text(s.Text)
		s.Selector = *x.selector(&s.Selector)
	case *flow.TapOnStep:
		s.Selector = *x.selector(&s.Selector)
		s.Point = x.text(s.Point)
	case *flow.TapOnPointStep:
		s.Point = x.text(s.Point)
	case *flow.DoubleTapOnStep:
		s.Selector = *x.selector(&s.Selector)
	case *flow.LongPressOnStep:
		s.Selector = *x.selector(&s.Selector)
	case *flow.DragAndDropStep:
		s.From = *x.selector(&s.From)
		s.To = *x.selector(&s.To)
	case *flow.AssertVisibleStep:
		s.Selector = *x.selector(&s.Selector)
		s.Count = x.text(s.Count)
	case *flow.AssertNotVisibleStep:
		s.Selector = *x.selector(&s.Selector)
	case *flow.WaitUntilStep:
		if s.Visible != nil {
			s.Visible = x.selector(s.Visible)
		}
		if s.NotVisible != nil {
			s.NotVisible = x.selector(s.NotVisible)
		}
		x.timeout(&s.BaseStep, true)
	case *flow.ScrollUntilVisibleStep:
		s.Element = *x.selector(&s.Element)
		s.Direction = x.text(s.Direction)
		// Speed first, as Maestro evaluates it (ScrollUntilVisibleCommand
		// evaluateScripts): with both bad, the speed's error is the step's.
		x.scrollSpeed(s)
		x.timeout(&s.BaseStep, true)
	case *flow.WaitForAnimationToEndStep:
		x.timeout(&s.BaseStep, false)
	case *flow.SetAirplaneModeStep:
		if str, ok := s.EnabledRaw.(string); ok {
			s.Enabled = parseBoolExpr(x.text(str))
		}
	case *flow.SetDarkModeStep:
		if str, ok := s.EnabledRaw.(string); ok {
			s.Enabled = parseBoolExpr(x.text(str))
		}
	case *flow.CopyTextFromStep:
		s.Selector = *x.selector(&s.Selector)
	case *flow.LaunchAppStep:
		s.AppID = x.text(s.AppID)
		for k, v := range s.Arguments {
			if str, ok := v.(string); ok {
				s.Arguments[k] = x.text(str)
			}
		}
		for k, v := range s.Environment {
			s.Environment[k] = x.text(v)
		}
		s.Permissions = x.stringMap(s.Permissions)
	case *flow.SetPermissionsStep:
		s.AppID = x.text(s.AppID)
		s.Permissions = x.stringMap(s.Permissions)
	case *flow.StopAppStep:
		s.AppID = x.text(s.AppID)
	case *flow.KillAppStep:
		s.AppID = x.text(s.AppID)
	case *flow.ClearStateStep:
		s.AppID = x.text(s.AppID)
	case *flow.OpenLinkStep:
		s.Link = x.text(s.Link)
	case *flow.PressKeyStep:
		s.Key = x.text(s.Key)
	case *flow.TakeScreenshotStep:
		s.Path = x.text(s.Path)
		s.CropOn = x.selector(s.CropOn)
	case *flow.AssertScreenshotStep:
		s.Path = x.text(s.Path)
		s.CropOn = x.selector(s.CropOn)
		// A string threshold (e.g. "${VAR}") is resolved here; a numeric
		// literal was already resolved at parse time (Maestro #3444).
		if str, ok := s.ThresholdRaw.(string); ok {
			if f, ok := flow.ThresholdAsFloat(x.text(str)); ok && f != 0 {
				s.ThresholdPercentage = f
			} else {
				s.ThresholdPercentage = 95.0
			}
		}
	case *flow.AddMediaStep:
		// Expand vars and resolve each media path to an absolute local path
		// relative to the flow dir, so drivers receive host paths they can
		// push to the device / feed to simctl.
		for i, f := range s.Files {
			s.Files[i] = se.ResolvePath(x.text(f))
		}
	case *flow.RunFlowStep:
		s.File = x.text(s.File)
		s.ElseFile = x.text(s.ElseFile)
		if s.When != nil {
			x.condition(s.When)
		}
		x.envMap(s.Env)
	case *flow.RunScriptStep:
		// Only the condition: the script's env is expanded when it runs.
		if s.When != nil {
			x.condition(s.When)
		}

	// Every other step type carrying a YAML `env:` map. Without these, a
	// value like `TOKEN: "${AUTH}"` reached the step verbatim: the `${AUTH}`
	// went through as six literal characters and whatever read it got nonsense
	// rather than the token.
	case *flow.RetryStep:
		x.envMap(s.Env)
	case *flow.RunBrowserScriptStep:
		x.envMap(s.Env)
	case *flow.RunWebViewScriptStep:
		x.envMap(s.Env)
	case *flow.DefineVariablesStep:
		x.envMap(s.Env)
	case *flow.RunShellStep:
		// Only `env:`. The command itself is deliberately left alone so shell
		// syntax stays shell syntax — `${VAR}` means the same thing in both
		// languages, and expanding it here would blank the MAESTRO_* values the
		// step puts in the environment for the command to use. Flow variables
		// are already exported into that environment, so `$MY_VAR` in a command
		// resolves without any expansion happening first.
		x.envMap(s.Env)

	// Device-control / gesture steps: string value fields were missing from
	// this allowlist, so `${VAR}` reached the driver verbatim (e.g.
	// setOrientation: ${VAR} → "invalid orientation", #137).
	case *flow.SetOrientationStep:
		s.Orientation = x.text(s.Orientation)
	case *flow.SetLocationStep:
		s.Latitude = x.text(s.Latitude)
		s.Longitude = x.text(s.Longitude)
	case *flow.SetClipboardStep:
		s.Text = x.text(s.Text)
	case *flow.TravelStep:
		for i, p := range s.Points {
			s.Points[i] = x.text(p)
		}
	case *flow.SwipeStep:
		s.Direction = x.text(s.Direction)
		s.Start = x.text(s.Start)
		s.End = x.text(s.End)
		if s.Selector != nil {
			s.Selector = x.selector(s.Selector)
		}
	case *flow.ScrollStep:
		s.Direction = x.text(s.Direction)
	case *flow.OpenBrowserStep:
		s.URL = x.text(s.URL)
	}
	return x.err
}

// ExpandCondition expands variables in a condition's selector and string
// fields, in place. Used for `runFlow: when:` and `repeat: while:` — the
// latter re-expands every iteration so a loop body that mutates an
// interpolated variable (e.g. ${output.i}) is reflected in the next check.
// The error is the first ${...} that threw.
func (se *ScriptEngine) ExpandCondition(cond *flow.Condition) error {
	x := &expansion{se: se}
	x.condition(cond)
	return x.err
}

func (x *expansion) condition(cond *flow.Condition) {
	if cond == nil {
		return
	}
	if cond.Visible != nil {
		cond.Visible = x.selector(cond.Visible)
	}
	if cond.NotVisible != nil {
		cond.NotVisible = x.selector(cond.NotVisible)
	}
	// A script that is one ${...} is left for EvalCondition, which judges its
	// value as Maestro does. Expanded here, the value was then run as JS
	// itself: "abc" became a ReferenceError, and "" no condition at all.
	if cond.Script != "" && !isWholeExpression(cond.Script) {
		cond.Script = x.text(cond.Script)
	}
	if cond.Platform != "" {
		cond.Platform = x.text(cond.Platform)
	}
}

// selector expands variables in selector fields and returns a copy.
func (x *expansion) selector(sel *flow.Selector) *flow.Selector {
	if sel == nil {
		return nil
	}
	// Create a copy to avoid modifying the original
	expanded := *sel
	expanded.Text = x.text(expanded.Text)
	expanded.ID = x.text(expanded.ID)
	expanded.CSS = x.text(expanded.CSS)
	expanded.Index = x.text(expanded.Index)
	expanded.Traits = x.text(expanded.Traits)
	expanded.Point = x.text(expanded.Point)
	expanded.Start = x.text(expanded.Start)
	expanded.End = x.text(expanded.End)
	expanded.Label = x.text(expanded.Label)

	// Expand relative selectors recursively
	expanded.ChildOf = x.selector(sel.ChildOf)
	expanded.Below = x.selector(sel.Below)
	expanded.Above = x.selector(sel.Above)
	expanded.LeftOf = x.selector(sel.LeftOf)
	expanded.RightOf = x.selector(sel.RightOf)
	expanded.ContainsChild = x.selector(sel.ContainsChild)
	if len(sel.ContainsDescendants) > 0 {
		expanded.ContainsDescendants = make([]*flow.Selector, len(sel.ContainsDescendants))
		for i, child := range sel.ContainsDescendants {
			expanded.ContainsDescendants[i] = x.selector(child)
		}
	}
	return &expanded
}
