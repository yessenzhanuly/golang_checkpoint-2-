package service_test

import (
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"sis/internal/password"
	"sis/internal/service"
	"sis/internal/store"
	"sis/internal/task"
)

const guard = 10 * time.Second

type probe struct {
	release chan struct{}
	started chan struct{}
	once    sync.Once
	running atomic.Int32
	peak    atomic.Int32
	calls   atomic.Int32
}

func (p *probe) Process(in task.Input) (task.Result, error) {
	p.calls.Add(1)
	cur := p.running.Add(1)
	for {
		old := p.peak.Load()
		if cur <= old || p.peak.CompareAndSwap(old, cur) {
			break
		}
	}
	p.started <- struct{}{}
	<-p.release
	p.running.Add(-1)
	return task.Result{Score: len(in.Password)}, nil
}

func (p *probe) open() {
	p.once.Do(func() { close(p.release) })
}

func (p *probe) waitStarted(t *testing.T, n int) {
	t.Helper()
	for range n {
		select {
		case <-p.started:
		case <-time.After(guard):
			t.Fatalf("timed out waiting for %d task(s) to start", n)
		}
	}
}

func setupProbe(t *testing.T, workers, capacity int) (*service.Service, *service.Pool, *probe) {
	t.Helper()
	pr := &probe{release: make(chan struct{}), started: make(chan struct{}, 256)}
	svc := service.New(store.NewMemoryStore(), pr)
	pool, err := service.NewPool(svc, workers, capacity)
	if err != nil {
		t.Fatalf("NewPool() error = %v", err)
	}
	t.Cleanup(pool.Shutdown)
	t.Cleanup(pr.open)
	return svc, pool, pr
}

func setupPool(t *testing.T, proc service.Processor, workers, capacity int) (*service.Service, *service.Pool) {
	t.Helper()
	svc := service.New(store.NewMemoryStore(), proc)
	pool, err := service.NewPool(svc, workers, capacity)
	if err != nil {
		t.Fatalf("NewPool() error = %v", err)
	}
	t.Cleanup(pool.Shutdown)
	return svc, pool
}

func mustSubmit(t *testing.T, pool *service.Pool, id string) task.Task {
	t.Helper()
	tk, err := pool.Submit(id)
	if err != nil {
		t.Fatalf("Submit(%q) error = %v", id, err)
	}
	return tk
}

func mustGet(t *testing.T, svc *service.Service, id string) task.Task {
	t.Helper()
	tk, err := svc.Get(id)
	if err != nil {
		t.Fatalf("Get(%q) error = %v", id, err)
	}
	return tk
}

func TestPoolStartsWorkers(t *testing.T) {
	pool, err := service.NewPool(newService(), 3, 5)
	if err != nil {
		t.Fatalf("NewPool() error = %v", err)
	}
	defer pool.Shutdown()

	if pool.Workers() != 3 {
		t.Errorf("Workers() = %d, want 3", pool.Workers())
	}
	if pool.Capacity() != 5 {
		t.Errorf("Capacity() = %d, want 5", pool.Capacity())
	}
	if pool.ActiveWorkers() != 3 {
		t.Errorf("ActiveWorkers() = %d, want 3", pool.ActiveWorkers())
	}
	if pool.QueueLen() != 0 {
		t.Errorf("QueueLen() = %d, want 0", pool.QueueLen())
	}
}

func TestNewPoolInvalidConfig(t *testing.T) {
	tests := []struct {
		name     string
		svc      *service.Service
		workers  int
		capacity int
	}{
		{"nil service", nil, 2, 1},
		{"zero workers", newService(), 0, 1},
		{"one worker", newService(), 1, 1},
		{"negative workers", newService(), -3, 1},
		{"zero capacity", newService(), 2, 0},
		{"negative capacity", newService(), 2, -1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pool, err := service.NewPool(tt.svc, tt.workers, tt.capacity)
			if !errors.Is(err, service.ErrInvalidConfig) {
				t.Fatalf("error = %v, want ErrInvalidConfig", err)
			}
			if pool != nil {
				t.Error("a pool was returned for an invalid configuration")
			}
		})
	}
}

