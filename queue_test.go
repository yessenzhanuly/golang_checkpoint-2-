package task_test

import (
	"errors"
	"fmt"
	"testing"

	"sis/internal/task"
)

func TestQueuedStatusTransitions(t *testing.T) {
	const (
		pending    = task.StatusPending
		queued     = task.StatusQueued
		processing = task.StatusProcessing
		completed  = task.StatusCompleted
		failed     = task.StatusFailed
	)
	tests := []struct {
		from, to task.Status
		want     bool
	}{
		{pending, queued, true},
		{queued, processing, true},
		{queued, pending, true},

		{queued, queued, false},
		{queued, completed, false},
		{queued, failed, false},
		{processing, queued, false},
		{completed, queued, false},
		{failed, queued, false},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("%s to %s", tt.from, tt.to), func(t *testing.T) {
			if got := tt.from.CanTransitionTo(tt.to); got != tt.want {
				t.Errorf("CanTransitionTo() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestQueuedIsNotTerminal(t *testing.T) {
	if task.StatusQueued.IsTerminal() {
		t.Error("Queued must not be terminal")
	}
	if got := task.StatusQueued.String(); got != "Queued" {
		t.Errorf("String() = %q, want Queued", got)
	}
}

func TestTaskQueuedLifecycle(t *testing.T) {
	tk := task.New("task-1", task.Input{Password: "secret"})

	if err := tk.Enqueue(); err != nil {
		t.Fatalf("Enqueue() error = %v", err)
	}
	if tk.Status != task.StatusQueued {
		t.Fatalf("Status after Enqueue = %s, want Queued", tk.Status)
	}
	if err := tk.Start(); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	if tk.Status != task.StatusProcessing {
		t.Fatalf("Status after Start = %s, want Processing", tk.Status)
	}
	if err := tk.Complete(task.Result{Score: 5}); err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	if tk.Status != task.StatusCompleted || tk.Result == nil || tk.Result.Score != 5 {
		t.Errorf("unexpected final task: %+v", tk)
	}
}

func TestTaskUnqueueReturnsToPending(t *testing.T) {
	tk := task.New("task-1", task.Input{Password: "secret"})
	_ = tk.Enqueue()

	if err := tk.Unqueue(); err != nil {
		t.Fatalf("Unqueue() error = %v", err)
	}
	if tk.Status != task.StatusPending {
		t.Errorf("Status = %s, want Pending", tk.Status)
	}
	if err := tk.Enqueue(); err != nil {
		t.Errorf("a task returned to Pending must be queueable again: %v", err)
	}
}

func TestTaskInvalidQueueOperations(t *testing.T) {
	tests := []struct {
		name string
		prep func(*task.Task)
		op   func(*task.Task) error
		from task.Status
		to   task.Status
	}{
		{
			name: "enqueue a queued task",
			prep: func(tk *task.Task) { _ = tk.Enqueue() },
			op:   func(tk *task.Task) error { return tk.Enqueue() },
			from: task.StatusQueued, to: task.StatusQueued,
		},
		{
			name: "enqueue a processing task",
			prep: func(tk *task.Task) { _ = tk.Start() },
			op:   func(tk *task.Task) error { return tk.Enqueue() },
			from: task.StatusProcessing, to: task.StatusQueued,
		},
		{
			name: "enqueue a completed task",
			prep: func(tk *task.Task) { _ = tk.Start(); _ = tk.Complete(task.Result{}) },
			op:   func(tk *task.Task) error { return tk.Enqueue() },
			from: task.StatusCompleted, to: task.StatusQueued,
		},
		{
			name: "enqueue a failed task",
			prep: func(tk *task.Task) { _ = tk.Start(); _ = tk.Fail("x") },
			op:   func(tk *task.Task) error { return tk.Enqueue() },
			from: task.StatusFailed, to: task.StatusQueued,
		},
		{
			name: "unqueue a pending task",
			prep: func(*task.Task) {},
			op:   func(tk *task.Task) error { return tk.Unqueue() },
			from: task.StatusPending, to: task.StatusPending,
		},
		{
			name: "unqueue a processing task",
			prep: func(tk *task.Task) { _ = tk.Enqueue(); _ = tk.Start() },
			op:   func(tk *task.Task) error { return tk.Unqueue() },
			from: task.StatusProcessing, to: task.StatusPending,
		},
		{
			name: "complete a queued task",
			prep: func(tk *task.Task) { _ = tk.Enqueue() },
			op:   func(tk *task.Task) error { return tk.Complete(task.Result{}) },
			from: task.StatusQueued, to: task.StatusCompleted,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tk := task.New("task-1", task.Input{Password: "secret"})
			tt.prep(&tk)
			before := tk.Status

			err := tt.op(&tk)
			if !errors.Is(err, task.ErrInvalidTransition) {
				t.Fatalf("error = %v, want ErrInvalidTransition", err)
			}
			var te *task.TransitionError
			if !errors.As(err, &te) || te.From != tt.from || te.To != tt.to {
				t.Errorf("TransitionError = %+v, want %s -> %s", te, tt.from, tt.to)
			}
			if tk.Status != before {
				t.Errorf("rejected operation changed the status from %s to %s", before, tk.Status)
			}
		})
	}
}
