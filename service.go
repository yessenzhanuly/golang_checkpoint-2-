package service

import (
	"fmt"
	"sync"

	"sis/internal/task"
)

type Store interface {
	Add(t task.Task) error
	Get(id string) (task.Task, error)
	Update(t task.Task) error
	Mutate(id string, fn func(*task.Task) error) (task.Task, error)
	List() []task.Task
}

type Processor interface {
	Process(in task.Input) (task.Result, error)
}

type Service struct {
	mu        sync.Mutex
	store     Store
	processor Processor
	nextID    int
}

func New(s Store, p Processor) *Service {
	return &Service{store: s, processor: p}
}

func (s *Service) Create(in task.Input) (task.Task, error) {
	if err := in.Validate(); err != nil {
		return task.Task{}, fmt.Errorf("create task: %w", err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.nextID++
	t := task.New(fmt.Sprintf("task-%d", s.nextID), in)
	if err := s.store.Add(t); err != nil {
		return task.Task{}, fmt.Errorf("create task: %w", err)
	}
	return t, nil
}

func (s *Service) Get(id string) (task.Task, error) {
	t, err := s.store.Get(id)
	if err != nil {
		return task.Task{}, fmt.Errorf("get task: %w", err)
	}
	return t, nil
}

func (s *Service) List() []task.Task {
	return s.store.List()
}

func (s *Service) Process(id string) (task.Task, error) {
	wrap := func(err error) error { return fmt.Errorf("process task %q: %w", id, err) }

	t, err := s.store.Mutate(id, (*task.Task).Start)
	if err != nil {
		return t, wrap(err)
	}

	result, procErr := s.processor.Process(t.Input)
	if procErr != nil {
		failed, err := s.store.Mutate(id, func(t *task.Task) error {
			return t.Fail(procErr.Error())
		})
		if err != nil {
			return failed, wrap(err)
		}
		return failed, wrap(procErr)
	}

	done, err := s.store.Mutate(id, func(t *task.Task) error {
		return t.Complete(result)
	})
	if err != nil {
		return done, wrap(err)
	}
	return done, nil
}
