# SIS — Password Strength Analyzer (Checkpoint 2: Concurrent Processing)

An in-memory Go application. A **task** is a unit of work: *analyze the
strength of one password*. Checkpoint 2 adds a **worker pool** with a bounded
queue, so tasks are submitted and processed asynchronously.

| Part       | In this project                                                                                          |
|------------|----------------------------------------------------------------------------------------------------------|
| Input      | a password                                                                                               |
| Processing | the password is checked against weighted rules (length, case, digits, symbols, repeats, common passwords) |
| Result     | a score (0–100), a level (weak / medium / strong / very strong) and the list of unmet requirements       |

No external services, databases or third-party packages are used.

## Run and test

Requires Go 1.27.

```bash
go run ./cmd/sis      # demo: starts a pool, submits tasks, shuts down, prints results

gofmt -l .            # must print nothing
go vet ./...
go test ./...
go test -race ./...
```

## Concurrency architecture

```
 Create(input) ─▶ MemoryStore (Pending)
                        │
 Pool.Submit(id)        │  Pending ─▶ Queued (atomic, under the store lock)
        │               ▼
        └──▶ ┌───────────────────────────┐
             │  queue: chan string       │  bounded, capacity = N
             │  (task IDs waiting)       │
             └─────────────┬─────────────┘
                 ┌─────────┼─────────┐
                 ▼         ▼         ▼
             Worker 1  Worker 2  Worker M     fixed number of goroutines
                 │         │         │
                 └─────────┴─────────┘
                           │  Service.Process(id)
                           ▼
             Queued ─▶ Processing ─▶ Completed / Failed
                           │
                           ▼
                 MemoryStore (sync.RWMutex)
```

**Creating and submitting.** `Service.Create` validates the input and stores a
`Pending` task. `Pool.Submit(id)` moves an existing task to the queue and
returns immediately; it never waits for processing. The caller reads the result
later with `Service.Get` / `Service.List`.

**Workers and queue size.** `service.NewPool(svc, workers, capacity)` starts a
fixed number of worker goroutines (at least `MinWorkers = 2`; the demo uses
`DefaultWorkers = 3`) that read task IDs from one buffered channel of size
`capacity` (`DefaultQueueCapacity = 10`). Workers loop over the channel, so they
are reused for many tasks and no goroutine is created per task. At most
`workers` tasks are processed at the same time; the order in which tasks finish
is not defined and nothing depends on it.

**Full queue.** `Submit` never blocks. If the queue is full it returns
`service.ErrQueueFull`, and the task is put back from `Queued` to `Pending`
(it is never left `Queued` or `Processing`), so it can be submitted again later.

**Errors from `Submit`.**

| Situation                                  | Error                                             |
|--------------------------------------------|---------------------------------------------------|
| unknown ID                                 | `task.ErrNotFound`                                |
| task is `Queued`, `Processing`, `Completed` or `Failed` | `task.ErrInvalidTransition` (`*task.TransitionError`) |
| queue is full                              | `service.ErrQueueFull`                            |
| pool was shut down                         | `service.ErrPoolClosed`                           |
| invalid pool settings in `NewPool`         | `service.ErrInvalidConfig`                        |

A rejected submission never changes the task.

## Task lifecycle

```
                Enqueue()               Start()             Complete(result)
   Pending ───────────────▶ Queued ───────────▶ Processing ──────────────────▶ Completed
      ▲                       │                      │
      └───────────────────────┘                      │ Fail(reason)
        Unqueue() (queue was full)                   ▼
                                                  Failed
```

| From         | Allowed next state                     | Meaning                                                          |
|--------------|----------------------------------------|------------------------------------------------------------------|
| `Pending`    | `Queued`, `Processing`                 | submitted to the pool / processed synchronously by `Process`     |
| `Queued`     | `Processing`, `Pending`                | a worker took the task / the submission was rolled back          |
| `Processing` | `Completed`, `Failed`                  | processing finished successfully / with an error                 |
| `Completed`  | — (terminal)                           | the result is stored on the task                                 |
| `Failed`     | — (terminal)                           | the failure reason is stored on the task                         |

