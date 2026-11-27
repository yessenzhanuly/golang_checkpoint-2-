package task

import (
	"errors"
	"fmt"
)

var (
	ErrEmptyPassword     = errors.New("password must not be empty")
	ErrPasswordTooLong   = fmt.Errorf("password must not be longer than %d characters", MaxPasswordLength)
	ErrNotFound          = errors.New("task not found")
	ErrAlreadyExists     = errors.New("task already exists")
	ErrInvalidTransition = errors.New("invalid state transition")
)

type TransitionError struct {
	From, To Status
}

func (e *TransitionError) Error() string {
	return fmt.Sprintf("%v: %s -> %s", ErrInvalidTransition, e.From, e.To)
}

func (e *TransitionError) Unwrap() error { return ErrInvalidTransition }
