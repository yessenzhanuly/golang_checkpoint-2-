package main

import (
	"errors"
	"fmt"
	"os"

	"sis/internal/password"
	"sis/internal/service"
	"sis/internal/store"
	"sis/internal/task"
)

func main() {
	svc := service.New(store.NewMemoryStore(), password.NewDefaultAnalyzer())

	pool, err := service.NewPool(svc, service.DefaultWorkers, service.DefaultQueueCapacity)
	if err != nil {
		fmt.Println("cannot start worker pool:", err)
		os.Exit(1)
	}
	fmt.Printf("worker pool started: %d workers, queue capacity %d\n", pool.Workers(), pool.Capacity())

	inputs := []string{"abc", "password", "Tr0ub4dor&3", "correct-Horse-battery-9", "", "Passw0rd", "aaaBBB111!!!"}

	fmt.Println("\n== Creating and submitting tasks ==")
	var firstID string
	for _, pw := range inputs {
		t, err := svc.Create(task.Input{Password: pw})
		if err != nil {
			fmt.Printf("rejected input: %v\n", err)
			continue
		}
		if firstID == "" {
			firstID = t.ID
		}

		queued, err := pool.Submit(t.ID)
		if err != nil {
			fmt.Printf("%s: submit failed: %v\n", t.ID, err)
			continue
		}
		fmt.Printf("%s submitted [%s]\n", queued.ID, queued.Status)
	}

	pool.Shutdown()
	fmt.Printf("\nworker pool stopped, active workers: %d\n", pool.ActiveWorkers())

	fmt.Println("\n== Results ==")
	for _, t := range svc.List() {
		printTask(t)
	}

	fmt.Println("\n== Error handling ==")
	_, err = pool.Submit(firstID)
	fmt.Printf("submit %s after shutdown: %v\n  pool closed: %t\n",
		firstID, err, errors.Is(err, service.ErrPoolClosed))

	second, err := service.NewPool(svc, service.MinWorkers, 1)
	if err != nil {
		fmt.Println("cannot start worker pool:", err)
		os.Exit(1)
	}
	_, err = second.Submit(firstID)
	fmt.Printf("submit completed %s: %v\n  invalid transition: %t\n",
		firstID, err, errors.Is(err, task.ErrInvalidTransition))

	_, err = second.Submit("task-999")
	fmt.Printf("submit task-999: %v\n  not found: %t\n", err, errors.Is(err, task.ErrNotFound))
	second.Shutdown()
}

func printTask(t task.Task) {
	fmt.Printf("%s [%s] input=%s\n", t.ID, t.Status, t.Input)
	if t.Result == nil {
		return
	}
	fmt.Printf("  score=%d level=%s\n", t.Result.Score, t.Result.Level)
	for _, v := range t.Result.Violations {
		fmt.Printf("  missing: %s\n", v)
	}
}