func TestSubmitDoesNotWaitForProcessing(t *testing.T) {
	svc, pool, pr := setupProbe(t, 2, 4)
	id := mustCreate(t, svc, "secret").ID

	queued := mustSubmit(t, pool, id)
	if queued.Status != task.StatusQueued {
		t.Errorf("Status returned by Submit = %s, want Queued", queued.Status)
	}

	pr.waitStarted(t, 1)
	running := mustGet(t, svc, id)
	if running.Status != task.StatusProcessing || running.Result != nil {
		t.Errorf("task while the processor runs = %+v, want Processing without result", running)
	}

	pr.open()
	pool.Shutdown()

	done := mustGet(t, svc, id)
	if done.Status != task.StatusCompleted || done.Result == nil || done.Result.Score != len("secret") {
		t.Errorf("task after shutdown = %+v, want Completed with score %d", done, len("secret"))
	}
}

func TestPoolProcessesManyTasksWithCorrectResults(t *testing.T) {
	const count = 24

	analyzer := password.NewDefaultAnalyzer()
	svc, pool := setupPool(t, analyzer, 3, count)

	passwords := make(map[string]string, count)
	for i := range count {
		pw := strings.Repeat("a", i+1) + "B1!"
		id := mustCreate(t, svc, pw).ID
		passwords[id] = pw
		mustSubmit(t, pool, id)
	}
	pool.Shutdown()

	for id, pw := range passwords {
		want, err := analyzer.Process(task.Input{Password: pw})
		if err != nil {
			t.Fatalf("analyzer error = %v", err)
		}
		got := mustGet(t, svc, id)
		if got.Status != task.StatusCompleted {
			t.Errorf("%s: Status = %s, want Completed", id, got.Status)
			continue
		}
		if got.Input.Password != pw {
			t.Errorf("%s: input was mixed up", id)
		}
		if got.Result == nil {
			t.Errorf("%s: no result", id)
			continue
		}
		if got.Result.Score != want.Score || got.Result.Level != want.Level ||
			!slices.Equal(got.Result.Violations, want.Violations) {
			t.Errorf("%s: result = %+v, want %+v", id, *got.Result, want)
		}
	}
}

func TestTwoTasksAreProcessedConcurrently(t *testing.T) {
	svc, pool, pr := setupProbe(t, 2, 2)
	first := mustCreate(t, svc, "first").ID
	second := mustCreate(t, svc, "second-one").ID

	mustSubmit(t, pool, first)
	mustSubmit(t, pool, second)

	pr.waitStarted(t, 2)
	if got := pr.running.Load(); got != 2 {
		t.Errorf("tasks running at the same time = %d, want 2", got)
	}
	for _, id := range []string{first, second} {
		if got := mustGet(t, svc, id); got.Status != task.StatusProcessing {
			t.Errorf("%s: Status = %s, want Processing", id, got.Status)
		}
	}

	pr.open()
	pool.Shutdown()

	if got := pr.peak.Load(); got != 2 {
		t.Errorf("peak concurrency = %d, want 2", got)
	}
	if got := mustGet(t, svc, first); got.Status != task.StatusCompleted || got.Result.Score != len("first") {
		t.Errorf("first task = %+v", got)
	}
	if got := mustGet(t, svc, second); got.Status != task.StatusCompleted || got.Result.Score != len("second-one") {
		t.Errorf("second task = %+v", got)
	}
}

