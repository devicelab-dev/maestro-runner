package executor

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/devicelab-dev/maestro-runner/pkg/core"
	"github.com/devicelab-dev/maestro-runner/pkg/flow"
	"github.com/devicelab-dev/maestro-runner/pkg/report"
)

// DeviceWorker represents a single device worker that pulls from the queue.
type DeviceWorker struct {
	ID        int
	DeviceID  string
	SessionID string // Appium session ID (empty for non-Appium drivers)
	Driver    core.Driver
	Cleanup   func()

	// OnFlowStart fires once per flow when this worker picks it up. Used by the
	// CLI to invoke worker-scoped cloud-provider hooks (e.g. Sauce Labs
	// per-flow context updates) with this worker's captured provider/meta.
	OnFlowStart func(flowIdx, totalFlows int, name, file string)

	// OnFlowEnd fires once per flow when this worker finishes it. Used by the
	// CLI to invoke worker-scoped cloud-provider hooks with this worker's
	// captured provider/meta.
	OnFlowEnd func(name string, passed bool, durationMs int64, errMsg string)
}

// workItem represents a flow and its index in the original flow list.
type workItem struct {
	flow  flow.Flow
	index int
}

// ParallelRunner coordinates parallel test execution across multiple devices.
type ParallelRunner struct {
	workers     []DeviceWorker
	config      RunnerConfig
	outputMutex sync.Mutex
}

// Terminal color codes for parallel output
const (
	colorReset = "\033[0m"
	colorGreen = "\033[32m"
	colorRed   = "\033[31m"
	colorGray  = "\033[90m"
	colorCyan  = "\033[36m"
)

func color(c string) string {
	return c
}

// formatDeviceLabel creates a short device label for event logs
func formatDeviceLabel(device *report.Device) string {
	if device == nil {
		return "Unknown"
	}
	label := device.Name
	if device.SessionID != "" {
		label += " (session: " + device.SessionID + ")"
	}
	return label
}

// formatDuration formats milliseconds as human-readable duration
func formatDuration(ms int64) string {
	if ms < 1000 {
		return fmt.Sprintf("%dms", ms)
	}
	seconds := float64(ms) / 1000.0
	if seconds < 60 {
		return fmt.Sprintf("%.1fs", seconds)
	}
	minutes := int(seconds / 60)
	secs := int(seconds) % 60
	return fmt.Sprintf("%dm%ds", minutes, secs)
}

// NewParallelRunner creates a parallel runner with multiple device workers.
func NewParallelRunner(workers []DeviceWorker, config RunnerConfig) *ParallelRunner {
	// Several devices share one terminal: a pause on one would hold the
	// others' prompts and input, so parallel runs never pause.
	config.Pauser = nil
	return &ParallelRunner{
		workers: workers,
		config:  config,
	}
}

