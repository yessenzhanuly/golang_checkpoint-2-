package password

import (
	"errors"
	"slices"

	"sis/internal/task"
)

const (
	maxScore        = 100
	blockedScoreCap = 20
)

var ErrNoRules = errors.New("analyzer has no scoring rules")

type Analyzer struct {
	rules []Rule
}

func NewAnalyzer(rules ...Rule) *Analyzer {
	return &Analyzer{rules: slices.Clone(rules)}
}

func NewDefaultAnalyzer() *Analyzer {
	return NewAnalyzer(DefaultRules()...)
}

func (a *Analyzer) Process(in task.Input) (task.Result, error) {
	var total, earned int
	blocked := false
	violations := make([]string, 0, len(a.rules))

	for _, r := range a.rules {
		total += r.Points()
		if r.Passes(in.Password) {
			earned += r.Points()
			continue
		}
		violations = append(violations, r.Name())
		if r.Blocking() {
			blocked = true
		}
	}
	if total <= 0 {
		return task.Result{}, ErrNoRules
	}

	score := earned * maxScore / total
	if blocked {
		score = min(score, blockedScoreCap)
	}
	return task.Result{Score: score, Level: levelFor(score), Violations: violations}, nil
}

func levelFor(score int) task.Level {
	switch {
	case score < 40:
		return task.LevelWeak
	case score < 75:
		return task.LevelMedium
	case score < 95:
		return task.LevelStrong
	default:
		return task.LevelVeryStrong
	}
}