func TestConcurrencyNeverExceedsWorkerCount(t *testing.T) {
	const (
		workers = 3
		count   = 12
	)

	svc, pool, pr := setupProbe(t, workers, count)
	ids := make([]string, count)
	for i := range count {
		ids[i] = mustCreate(t, svc, strings.Repeat("x", i+1)).ID
		mustSubmit(t, pool, ids[i])
	}

	pr.waitStarted(t, workers)
	pr.open()
	pool.Shutdown()

	if got := pr.peak.Load(); got != workers {
		t.Errorf("peak concurrency = %d, want %d", got, workers)
	}
	if got := pr.calls.Load(); got != count {
		t.Errorf("processor ran %d times, want %d", got, count)
	}
	for i, id := range ids {
		got := mustGet(t, svc, id)
		if got.Status != task.StatusCompleted || got.Result == nil || got.Result.Score != i+1 {
			t.Errorf("%s = %+v, want Completed with score %d", id, got, i+1)
		}
	}
}

func TestSubmitUnknownTask(t *testing.T) {
	_, pool := setupPool(t, password.NewDefaultAnalyzer(), 2, 2)

	_, err := pool.Submit("task-999")
	if !errors.Is(err, task.ErrNotFound) {
		t.Fatalf("error = %v, want ErrNotFound", err)
	}
	if pool.QueueLen() != 0 {
		t.Errorf("QueueLen() = %d, want 0", pool.QueueLen())
	}
}

func TestSubmitTerminalTasksIsRejected(t *testing.T) {
	failing := processorFunc(func(in task.Input) (task.Result, error) {
		if in.Password == "bad" {
			return task.Result{}, errors.New("boom")
		}
		return task.Result{Score: 1}, nil
	})
	svc, pool := setupPool(t, failing, 2, 4)

	completed := mustCreate(t, svc, "good").ID
	mustProcess(t, svc, completed)
	failed := mustCreate(t, svc, "bad").ID
	if _, err := svc.Process(failed); err == nil {
		t.Fatal("Process() of the failing task returned no error")
	}

	tests := []struct {
		name string
		id   string
		from task.Status
	}{
		{"completed task", completed, task.StatusCompleted},
		{"failed task", failed, task.StatusFailed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := mustGet(t, svc, tt.id)

			_, err := pool.Submit(tt.id)
			if !errors.Is(err, task.ErrInvalidTransition) {
				t.Fatalf("error = %v, want ErrInvalidTransition", err)
			}
			var te *task.TransitionError
			if !errors.As(err, &te) || te.From != tt.from || te.To != task.StatusQueued {
				t.Errorf("TransitionError = %+v, want %s -> Queued", te, tt.from)
			}

			after := mustGet(t, svc, tt.id)
			if after.Status != before.Status || after.FailReason != before.FailReason ||
				(after.Result == nil) != (before.Result == nil) {
				t.Errorf("rejected submit changed the task: before %+v, after %+v", before, after)
			}
		})
	}
	if pool.QueueLen() != 0 {
		t.Errorf("QueueLen() = %d, want 0", pool.QueueLen())
	}
}

func TestDuplicateSubmitIsRejected(t *testing.T) {
	svc, pool, pr := setupProbe(t, 2, 4)
	a := mustCreate(t, svc, "aaa").ID
	b := mustCreate(t, svc, "bbbb").ID
	c := mustCreate(t, svc, "ccccc").ID

	mustSubmit(t, pool, a)
	mustSubmit(t, pool, b)
	pr.waitStarted(t, 2)
	mustSubmit(t, pool, c)

	if got := mustGet(t, svc, c); got.Status != task.StatusQueued {
		t.Fatalf("task waiting behind busy workers: Status = %s, want Queued", got.Status)
	}

	tests := []struct {
		name string
		id   string
		from task.Status
	}{
		{"already processing", a, task.StatusProcessing},
		{"already queued", c, task.StatusQueued},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := pool.Submit(tt.id)
			var te *task.TransitionError
			if !errors.Is(err, task.ErrInvalidTransition) || !errors.As(err, &te) ||
				te.From != tt.from || te.To != task.StatusQueued {
				t.Fatalf("error = %v, want invalid transition %s -> Queued", err, tt.from)
			}
			if got := mustGet(t, svc, tt.id); got.Status != tt.from {
				t.Errorf("rejected submit changed the status to %s", got.Status)
			}
		})
	}
	if pool.QueueLen() != 1 {
		t.Errorf("QueueLen() = %d, want 1: duplicates must not enter the queue", pool.QueueLen())
	}

	pr.open()
	pool.Shutdown()

	if got := pr.calls.Load(); got != 3 {
		t.Errorf("processor ran %d times, want 3 (each task once)", got)
	}
	for _, id := range []string{a, b, c} {
		if got := mustGet(t, svc, id); got.Status != task.StatusCompleted {
			t.Errorf("%s: Status = %s, want Completed", id, got.Status)
		}
	}
}

