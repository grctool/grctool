// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package scheduler

import (
	"context"
	"sync"
	"time"

	"github.com/grctool/grctool/internal/lifecycle"
	"github.com/grctool/grctool/internal/logger"
)

// TaskToolMapping maps an evidence task to the tools that collect its evidence.
type TaskToolMapping struct {
	TaskRef  string   `json:"task_ref" yaml:"task_ref"`                     // e.g., "ET-0047"
	Tools    []string `json:"tools" yaml:"tools"`                           // tool names, in order
	Schedule string   `json:"schedule,omitempty" yaml:"schedule,omitempty"` // schedule name
}

// CollectionPlan is an ordered list of tool runs for a collection cycle.
type CollectionPlan struct {
	Tasks []PlannedTask `json:"tasks" yaml:"tasks"`
}

// PlannedTask is one evidence task to collect.
type PlannedTask struct {
	TaskRef string           `json:"task_ref" yaml:"task_ref"`
	Tools   []PlannedToolRun `json:"tools" yaml:"tools"`
}

// PlannedToolRun is one tool execution within a task.
type PlannedToolRun struct {
	ToolName string                 `json:"tool_name" yaml:"tool_name"`
	Params   map[string]interface{} `json:"params,omitempty" yaml:"params,omitempty"`
	Order    int                    `json:"order" yaml:"order"`
}

// CollectionResult captures the outcome of a collection run.
type CollectionResult struct {
	TaskRef   string        `json:"task_ref" yaml:"task_ref"`
	ToolName  string        `json:"tool_name" yaml:"tool_name"`
	Success   bool          `json:"success" yaml:"success"`
	Output    string        `json:"output,omitempty" yaml:"output,omitempty"`
	Error     string        `json:"error,omitempty" yaml:"error,omitempty"`
	Duration  time.Duration `json:"duration" yaml:"duration"`
	StartedAt time.Time     `json:"started_at" yaml:"started_at"`
}

// Task statuses reported per evidence task.
const (
	TaskStatusOK      = "ok"
	TaskStatusFailed  = "failed"
	TaskStatusSkipped = "skipped"
)

// TaskStatus is the outcome of one evidence task in a collection run. Each task
// reports its own status, so one failure is visible without hiding the others.
type TaskStatus struct {
	TaskRef string `json:"task_ref"`
	Status  string `json:"status"`
	Error   string `json:"error,omitempty"`
}

// CollectionSummary summarizes a full collection run.
type CollectionSummary struct {
	// Tasks holds one status per planned task, in plan order.
	Tasks      []TaskStatus       `json:"tasks,omitempty"`
	TotalTasks int                `json:"total_tasks"`
	TotalTools int                `json:"total_tools"`
	Succeeded  int                `json:"succeeded"`
	Failed     int                `json:"failed"`
	Skipped    int                `json:"skipped"`
	Results    []CollectionResult `json:"results"`
	Duration   time.Duration      `json:"duration"`
}

// Orchestrator coordinates evidence collection across tasks and tools.
type Orchestrator struct {
	mappings []TaskToolMapping
	logger   logger.Logger
	observer TaskObserver
}

// TaskObserver is told when a task starts and when it finishes, so a caller
// can record lifecycle state. It is called from the goroutine running the
// task, so with parallel > 1 it must be safe for concurrent use. It is not
// called for a dry run, which never executes a plan.
//
// TaskStarted may return a non-empty reason to skip the task: its tools are
// not run, each is reported skipped with that reason, and TaskFinished is
// still called.
type TaskObserver interface {
	TaskStarted(taskRef string) (skipReason string)
	TaskFinished(taskRef string, status TaskStatus)
}

// SetObserver sets the observer called around each task. nil removes it.
func (o *Orchestrator) SetObserver(ob TaskObserver) { o.observer = ob }

// NewOrchestrator creates an orchestrator from task-tool mappings.
func NewOrchestrator(mappings []TaskToolMapping, log logger.Logger) *Orchestrator {
	return &Orchestrator{
		mappings: mappings,
		logger:   log,
	}
}

