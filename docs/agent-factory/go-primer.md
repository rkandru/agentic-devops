# Go primer for this repo

Back to [README](README.md). Just enough Go to read `src/factory-dispatcher/` with the sub-docs open beside it.

## Layout

| Go term | Meaning here |
|---|---|
| module | `go.mod`: name `github.com/rkandru/agentic-devops/src/factory-dispatcher`, Go 1.27.3, pinned dependencies |
| package | one directory = one package. `dispatcher` (logic), `github`, `kagent`, `postgres`, `s3store` (adapters), `dispatchertest` (fakes), `cmd/factory-dispatcher` (`main`) |
| exported | Capitalised names (`Sweep`, `Forge`) are visible to other packages; lowercase (`claim`, `startRun`) are private to the package |
| `_test.go` | test files, only built by `go test`. `package dispatcher_test` (note `_test`) means a test that uses the package from outside, like a caller |
| `internal` pieces | none; the adapters import `dispatcher` for the port types, never the reverse |

Dependency direction: `cmd` -> adapters -> `dispatcher`. `dispatcher` imports no adapter. That is what lets tests swap fakes in.

## Ports (interfaces)

An `interface` is a list of method signatures. Any type with those methods satisfies it, with no `implements` keyword. This repo calls the interfaces in `dispatcher/ports.go` "ports": `Forge`, `AgentRuntime`, `ArtifactStore`, `Store`, `Clock` (`ports.go:46,108,147,211,153`).

```go
var _ dispatcher.Forge = (*Forge)(nil)   // github/forge.go:42 - compile-time check "this type satisfies the port"
```

| Port | Real adapter | Fake (in `dispatchertest/`) |
|---|---|---|
| `Forge` | `github.Forge` | `FakeForge` (real git repos on disk) |
| `AgentRuntime` | `kagent.Runtime` | `ScriptedCoder` |
| `ArtifactStore` | `s3store.Store` | `MemStore`, `FailingStore` |
| `Store` | `postgres.Store` | real Postgres in a container (no fake) |
| `Clock` | `realClock` in `cmd/.../main.go:25` | `FakeClock` |

## Structs, methods, constructors

- `type Run struct { ID string; ... }` is a record. Fields are read as `run.State`.
- `func (d *Dispatcher) Sweep(ctx context.Context) error` is a method; `d` is the receiver (like `self`). `*Dispatcher` means a pointer: the method sees and may change the one shared object.
- `New(...)` functions are constructors by convention (`dispatcher.New`, `kagent.New`).
- Struct tags such as `` `json:"run_token"` `` (`tools.go:40`) tell the JSON codec the field name. `jsonschema:"..."` text becomes the tool's input description for the Coder.
- `const` blocks with typed strings (`RunClaimed RunState = "claimed"`, `ports.go:187`) act as enums.
- `switch { case cond: ... }` with no value is an if/else-if chain. `switch x { case a: }` compares `x`.

## Errors

Go has no exceptions. A function that can fail returns `error` as its last value.

```go
t, err := d.forge.GetTicket(ctx, repo, n)
if err != nil {
    return err            // pass it up; "nil" means success
}
```

| Idiom | Meaning |
|---|---|
| `fmt.Errorf("read ticket: %w", err)` | wrap `err` with context; `%w` keeps the original inside |
| `errors.Is(err, ErrNoContract)` | "is this error, or anything it wraps, that sentinel?" Sentinels are package variables like `ErrActiveRun` (`ports.go:208`) |
| `errors.Join(errs...)` | combine several errors into one; `nil` if the list is empty (`dispatcher.go:80,103`). `Sweep` keeps going after a failed step and reports all failures at the end |
| `errors.As(err, &pgErr)` | "is there an error of this type inside?" used for Postgres error codes (`postgres/store.go:70`) |
| `panic(...)` | crash; used only for impossible states (`randHex`) and in tests to simulate a process death |

An error returned from a **tool handler** (`submitChanges`, `reportResult`) is shown to the Coder as the tool's error text, so those messages are written for the Coder to act on.

## `context.Context`

First parameter of nearly every function that does I/O. It carries cancellation (and deadlines). When the process gets SIGTERM, `main` cancels the root context (`main.go:45`) and every in-flight call returns early. Nothing in the Dispatcher sets per-call timeouts on kagent or S3 calls; only the GitHub HTTP client (60 s) and JWKS client (15 s) have timeouts.

## Goroutines, channels, `select`

- `go f()` runs `f` concurrently. `main.go:100,104` start the HTTP server and the sweep loop this way.
- A channel (`chan struct{}`) passes values between goroutines. `Dispatcher.wake` has capacity 1: `Wake` does a non-blocking send (`select { case d.wake <- struct{}{}: default: }`, `dispatcher.go:38-43`), so many wake-ups before the next sweep merge into one.
- `select` waits on several channels and runs the first ready case: `Serve` waits on "context cancelled", "ticker fired", "wake requested" (`dispatcher.go:57-69`).
- `defer stop()` runs `stop` when the function returns (cleanup).

## Mutexes

`sync.Mutex` guards shared data. `d.sweeping.Lock(); defer d.sweeping.Unlock()` (`dispatcher.go:78-79`) means "only one sweep at a time in this process", which is what keeps the concurrency cap exact. Tool calls do **not** take this lock. Other mutexes: token cache in `github/app.go:32`, per-repo git lock `github/git.go:23`, `kagent.Runtime.agents` map, JWKS key cache.

## Generics, closures, small syntax

- `getAll[T any](...)` (`github/client.go:104`) is a generic function: works for any item type `T`.
- `func(...) {...}` inline functions are closures (used for `slices.SortFunc`, test helpers).
- `x, ok := m[key]` and `v, ok := value.(Type)` return a second boolean "found / is that type".
- `for _, t := range tickets` loops, ignoring the index.
- `_ = f()` discards a result on purpose.
- `[]string{...}` slice, `map[string]X` map, `*T` pointer, `&T{}` pointer to a new value.
- `append(a, b...)` adds all of `b`; `slices.ContainsFunc(list, fn)` is "any element matches".
- `max(a, b)` is a builtin; `cmp.Or(a, b, c)` returns the first non-zero (used to chain sort keys, `dispatcher.go:137`).

## Tests

Test functions are `func TestXxx(t *testing.T)` in `*_test.go`. `t.Fatal` stops the test, `t.Errorf` records a failure and continues, `t.Helper()` hides a helper from failure line numbers, `t.Cleanup(fn)` runs `fn` at the end.

**Table test:** a slice or map of cases looped over with `t.Run(name, func...)`. Examples: `TestPushCallbacksAreVerified` (`kagent/runtime_test.go:380`), `TestSettingsRejectBadInput` (`cmd/factory-dispatcher/settings_test.go:34`).

```sh
cd src/factory-dispatcher
go test ./...                              # everything; Docker must be running
go test ./dispatcher                       # one package
go test ./dispatcher -run CIRound -v       # tests whose name matches the regexp, verbose
go test ./... -count=1                     # skip the result cache
go vet ./...                               # static checks
```

`TestMain` (`dispatcher_test.go:23`) runs once per package: it starts a Postgres container before the tests and stops it after.

How Seam 1 tests are built: [testing.md](testing.md).

## Reading a Go file top to bottom

1. `package` line, `import` block.
2. `const`/`var`/`type` declarations (data shapes and enums).
3. Functions; the exported ones first usually, helpers after.
4. In a function: `if err != nil { return ... }` lines are the failure branches; the rest is the main path. The sub-docs list each branch as a row in a decision table.