func TestSubmitToFullQueueIsRejected(t *testing.T) {
	svc, pool, pr := setupProbe(t, 2, 2)

	ids := make([]string, 5)
	for i := range ids {
		ids[i] = mustCreate(t, svc, strings.Repeat("p", i+1)).ID
	}

	mustSubmit(t, pool, ids[0])
	mustSubmit(t, pool, ids[1])
	pr.waitStarted(t, 2)
	mustSubmit(t, pool, ids[2])
	mustSubmit(t, pool, ids[3])

	if pool.QueueLen() != pool.Capacity() {
		t.Fatalf("QueueLen() = %d, want a full queue of %d", pool.QueueLen(), pool.Capacity())
	}

	rejected, err := pool.Submit(ids[4])
	if !errors.Is(err, service.ErrQueueFull) {
		t.Fatalf("error = %v, want ErrQueueFull", err)
	}
	if rejected.Status != task.StatusPending {
		t.Errorf("Status returned for the rejected task = %s, want Pending", rejected.Status)
	}
	if got := mustGet(t, svc, ids[4]); got.Status != task.StatusPending || got.Result != nil {
		t.Errorf("rejected task = %+v, want Pending without result", got)
	}
	if pool.QueueLen() != pool.Capacity() {
		t.Errorf("QueueLen() = %d after a rejected submit, want %d", pool.QueueLen(), pool.Capacity())
	}
	if pool.ActiveWorkers() != 2 {
		t.Errorf("ActiveWorkers() = %d, want 2", pool.ActiveWorkers())
	}

	pr.open()
	pool.Shutdown()

	for _, id := range ids[:4] {
		if got := mustGet(t, svc, id); got.Status != task.StatusCompleted {
			t.Errorf("%s: Status = %s, want Completed", id, got.Status)
		}
	}
	if got := mustGet(t, svc, ids[4]); got.Status != task.StatusPending {
		t.Errorf("rejected task changed to %s", got.Status)
	}
	if got := pr.calls.Load(); got != 4 {
		t.Errorf("processor ran %d times, want 4", got)
	}
}

func TestRejectedTaskCanBeSubmittedLater(t *testing.T) {
	svc, pool, pr := setupProbe(t, 2, 1)
	ids := make([]string, 4)
	for i := range ids {
		ids[i] = mustCreate(t, svc, strings.Repeat("q", i+1)).ID
	}

	mustSubmit(t, pool, ids[0])
	pr.waitStarted(t, 1)
	mustSubmit(t, pool, ids[1])
	pr.waitStarted(t, 1)
	mustSubmit(t, pool, ids[2])
	if _, err := pool.Submit(ids[3]); !errors.Is(err, service.ErrQueueFull) {
		t.Fatalf("error = %v, want ErrQueueFull", err)
	}

	pr.open()
	deadline := time.After(guard)
	for {
		_, err := pool.Submit(ids[3])
		if err == nil {
			break
		}
		if !errors.Is(err, service.ErrQueueFull) {
			t.Fatalf("Submit() error = %v", err)
		}
		select {
		case <-deadline:
			t.Fatal("the queue never freed up")
		default:
		}
	}
	pool.Shutdown()

	for i, id := range ids {
		got := mustGet(t, svc, id)
		if got.Status != task.StatusCompleted || got.Result == nil || got.Result.Score != i+1 {
			t.Errorf("%s = %+v, want Completed with score %d", id, got, i+1)
		}
	}
}