// BuildPlan creates a collection plan for the given task refs.
// If taskRefs is empty, plans for all mapped tasks.
func (o *Orchestrator) BuildPlan(taskRefs []string) *CollectionPlan {
	plan := &CollectionPlan{}

	if len(taskRefs) == 0 {
		// Plan all mapped tasks.
		for _, m := range o.mappings {
			plan.Tasks = append(plan.Tasks, buildPlannedTask(m))
		}
		return plan
	}

	// Build a lookup set for requested task refs.
	requested := make(map[string]struct{}, len(taskRefs))
	for _, ref := range taskRefs {
		requested[lifecycle.CanonicalTaskKey(ref)] = struct{}{}
	}

	// A task mapped under several schedules is planned once, with the first
	// mapping in configuration order.
	for _, m := range o.mappings {
		key := lifecycle.CanonicalTaskKey(m.TaskRef)
		if _, ok := requested[key]; ok {
			plan.Tasks = append(plan.Tasks, buildPlannedTask(m))
			delete(requested, key)
		}
	}

	return plan
}

// BuildPlanForSchedule plans exactly the mappings assigned to a schedule, in
// configuration order. A task mapped to several schedules is planned with the
// tools of the mapping for this schedule, and only once.
func (o *Orchestrator) BuildPlanForSchedule(scheduleName string) *CollectionPlan {
	plan := &CollectionPlan{}
	seen := map[string]bool{}
	for _, m := range o.GetMappingsForSchedule(scheduleName) {
		key := lifecycle.CanonicalTaskKey(m.TaskRef)
		if seen[key] {
			continue
		}
		seen[key] = true
		plan.Tasks = append(plan.Tasks, buildPlannedTask(m))
	}
	return plan
}

// buildPlannedTask converts a mapping into a PlannedTask.
func buildPlannedTask(m TaskToolMapping) PlannedTask {
	pt := PlannedTask{
		TaskRef: m.TaskRef,
	}
	for i, toolName := range m.Tools {
		// Each run gets its own map, so concurrent tools never share one. Task
		// tools take the reference as task_ref.
		pt.Tools = append(pt.Tools, PlannedToolRun{
			ToolName: toolName,
			Params:   map[string]interface{}{"task_ref": m.TaskRef},
			Order:    i,
		})
	}
	return pt
}

// Executor runs one tool and returns its output. It matches the pattern of
// tools.ExecuteTool (without the EvidenceSource return value) to keep the
// orchestrator decoupled from the tool registry.
type Executor func(ctx context.Context, toolName string, params map[string]interface{}) (string, error)

// Execute runs a collection plan one task at a time. See ExecuteParallel.
func (o *Orchestrator) Execute(ctx context.Context, plan *CollectionPlan, executor Executor) *CollectionSummary {
	return o.ExecuteParallel(ctx, plan, executor, 1)
}

// ExecuteParallel runs a collection plan with up to parallel tasks at once.
//
// Execution rules:
//   - Tools within a task run sequentially in order.
//   - If a tool fails, remaining tools for that task are skipped.
//   - A failed task never stops the others; each task reports its own status.
//   - Results and task statuses are returned in plan order, whatever the
//     completion order was.
//   - Context cancellation marks tasks that have not started as skipped.
//   - parallel below 1 means 1. The executor must be safe to call from
//     several goroutines when parallel is above 1.
func (o *Orchestrator) ExecuteParallel(ctx context.Context, plan *CollectionPlan, executor Executor, parallel int) *CollectionSummary {
	start := time.Now()
	summary := &CollectionSummary{}

	if plan == nil {
		summary.Duration = time.Since(start)
		return summary
	}
	if parallel < 1 {
		parallel = 1
	}

	summary.TotalTasks = len(plan.Tasks)
	for _, task := range plan.Tasks {
		summary.TotalTools += len(task.Tools)
	}

	// Each task writes only into its own summary, merged in plan order below.
	parts := make([]*CollectionSummary, len(plan.Tasks))
	var wg sync.WaitGroup
	sem := make(chan struct{}, parallel)
	for i, task := range plan.Tasks {
		parts[i] = &CollectionSummary{}
		sem <- struct{}{}
		wg.Add(1)
		go func(i int, task PlannedTask) {
			defer wg.Done()
			defer func() { <-sem }()
			o.runTask(ctx, task, executor, parts[i])
		}(i, task)
	}
	wg.Wait()

	for i, task := range plan.Tasks {
		part := parts[i]
		summary.Succeeded += part.Succeeded
		summary.Failed += part.Failed
		summary.Skipped += part.Skipped
		summary.Results = append(summary.Results, part.Results...)
		summary.Tasks = append(summary.Tasks, taskStatus(task, part))
	}

	summary.Duration = time.Since(start)
	return summary
}

