package service

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	"sis/internal/task"
)

const (
	MinWorkers           = 2
	DefaultWorkers       = 3
	DefaultQueueCapacity = 10
)

var (
	ErrQueueFull     = errors.New("task queue is full")
	ErrPoolClosed    = errors.New("worker pool is shut down")
	ErrInvalidConfig = errors.New("invalid worker pool configuration")
)

type Pool struct {
	svc     *Service
	queue   chan string
	workers int

	mu     sync.Mutex
	closed bool

	wg     sync.WaitGroup
	active atomic.Int64
}

func NewPool(svc *Service, workers, capacity int) (*Pool, error) {
	if svc == nil {
		return nil, fmt.Errorf("%w: service is nil", ErrInvalidConfig)
	}
	if workers < MinWorkers {
		return nil, fmt.Errorf("%w: need at least %d workers, got %d", ErrInvalidConfig, MinWorkers, workers)
	}
	if capacity < 1 {
		return nil, fmt.Errorf("%w: queue capacity must be positive, got %d", ErrInvalidConfig, capacity)
	}

	p := &Pool{
		svc:     svc,
		queue:   make(chan string, capacity),
		workers: workers,
	}
	p.wg.Add(workers)
	p.active.Add(int64(workers))
	for range workers {
		go p.work()
	}
	return p, nil
}

func (p *Pool) work() {
	defer p.wg.Done()
	defer p.active.Add(-1)

	for id := range p.queue {
		_, _ = p.svc.Process(id)
	}
}

func (p *Pool) Submit(id string) (task.Task, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.closed {
		return task.Task{}, fmt.Errorf("submit task %q: %w", id, ErrPoolClosed)
	}

	t, err := p.svc.store.Mutate(id, (*task.Task).Enqueue)
	if err != nil {
		return t, fmt.Errorf("submit task %q: %w", id, err)
	}

	select {
	case p.queue <- id:
		return t, nil
	default:
	}

	reverted, err := p.svc.store.Mutate(id, (*task.Task).Unqueue)
	if err != nil {
		return reverted, fmt.Errorf("submit task %q: %w: %w", id, ErrQueueFull, err)
	}
	return reverted, fmt.Errorf("submit task %q: %w", id, ErrQueueFull)
}

func (p *Pool) Shutdown() {
	p.mu.Lock()
	if !p.closed {
		p.closed = true
		close(p.queue)
	}
	p.mu.Unlock()

	p.wg.Wait()
}

func (p *Pool) Workers() int { return p.workers }

func (p *Pool) Capacity() int { return cap(p.queue) }

func (p *Pool) QueueLen() int { return len(p.queue) }

func (p *Pool) ActiveWorkers() int { return int(p.active.Load()) }