func TestProcessorFailureInPool(t *testing.T) {
	proc := processorFunc(func(in task.Input) (task.Result, error) {
		if in.Password == "bad" {
			return task.Result{}, errors.New("boom")
		}
		return task.Result{Score: 42}, nil
	})
	svc, pool := setupPool(t, proc, 2, 4)

	bad := mustCreate(t, svc, "bad").ID
	good := mustCreate(t, svc, "good").ID
	mustSubmit(t, pool, bad)
	mustSubmit(t, pool, good)
	pool.Shutdown()

	if got := mustGet(t, svc, bad); got.Status != task.StatusFailed || got.FailReason != "boom" || got.Result != nil {
		t.Errorf("bad task = %+v, want Failed / boom / no result", got)
	}
	if got := mustGet(t, svc, good); got.Status != task.StatusCompleted || got.Result == nil || got.Result.Score != 42 {
		t.Errorf("good task = %+v, want Completed with score 42", got)
	}
}

func TestConcurrentAccessWhileProcessing(t *testing.T) {
	const (
		submitters = 4
		perRoutine = 15
		total      = submitters * perRoutine
	)

	analyzer := password.NewDefaultAnalyzer()
	svc, pool := setupPool(t, analyzer, 4, total)

	ids := make([]string, total)
	for i := range total {
		ids[i] = mustCreate(t, svc, strings.Repeat("z", i%9+1)+"Q7?").ID
	}

	stop := make(chan struct{})
	var readers sync.WaitGroup
	for range 3 {
		readers.Add(1)
		go func() {
			defer readers.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				for _, tk := range svc.List() {
					if (tk.Status == task.StatusCompleted) != (tk.Result != nil) {
						t.Errorf("%s: inconsistent snapshot %+v", tk.ID, tk)
						return
					}
					if _, err := svc.Get(tk.ID); err != nil {
						t.Errorf("Get(%q) error = %v", tk.ID, err)
						return
					}
				}
			}
		}()
	}

	var submit sync.WaitGroup
	for s := range submitters {
		submit.Add(1)
		go func() {
			defer submit.Done()
			for _, id := range ids[s*perRoutine : (s+1)*perRoutine] {
				if _, err := pool.Submit(id); err != nil {
					t.Errorf("Submit(%q) error = %v", id, err)
				}
			}
		}()
	}
	submit.Wait()
	pool.Shutdown()
	close(stop)
	readers.Wait()

	for i, id := range ids {
		want, _ := analyzer.Process(task.Input{Password: strings.Repeat("z", i%9+1) + "Q7?"})
		got := mustGet(t, svc, id)
		if got.Status != task.StatusCompleted || got.Result == nil || got.Result.Score != want.Score {
			t.Errorf("%s = %+v, want Completed with score %d", id, got, want.Score)
		}
	}
}

func TestShutdownFinishesAcceptedTasks(t *testing.T) {
	const count = 6

	svc, pool, pr := setupProbe(t, 2, count)
	ids := make([]string, count)
	for i := range count {
		ids[i] = mustCreate(t, svc, strings.Repeat("s", i+1)).ID
		mustSubmit(t, pool, ids[i])
	}
	pr.waitStarted(t, 2)

	done := make(chan struct{})
	go func() {
		pool.Shutdown()
		close(done)
	}()
	pr.open()

	select {
	case <-done:
	case <-time.After(guard):
		t.Fatal("Shutdown() did not return")
	}

	if got := pr.running.Load(); got != 0 {
		t.Errorf("%d tasks are still running after Shutdown()", got)
	}
	if got := pr.calls.Load(); got != count {
		t.Errorf("processor ran %d times, want %d", got, count)
	}
	if pool.ActiveWorkers() != 0 {
		t.Errorf("ActiveWorkers() = %d after Shutdown(), want 0", pool.ActiveWorkers())
	}
	for i, id := range ids {
		got := mustGet(t, svc, id)
		if got.Status != task.StatusCompleted || got.Result == nil || got.Result.Score != i+1 {
			t.Errorf("%s = %+v, want Completed with score %d: an accepted task was lost", id, got, i+1)
		}
	}
}