// taskStatus derives one task's status from its results. A task with a failed
// tool is failed. A task whose tools were all skipped is skipped.
func taskStatus(task PlannedTask, part *CollectionSummary) TaskStatus {
	ts := TaskStatus{TaskRef: task.TaskRef, Status: TaskStatusOK}
	for _, r := range part.Results {
		if !r.Success && r.Error != "" && r.Error != skippedPriorFailure && ts.Error == "" {
			ts.Error = r.ToolName + ": " + r.Error
		}
	}
	switch {
	case part.Failed > 0:
		ts.Status = TaskStatusFailed
	case part.Skipped > 0 && part.Succeeded == 0:
		ts.Status = TaskStatusSkipped
	}
	return ts
}

const skippedPriorFailure = "skipped: prior tool failed"

// runTask runs one task, or skips its tools when the context is already done.
func (o *Orchestrator) runTask(ctx context.Context, task PlannedTask, executor Executor, summary *CollectionSummary) {
	if ctx.Err() != nil {
		o.logger.Warn("context cancelled, skipping task",
			logger.String("task_ref", task.TaskRef),
			logger.String("reason", ctx.Err().Error()),
		)
	}
	skip := ""
	if o.observer != nil {
		skip = o.observer.TaskStarted(task.TaskRef)
	}
	if skip != "" {
		for _, tool := range task.Tools {
			summary.Results = append(summary.Results, CollectionResult{
				TaskRef:   task.TaskRef,
				ToolName:  tool.ToolName,
				Error:     skip,
				StartedAt: time.Now(),
			})
			summary.Skipped++
		}
	} else {
		o.executeTask(ctx, task, executor, summary)
	}
	if o.observer != nil {
		o.observer.TaskFinished(task.TaskRef, taskStatus(task, summary))
	}
}

// executeTask runs all tools for a single task, recording results into summary.
func (o *Orchestrator) executeTask(
	ctx context.Context,
	task PlannedTask,
	executor Executor,
	summary *CollectionSummary,
) {
	taskFailed := false

	for _, tool := range task.Tools {
		// Check context before each tool run.
		if ctx.Err() != nil {
			summary.Results = append(summary.Results, CollectionResult{
				TaskRef:   task.TaskRef,
				ToolName:  tool.ToolName,
				Success:   false,
				Error:     ctx.Err().Error(),
				StartedAt: time.Now(),
			})
			summary.Skipped++
			continue
		}

		// If a previous tool in this task failed, skip remaining tools.
		if taskFailed {
			o.logger.Info("skipping tool due to prior failure in task",
				logger.String("task_ref", task.TaskRef),
				logger.String("tool", tool.ToolName),
			)
			summary.Results = append(summary.Results, CollectionResult{
				TaskRef:   task.TaskRef,
				ToolName:  tool.ToolName,
				Success:   false,
				Error:     skippedPriorFailure,
				StartedAt: time.Now(),
			})
			summary.Skipped++
			continue
		}

		toolStart := time.Now()
		o.logger.Info("executing tool",
			logger.String("task_ref", task.TaskRef),
			logger.String("tool", tool.ToolName),
		)

		output, err := executor(ctx, tool.ToolName, tool.Params)
		duration := time.Since(toolStart)

		result := CollectionResult{
			TaskRef:   task.TaskRef,
			ToolName:  tool.ToolName,
			Duration:  duration,
			StartedAt: toolStart,
		}

		if err != nil {
			result.Success = false
			result.Error = err.Error()
			taskFailed = true
			summary.Failed++
			o.logger.Error("tool execution failed",
				logger.String("task_ref", task.TaskRef),
				logger.String("tool", tool.ToolName),
				logger.String("error", err.Error()),
			)
		} else {
			result.Success = true
			result.Output = output
			summary.Succeeded++
			o.logger.Info("tool execution succeeded",
				logger.String("task_ref", task.TaskRef),
				logger.String("tool", tool.ToolName),
			)
		}

		summary.Results = append(summary.Results, result)
	}
}

// GetMappingsForSchedule returns mappings associated with a schedule name.
func (o *Orchestrator) GetMappingsForSchedule(scheduleName string) []TaskToolMapping {
	var result []TaskToolMapping
	for _, m := range o.mappings {
		if m.Schedule == scheduleName {
			result = append(result, m)
		}
	}
	return result
}

// GetMappingForTask returns the mapping for a specific task ref.
func (o *Orchestrator) GetMappingForTask(taskRef string) (*TaskToolMapping, bool) {
	for i := range o.mappings {
		if lifecycle.CanonicalTaskKey(o.mappings[i].TaskRef) == lifecycle.CanonicalTaskKey(taskRef) {
			return &o.mappings[i], true
		}
	}
	return nil, false
}
