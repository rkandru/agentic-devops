# Factory Contract and Protected Paths

Back to [README](README.md).

**Files covered:** `src/factory-dispatcher/dispatcher/contract.go`.

A repo opts in to the factory by having `factory-contract.yaml` at the root of its **default branch**. No file, no work: Tickets there are never claimed.

## Schema (`Contract`, `contract.go:19-32`)

```yaml
version: 1                 # required, must be exactly 1
harness:
  image: ""                # parsed, but nothing in the Go code reads it
setup:                     # shown to the Coder in the first Turn
  - ./install.sh
checks:                    # shown to the Coder in the first Turn
  - ./test.sh
requiredChecks:            # REQUIRED, at least one; CI check names that must be green
  - ci-gate
protectedPaths:            # extra Protected Paths on top of the factory defaults
  - infra/
```

| Field | Used by | Line |
|---|---|---|
| `setup`, `checks` | first-Turn text | `turn.go:19-20` |
| `requiredChecks` | `Forge.CheckRuns` while `awaiting-ci` | `ci.go:33` |
| `protectedPaths` | `submit_changes` path check | `tools.go:105` |
| `harness.image` | **nothing in Go.** The Coder's image is set by the `Harness` manifest (`deploy/factory-dispatcher/coder.yaml`), not by the Contract. The sandbox template leaves it `""`. | - |

The sandbox template with comments: `deploy/factory-sandbox/factory-contract.yaml`.

## Parsing (`ParseContract`, `contract.go:42-61`)

| Condition | Result | Line |
|---|---|---|
| YAML invalid, **unknown field** (e.g. `protectedPath`), wrong types, empty file | `invalid factory-contract.yaml: <yaml error>` | 44-48 |
| `version != 1` | `invalid factory-contract.yaml: version must be 1, got N` | 49-51 |
| `requiredChecks` empty | `invalid factory-contract.yaml: requiredChecks must name at least one CI check, or a pull request is never gated on green CI` | 52-54 |
| a `protectedPaths` entry is a malformed glob (`path.Match(p, "")` errors, e.g. `infra[`) | `invalid factory-contract.yaml: protectedPaths entry "...": ...` | 55-59 |
| otherwise | parsed `Contract` | 60 |

Strict decoding (`KnownFields(true)`) exists so a typo cannot silently drop a protection.

Errors wrap the sentinel `ErrInvalidContract`; a missing file is `ErrNoContract` = `no factory-contract.yaml on the default branch` (`contract.go:35,38`). Callers use `errors.Is` to tell "the repo has not (validly) opted in" from "GitHub failed".

## `LoadContract` (`contract.go:65-74`) and where it is called

| Caller | When | If missing / invalid | If GitHub fails |
|---|---|---|---|
| `claim` (`dispatcher.go:160`) | before every claim | `refuseToClaim`: Ticket stays `ready-for-agent`, one comment `The factory will not work on this Ticket: <err>. Fix it on the default branch of <repo>.` (de-duplicated by exact text, so a changed parse error posts a new comment) | error, retried next sweep |
| `startRun` (`dispatcher.go:221`) | to build the first Turn | hand-off `ready-for-human` | error |
| `submit_changes` (`tools.go:97`) | every call | rejected, nothing pushed | rejected |
| `reconcileAwaitingCI` (`ci.go:25`) | every sweep while waiting | error each sweep, no Hand-off | error |

The file is re-read each time through `Forge.ReadFile` (default branch, whatever its name). A Contract that breaks while a Run is in flight therefore rejects `submit_changes` and stalls CI watching rather than ending the Run.

## Protected Paths (`refusedPaths`, `contract.go:79-98`)

Protected set = factory defaults (`Config.ProtectedPaths`: `factory-contract.yaml`, `.github/workflows/`, `.github/CODEOWNERS`) + the Contract's `protectedPaths`. The defaults protect the factory's own opt-in file, the CI gate that vets agent work, and CODEOWNERS (ADR 0010).

Normalising each protected entry: strip a leading `./`, strip a leading `/`, strip a trailing `/`; entries empty after that are dropped (so `/` alone protects nothing).

A changed path is **refused** if any protected entry `p` satisfies one of:

| Rule | Example (p -> path) |
|---|---|
| `path.Match(p, changed)` glob match (`*` matches within one directory level only; `?`, `[a-z]` work; there is **no `**`**) | `*.env` matches `a.env`, not `config/a.env` |
| `changed == p` | `secrets.env` -> `secrets.env` |
| `changed` starts with `p + "/"` (a directory protects everything beneath it) | `infra` or `infra/` -> `infra/a/b.yaml` |

Not refused: `infra/` vs `infrastructure.md` (prefix needs the slash). Matching is case-sensitive. Result is sorted and returned in full so the Coder sees every refused path.

Which "changed paths" are tested: every path touched by **any commit** in `base..bundle`, renames reported as both ends, paths added then removed still included, merge commits diffed against each parent (`github/forge.go:265-285`; fake in `dispatchertest/forge.go:205-237`). Consequence: a merge of `main` into the agent branch is also checked against what `main` changed since the base.

Gaps (from tickets 10 and 18):
- A glob like `secrets/*` covers one level only; write `secrets/` for everything beneath.
- The talos-homelab Contract (ticket 16) must list `bootstrap/`, `talos/` and the kagent, agentgateway, Cilium apps itself; they are not defaults.
- `Config.ProtectedPaths` defaults are not validated as globs (only the Contract's entries are), and cannot be changed by env var.

Tests: `TestSubmissionTouchingADefaultProtectedPathIsRejected` (1043), `TestSubmissionTouchingAContractProtectedPathIsRejected` (1067), `TestSubmissionModifyingAnExistingProtectedFileIsRejected` (1087), `TestSubmissionOutsideProtectedPathsIsStillAccepted` (1098), `TestContractWithAMalformedProtectedPathPatternIsInvalid` (1111), `TestContractWithoutRequiredChecksIsNeverClaimed` (1125), `TestSubmissionThatTouchesAProtectedPathThenPutsItBackIsRejected` (1140), `TestTicketOnARepoWithoutAFactoryContractIsNeverClaimed` (959), `TestTicketOnARepoWithAnInvalidFactoryContractIsNeverClaimed` (981), `TestFirstTurnIncludesTheFactoryContractChecks` (999).