func TestWorkersStopAfterShutdown(t *testing.T) {
	pool, err := service.NewPool(newService(), 4, 4)
	if err != nil {
		t.Fatalf("NewPool() error = %v", err)
	}
	if pool.ActiveWorkers() != 4 {
		t.Fatalf("ActiveWorkers() = %d, want 4", pool.ActiveWorkers())
	}

	pool.Shutdown()

	if pool.ActiveWorkers() != 0 {
		t.Errorf("ActiveWorkers() = %d after Shutdown(), want 0", pool.ActiveWorkers())
	}
}

func TestSubmitAfterShutdownIsRejected(t *testing.T) {
	svc, pool := setupPool(t, password.NewDefaultAnalyzer(), 2, 2)
	id := mustCreate(t, svc, "secret").ID

	pool.Shutdown()

	_, err := pool.Submit(id)
	if !errors.Is(err, service.ErrPoolClosed) {
		t.Fatalf("error = %v, want ErrPoolClosed", err)
	}
	if got := mustGet(t, svc, id); got.Status != task.StatusPending || got.Result != nil {
		t.Errorf("task after a rejected submit = %+v, want untouched Pending", got)
	}
}

func TestShutdownTwiceIsSafe(t *testing.T) {
	_, pool := setupPool(t, password.NewDefaultAnalyzer(), 2, 2)

	pool.Shutdown()
	pool.Shutdown()

	if pool.ActiveWorkers() != 0 {
		t.Errorf("ActiveWorkers() = %d, want 0", pool.ActiveWorkers())
	}
}

func TestConcurrentSubmitAndShutdown(t *testing.T) {
	const (
		submitters = 10
		perRoutine = 5
		total      = submitters * perRoutine
	)

	svc, pool := setupPool(t, password.NewDefaultAnalyzer(), 2, 4)
	ids := make([]string, total)
	for i := range total {
		ids[i] = mustCreate(t, svc, strings.Repeat("c", i%7+1)+"D9!").ID
	}

	var mu sync.Mutex
	accepted := make(map[string]bool)
	start := make(chan struct{})
	var wg sync.WaitGroup

	for s := range submitters {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for _, id := range ids[s*perRoutine : (s+1)*perRoutine] {
				_, err := pool.Submit(id)
				switch {
				case err == nil:
					mu.Lock()
					accepted[id] = true
					mu.Unlock()
				case errors.Is(err, service.ErrQueueFull), errors.Is(err, service.ErrPoolClosed):
				default:
					t.Errorf("Submit(%q) unexpected error = %v", id, err)
				}
			}
		}()
	}
	for range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			pool.Shutdown()
		}()
	}

	close(start)
	wg.Wait()
	pool.Shutdown()

	if pool.ActiveWorkers() != 0 {
		t.Errorf("ActiveWorkers() = %d, want 0", pool.ActiveWorkers())
	}
	for _, id := range ids {
		got := mustGet(t, svc, id)
		if accepted[id] {
			if got.Status != task.StatusCompleted || got.Result == nil {
				t.Errorf("%s was accepted but ended as %+v: a task was lost", id, got)
			}
			continue
		}
		if got.Status != task.StatusPending || got.Result != nil {
			t.Errorf("%s was rejected but is %+v, want untouched Pending", id, got)
		}
	}
}