// Run executes flows in parallel using a work queue pattern.
// All workers pull from the same queue until all flows are complete.
func (pr *ParallelRunner) Run(ctx context.Context, flows []flow.Flow) (*RunResult, error) {
	if len(pr.workers) == 0 {
		return nil, fmt.Errorf("no workers available")
	}
	// Split suite files (suite: true) as the sequential runner does
	flows = expandSuites(flows)

	// Read the previous run's timings before the skeleton below overwrites
	// the report this reads.
	priorDurations := priorFlowDurations(pr.config.OutputDir)

	// Build shared report skeleton
	builderCfg := report.BuilderConfig{
		OutputDir:     pr.config.OutputDir,
		Device:        pr.config.Device,
		App:           pr.config.App,
		CI:            pr.config.CI,
		RunnerVersion: pr.config.RunnerVersion,
		DriverName:    pr.config.DriverName,
	}

	index, flowDetails, err := report.BuildSkeleton(flows, builderCfg)
	if err != nil {
		return nil, err
	}

	// Write initial skeleton to disk
	if err := report.WriteSkeleton(pr.config.OutputDir, index, flowDetails); err != nil {
		return nil, err
	}

	// Create index writer for coordinated updates
	indexWriter := report.NewIndexWriter(pr.config.OutputDir, index)
	defer indexWriter.Close()

	// Mark run as started and track wall clock time
	indexWriter.Start()
	startTime := time.Now()

	retries := newFlowRetries(pr.config, flowDetails)

	// Results collection
	results := make([]FlowResult, len(flows))
	var resultsMu sync.Mutex

	totalFlows := len(flows)

	// executionOrder: a stopped sequence skips its flows in the first round
	// only, so a retry round still reruns the flow that failed.
	gate := newSequenceGate()
	firstRound := true

	// runRound runs the given flows across the workers and waits for them.
	runRound := func(order []int) {
		workQueue := make(chan workItem, len(order))
		for _, i := range order {
			workQueue <- workItem{flow: flows[i], index: i}
		}
		close(workQueue)
		var wg sync.WaitGroup

		// Start workers
		for i := range pr.workers {
			wg.Add(1)
			worker := pr.workers[i]

			go func(w DeviceWorker) {
				defer wg.Done()

				// Capture device info for this worker
				platformInfo := w.Driver.GetPlatformInfo()
				deviceInfo := &report.Device{
					ID:          platformInfo.DeviceID,
					Name:        platformInfo.DeviceName,
					Platform:    platformInfo.Platform,
					OSVersion:   platformInfo.OSVersion,
					SessionID:   w.SessionID,
					IsSimulator: platformInfo.IsSimulator,
				}

				// Create device-specific config with device info set
				workerConfig := pr.config
				workerConfig.DeviceInfo = deviceInfo

				// Create device-specific callbacks that include device info in output
				deviceLabel := formatDeviceLabel(deviceInfo)

				// Store flow info for OnFlowEnd callback
				var currentFlowIdx int
				var currentTotalFlows int
				var currentFlowFile string

				workerConfig.OnFlowStart = func(flowIdx, totalFlows int, name, file string) {
					// Store for OnFlowEnd
					currentFlowIdx = flowIdx
					currentTotalFlows = totalFlows
					currentFlowFile = file

					pr.outputMutex.Lock()
					fmt.Printf("[%d/%d] %s (%s) - %s⚡ Started%s on %s\n",
						flowIdx+1, totalFlows, name, file, color(colorCyan), color(colorReset), deviceLabel)
					pr.outputMutex.Unlock()

					if w.OnFlowStart != nil {
						w.OnFlowStart(flowIdx, totalFlows, name, file)
					}
				}

				workerConfig.OnFlowEnd = func(name string, passed bool, durationMs int64, errMsg string) {
					pr.outputMutex.Lock()
					status := "✓ Passed"
					statusColor := color(colorGreen)
					if !passed {
						status = "✗ Failed"
						statusColor = color(colorRed)
					}

					fmt.Printf("[%d/%d] %s (%s) - %s%s%s on %s (%s)\n",
						currentFlowIdx+1, currentTotalFlows, name, currentFlowFile,
						statusColor, status, color(colorReset), deviceLabel, formatDuration(durationMs))

					if !passed && errMsg != "" {
						fmt.Printf("  Error: %s\n", errMsg)
					}
					pr.outputMutex.Unlock()

					if w.OnFlowEnd != nil {
						w.OnFlowEnd(name, passed, durationMs, errMsg)
					}
				}

				// Suppress detailed command output during parallel execution
				workerConfig.OnStepComplete = func(idx int, desc string, passed bool, durationMs int64, errMsg string) {}
				workerConfig.OnNestedStep = func(depth int, desc string, passed bool, durationMs int64, errMsg string) {}
				workerConfig.OnNestedFlowStart = func(depth int, desc string) {}

				// Create runner for this worker with device-specific config
				runner := &Runner{
					config: workerConfig,
					driver: w.Driver,
				}

				// Process flows from queue
				for item := range workQueue {
					if firstRound {
						if skipped, ok := gate.skip(&item.flow, &flowDetails[item.index], indexWriter); ok {
							resultsMu.Lock()
							results[item.index] = skipped
							resultsMu.Unlock()
							continue
						}
					}

					// Update flow detail with actual device
					flowDetails[item.index].Device = deviceInfo

					// Execute flow
					result := runner.executeFlow(ctx, item.flow, &flowDetails[item.index], indexWriter, item.index, totalFlows)
					gate.record(&item.flow, result)
					// Tag with the worker that produced it so cloud reporting can
					// filter to only the flows this worker ran.
					result.SessionID = w.SessionID

					// Store result
					resultsMu.Lock()
					results[item.index] = result
					resultsMu.Unlock()
				}
			}(worker)
		}

		// Wait for all workers to complete
		wg.Wait()
	}

	// Longest known flow first so the slowest work is not picked up last
	// (see longestFirst).
	// executionOrder's flows go out first, in their listed order. Across
	// several devices that is the order they start in, not a strict one.
	runRound(sequenceFirst(flows, longestFirst(flows, priorDurations)))
	firstRound = false
	if retries != nil {
		retries.run(ctx, results, indexWriter, runRound)
	}

	// Cleanup all workers after tests complete
	// This ensures cleanup happens synchronously after all work is done
	for i := range pr.workers {
		pr.workers[i].Cleanup()
	}
	// Give cleanup a moment to complete (socket/port release)
	time.Sleep(100 * time.Millisecond)

	// Calculate actual wall clock time
	wallClockDuration := time.Since(startTime).Milliseconds()

	// Mark run as complete
	cancelled := endRun(ctx, indexWriter)

	// Build result using the same logic as single-device runner
	result := pr.buildRunResult(results, wallClockDuration)
	if cancelled {
		failCancelledRun(result)
	}
	return result, nil
}

// buildRunResult aggregates flow results into a run result.
// For parallel execution, use wall clock duration instead of sum of flow durations.
func (pr *ParallelRunner) buildRunResult(flowResults []FlowResult, wallClockDuration int64) *RunResult {
	result := &RunResult{
		TotalFlows:  len(flowResults),
		FlowResults: flowResults,
		Duration:    wallClockDuration, // Use actual wall clock time for parallel execution
	}

	for _, fr := range flowResults {
		switch fr.Status {
		case report.StatusPassed:
			result.PassedFlows++
		case report.StatusFailed:
			result.FailedFlows++
		case report.StatusSkipped:
			result.SkippedFlows++
		}
	}

	// Determine overall status
	if result.FailedFlows > 0 {
		result.Status = report.StatusFailed
	} else if result.PassedFlows == result.TotalFlows {
		result.Status = report.StatusPassed
	} else {
		result.Status = report.StatusPassed // All passed or skipped
	}

	return result
}
