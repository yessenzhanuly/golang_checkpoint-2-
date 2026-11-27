package store_test

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	"sis/internal/store"
	"sis/internal/task"
)

func TestMutateAppliesChange(t *testing.T) {
	s := store.NewMemoryStore()
	_ = s.Add(newTask("task-1", "secret"))

	got, err := s.Mutate("task-1", (*task.Task).Enqueue)
	if err != nil {
		t.Fatalf("Mutate() error = %v", err)
	}
	if got.Status != task.StatusQueued {
		t.Errorf("returned Status = %s, want Queued", got.Status)
	}

	stored, _ := s.Get("task-1")
	if stored.Status != task.StatusQueued {
		t.Errorf("stored Status = %s, want Queued", stored.Status)
	}
}

func TestMutateErrorLeavesTaskUnchanged(t *testing.T) {
	s := store.NewMemoryStore()
	_ = s.Add(newTask("task-1", "secret"))
	errBoom := errors.New("boom")

	got, err := s.Mutate("task-1", func(tk *task.Task) error {
		tk.Status = task.StatusFailed
		tk.FailReason = "tampered"
		return errBoom
	})
	if !errors.Is(err, errBoom) {
		t.Fatalf("error = %v, want boom", err)
	}
	if got.Status != task.StatusPending {
		t.Errorf("returned Status = %s, want the unchanged Pending", got.Status)
	}

	stored, _ := s.Get("task-1")
	if stored.Status != task.StatusPending || stored.FailReason != "" {
		t.Errorf("failed Mutate changed the stored task: %+v", stored)
	}
}

func TestMutateInvalidTransitionIsReported(t *testing.T) {
	s := store.NewMemoryStore()
	_ = s.Add(newTask("task-1", "secret"))

	_, err := s.Mutate("task-1", (*task.Task).Unqueue)
	if !errors.Is(err, task.ErrInvalidTransition) {
		t.Fatalf("error = %v, want ErrInvalidTransition", err)
	}
}

func TestMutateNotFound(t *testing.T) {
	s := store.NewMemoryStore()
	_, err := s.Mutate("missing", (*task.Task).Start)
	if !errors.Is(err, task.ErrNotFound) {
		t.Fatalf("error = %v, want ErrNotFound", err)
	}
}

func TestMutateCannotChangeID(t *testing.T) {
	s := store.NewMemoryStore()
	_ = s.Add(newTask("task-1", "secret"))

	got, err := s.Mutate("task-1", func(tk *task.Task) error {
		tk.ID = "other"
		return nil
	})
	if err != nil {
		t.Fatalf("Mutate() error = %v", err)
	}
	if got.ID != "task-1" {
		t.Errorf("returned ID = %q, want task-1", got.ID)
	}
	if _, err := s.Get("other"); !errors.Is(err, task.ErrNotFound) {
		t.Errorf("a task appeared under a foreign ID: %v", err)
	}
	if n := len(s.List()); n != 1 {
		t.Errorf("List() has %d tasks, want 1", n)
	}
}

func TestMutateIsAtomic(t *testing.T) {
	const goroutines = 64

	s := store.NewMemoryStore()
	_ = s.Add(newTask("task-1", "secret"))

	start := make(chan struct{})
	errs := make(chan error, goroutines)
	var wg sync.WaitGroup
	for range goroutines {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := s.Mutate("task-1", (*task.Task).Start)
			errs <- err
		}()
	}
	close(start)
	wg.Wait()
	close(errs)

	winners := 0
	for err := range errs {
		switch {
		case err == nil:
			winners++
		case !errors.Is(err, task.ErrInvalidTransition):
			t.Errorf("unexpected error: %v", err)
		}
	}
	if winners != 1 {
		t.Errorf("%d goroutines started the same task, want exactly 1", winners)
	}

	stored, _ := s.Get("task-1")
	if stored.Status != task.StatusProcessing {
		t.Errorf("Status = %s, want Processing", stored.Status)
	}
}

func TestConcurrentAddGetListUpdate(t *testing.T) {
	const (
		writers   = 8
		perWriter = 25
	)

	s := store.NewMemoryStore()
	stop := make(chan struct{})

	var readers sync.WaitGroup
	for range 4 {
		readers.Add(1)
		go func() {
			defer readers.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				for _, tk := range s.List() {
					if _, err := s.Get(tk.ID); err != nil {
						t.Errorf("Get(%q) of a listed task: %v", tk.ID, err)
						return
					}
				}
			}
		}()
	}

	var writersWG sync.WaitGroup
	for w := range writers {
		writersWG.Add(1)
		go func() {
			defer writersWG.Done()
			for i := range perWriter {
				id := fmt.Sprintf("task-%d-%d", w, i)
				if err := s.Add(newTask(id, "pw-"+id)); err != nil {
					t.Errorf("Add(%q) error = %v", id, err)
					return
				}
				tk, err := s.Get(id)
				if err != nil {
					t.Errorf("Get(%q) error = %v", id, err)
					return
				}
				_ = tk.Enqueue()
				if err := s.Update(tk); err != nil {
					t.Errorf("Update(%q) error = %v", id, err)
					return
				}
			}
		}()
	}
	writersWG.Wait()
	close(stop)
	readers.Wait()

	all := s.List()
	if len(all) != writers*perWriter {
		t.Fatalf("List() has %d tasks, want %d", len(all), writers*perWriter)
	}
	seen := make(map[string]bool, len(all))
	for _, tk := range all {
		if seen[tk.ID] {
			t.Errorf("duplicate task %q in List()", tk.ID)
		}
		seen[tk.ID] = true
		if tk.Status != task.StatusQueued || tk.Input.Password != "pw-"+tk.ID {
			t.Errorf("task %q has unexpected contents: %+v", tk.ID, tk)
		}
	}
}