Every other transition is rejected with an error wrapping
`task.ErrInvalidTransition`. Re-submitting or re-processing a task is therefore
an error; retries are not supported. `Service.Process(id)` from Checkpoint 1
still works and is what each worker calls.

## Synchronization

| Shared data                         | Protected by                                                                 |
|-------------------------------------|------------------------------------------------------------------------------|
| task map and insertion order        | `sync.RWMutex` inside `MemoryStore` (`Get`/`List` read, `Add`/`Update`/`Mutate` write) |
| a task's fields (status, result)    | tasks are stored by value and deep-copied (`Clone`) on every read and write, so no goroutine ever holds a pointer into the store |
| `Service.nextID`                    | `sync.Mutex` in `Service` (IDs stay unique, `List` order stays stable)       |
| `Pool.closed` and the queue channel | `sync.Mutex` in `Pool`, shared by `Submit` and `Shutdown`                    |
| number of live workers              | `sync/atomic` counter (`ActiveWorkers`)                                      |

**Atomic state changes.** `MemoryStore.Mutate(id, fn)` copies the task, applies
`fn`, and stores the result under one write lock. A check-then-update done as
separate `Get` + `Update` calls would let two goroutines both see `Queued` and
both start the task; `Mutate` makes the transition check and the write one
operation, so exactly one caller wins. This is what guarantees that a task is
never processed by two workers at once.

**No lock during processing.** `Service.Process` takes the store lock only for
the short `Pending/Queued → Processing` and `Processing → Completed/Failed`
updates. The analyzer runs without any lock, so other tasks can be read and
processed in parallel. Each worker only ever writes the task it was given, so
results cannot be overwritten by an unrelated worker.

**No deadlocks.** There is one lock order: `Pool.mu` → `MemoryStore.mu`. Workers
never take `Pool.mu`, `Submit` never blocks while holding it (the channel send
is a non-blocking `select`), and `Shutdown` releases it before waiting.

## Shutdown

`Pool.Shutdown()`:

1. takes `Pool.mu`, sets `closed`, and closes the queue channel (only once);
2. releases the lock;
3. waits on a `sync.WaitGroup` until every worker has exited.

The `Pool` owns the queue channel and is the only code that closes it.
`Submit` checks `closed` under the same mutex, so it can never send on a closed
channel, and concurrent `Submit`/`Shutdown` calls are safe. Closing a buffered
channel still lets workers receive everything already in it, so **every task
accepted before shutdown is processed** and keeps its result; once the channel
is empty, the workers leave their `range` loop and exit. New submissions after
shutdown return `ErrPoolClosed`. Calling `Shutdown` again is a no-op that just
waits for the workers.

## Project structure

```
cmd/sis/main.go            demo program
internal/task/             domain model: Task, Input, Result, Status, errors
internal/password/         processing logic: Rule interface, rules, Analyzer
internal/store/            in-memory, concurrency-safe storage (MemoryStore)
internal/service/          application logic: Service (create / get / list / process) and Pool
```

Dependencies point one way: `service` → `task`; `password` → `task`;
`store` → `task`. Nothing depends on `service` except `main`.

## Tests

- `internal/task` — status transitions (including `Queued`), task methods, validation.
- `internal/password` — rules and scoring.
- `internal/store` — CRUD, copy isolation, atomic `Mutate`, concurrent access.
- `internal/service/service_test.go` — Checkpoint 1 behaviour of `Service`.
- `internal/service/concurrent_test.go` — concurrent `Create`, and one winner among concurrent `Process` calls.
- `internal/service/pool_test.go` — pool startup and configuration, asynchronous submit, correct results for many tasks, real overlap of two tasks, concurrency limit, invalid and duplicate submissions, full queue, concurrent reads during processing, shutdown (accepted tasks finished, workers stopped, submit rejected, repeated and concurrent shutdown).

The concurrency tests coordinate goroutines with channels, atomics and
`sync.WaitGroup` rather than `time.Sleep`; timeouts are only a safety net so a
bug fails the test instead of hanging it.
