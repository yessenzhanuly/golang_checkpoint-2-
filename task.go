package task

import (
	"fmt"
	"slices"
	"unicode/utf8"
)

const MaxPasswordLength = 128

type Input struct {
	Password string
}

func (i Input) Validate() error {
	if i.Password == "" {
		return ErrEmptyPassword
	}
	if utf8.RuneCountInString(i.Password) > MaxPasswordLength {
		return ErrPasswordTooLong
	}
	return nil
}

func (i Input) String() string { return "[redacted]" }

func (i Input) GoString() string { return i.String() }

type Level int

const (
	LevelWeak Level = iota
	LevelMedium
	LevelStrong
	LevelVeryStrong
)

func (l Level) String() string {
	switch l {
	case LevelWeak:
		return "weak"
	case LevelMedium:
		return "medium"
	case LevelStrong:
		return "strong"
	case LevelVeryStrong:
		return "very strong"
	default:
		return fmt.Sprintf("Level(%d)", int(l))
	}
}

type Result struct {
	Score      int
	Level      Level
	Violations []string
}

type Task struct {
	ID         string
	Input      Input
	Status     Status
	Result     *Result
	FailReason string
}

func New(id string, in Input) Task {
	return Task{ID: id, Input: in, Status: StatusPending}
}

func (t *Task) Enqueue() error {
	return t.transition(StatusQueued)
}

func (t *Task) Unqueue() error {
	return t.transition(StatusPending)
}

func (t *Task) Start() error {
	return t.transition(StatusProcessing)
}

func (t *Task) Complete(r Result) error {
	if err := t.transition(StatusCompleted); err != nil {
		return err
	}
	r.Violations = slices.Clone(r.Violations)
	t.Result = &r
	return nil
}

func (t *Task) Fail(reason string) error {
	if err := t.transition(StatusFailed); err != nil {
		return err
	}
	t.FailReason = reason
	return nil
}

func (t *Task) transition(next Status) error {
	if !t.Status.CanTransitionTo(next) {
		return &TransitionError{From: t.Status, To: next}
	}
	t.Status = next
	return nil
}

func (t Task) Clone() Task {
	if t.Result != nil {
		r := *t.Result
		r.Violations = slices.Clone(r.Violations)
		t.Result = &r
	}
	return t
}

func (t Task) String() string {
	s := fmt.Sprintf("%s [%s] input=%s", t.ID, t.Status, t.Input)
	if t.Result != nil {
		s += fmt.Sprintf(" score=%d level=%s", t.Result.Score, t.Result.Level)
	}
	if t.Status == StatusFailed {
		s += fmt.Sprintf(" reason=%q", t.FailReason)
	}
	return s
}
