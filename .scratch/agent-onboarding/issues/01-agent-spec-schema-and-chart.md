# 01: Agent Spec schema, `agentspec validate` and the `kagent-agent` chart

**What to build:** The Agent Spec format and the one chart that renders it (ADR 0012).
- A JSON Schema at `schemas/agent-spec.schema.json`.
- A Go CLI at `src/agentspec` with `validate`, which checks:
  - the schema
  - Catalog references, against a fixture Catalog
  - that each allowed tool exists on its server
  - that `keyRef` is under `agents/<team>/`
  - that `<team>-<agent>` is at most 63 characters
  - that git skills are pinned to a 40-character SHA
- `charts/kagent-agent`, rendering:
  - an `api.kagent.dev/v1alpha3` `Agent`: `harnessRef`, `systemPromptFrom`, skills pinned to commits, `tools[].mcp.tools` allowlists, `egressPolicyRefs`
  - the prompt `ConfigMap`
  - when `keyRef` is set, an `ExternalSecret` plus a per-agent `ModelConfig`

**Blocked by:** None (can start immediately)

**Status:** done

- [x] The example Agent Spec from the spec validates, and each validation rule has a failing fixture with a clear message
- [x] Golden `helm template` output for: default model, `keyRef`, central skill, external skill, tool allowlist, external service
- [x] Rendered output passes `kubeconform` against the CRD schemas of the pinned kagent version
- [x] Every rendered object carries `platform.agentic/team` and `platform.agentic/agent` labels
- [x] Verified: an Argo CD Helm source at `charts/kagent-agent` can read `agents/<team>/<agent>/agent.yaml`, `prompt.md` (as a file parameter) and `catalog/skills.yaml` from elsewhere in the same repo. If it can't, the decision is written down and the fallback (an inline `prompt: |`) is put to the user before it is adopted
- [x] The schema is registered for `agents/**/agent.yaml` in `.vscode/settings.json` (yaml-language-server)

## Built

- `schemas/agent-spec.schema.json` (draft 2020-12) is the Agent Spec format. Beyond the spec's example: `model` needs all of `provider` (`anthropic|openai|gemini|mistral`), `name` and `keyRef`; `prompt` is a bare `*.md` file name; each `skills[]` item has exactly one of `central` or `git`; a git skill takes an optional `path`, and its cluster name is the last segment of `path` (or the repo name).
- `src/agentspec` (own `go.mod`): `agentspec validate [--repo .] [--catalog DIR] [--schema FILE] agents/<team>/<agent>/agent.yaml...` prints `ok (<team>-<agent>)` or one `field: message` line per problem, exit 0/1 (2 for usage or setup errors). `tier`, `teams` and `catalog-info` are wired as subcommands that say "not built yet (ticket 03)". Packages: `catalog` (reads the contracts.md formats; refuses a file whose `metadata.name` differs from its file name, a wrong apiVersion/kind, a `skills.yaml` commit that is not a quoted 40-hex SHA, an `oci` not pinned by digest), `spec` (load and `Validate`), `chart` (chart tests), `cmd/crd2schema` (CRD to kubeconform schema).
- Rules `validate` checks, each with one failing fixture in `src/agentspec/testdata/invalid/` (a test fails if a fixture has no case): schema (unknown field, missing field, a SHA YAML reads as a number); team registered; `metadata.name`/`team` match the folders; `<team>-<agent>` at most 63; prompt file exists; runtime, MCP server and external service are in the Catalog; every allowed tool exists on its server; allow list not empty; a server listed once; `keyRef` under `agents/<team>/` (no `..`); central skill and version in `skills.yaml`; git skill pinned to a 40-hex SHA and its repo on `skill-sources.yaml`; skill names distinct (kagent's `skills` is a list-map keyed by name).
- `charts/kagent-agent` renders the `Agent`, the prompt `ConfigMap` and, with `model`, an `ExternalSecret` (`external-secrets.io/v1`, store `ClusterSecretStore/platform-secrets`, property `apiKey`, refresh 15m) plus a `ModelConfig` `<team>-<agent>-model`. Central skills: an `oci` entry renders `source.oci` (its `commit` is provenance and is not rendered); a commit-only entry renders `source.git` at the index `repo`. The chart also refuses (with `fail`) an over-long name, a foreign `keyRef`, an unknown provider or central skill, an unquoted numeric commit and an empty prompt. `charts/kagent-agent/README.md` shows the Argo source.
- Golden `helm template` output for the six asked-for cases plus the spec's example in `src/agentspec/testdata/golden/` (`go test ./chart`, `-update` to rewrite); the same test runs `kubeconform -strict` against committed schemas (no network) and checks every object's labels and namespace.
- `schemas/regen-crd-schemas.sh` regenerates `schemas/kagent/` from the live cluster's `api.kagent.dev` CRDs (kagent 1.0.0-alpha16), `schemas/external-secrets/` from ESO v2.15.0 and `schemas/kubernetes/configmap-v1.json` (Kubernetes v1.36.0). Objects with properties are made strict, so a field rendered in the wrong place fails (checked: `path` beside `source` instead of inside it).
- Every golden passes `kubectl apply --dry-run=server` on the homelab.
- `.vscode/settings.json` maps the schema to `agents/**/agent.yaml` and the fixture specs.
- `agents/demo/hello/` is a read-only fixture agent on the default model (valid against the real `catalog/`).

**Argo CD path check (Argo CD v3.4.4, 2026-12-13): repo-relative paths work.** A throwaway Application `dev-agent-path-check` (project `default`, revision `feat/agent-onboarding` at `c28ce6c`, `path: charts/kagent-agent`, `valueFiles: [../../agents/demo/hello/agent.yaml, ../../catalog/skills.yaml]`, `fileParameters: [{name: promptText, path: ../../agents/demo/hello/prompt.md}]`) rendered with no error and synced: the live ConfigMap held `prompt.md`'s text, the Agent had the spec's description and `runtime-kagent`, and with a Helm parameter adding `central: diagnosing-bugs v1.0` the Agent got the `oci` digest from the real `catalog/skills.yaml`. Without that skill the Agent `demo-hello` became Ready in about 15 s, and a kagent Session to it over A2A reached the model. The Application was then deleted with its resources. The inline `prompt: |` fallback is not needed.

## Known gaps

- The default model does not answer: on 2026-12-13 `demo-hello`'s reply was `OpenAI API error: 401 Unauthorized` from `default-model-config` (Secret `kagent-openai`). The Agent, its Session and A2A work; the platform key needs replacing (a human step). Ticket 04/07's "agent answers" depends on it.
- With the central skill `diagnosing-bugs v1.0` the Agent was `Ready=False GoldenActorCrashed`: the GHCR package `rkandru/agent-skills/diagnosing-bugs` is not public yet (anonymous pull of the digest returns 403), ticket 02's human step. `demo-hello` therefore has no skills.
- External `git` skills render, but kagent alpha16 cannot load them (contracts.md); `validate` does not warn yet (ticket 03 may).
- `validate` does not check that a central skill's `oci` image is pullable, nor that a team's key exists in OpenBao.
- Whether kagent picks up a changed prompt ConfigMap without an Agent change was not tested (ticket 04, "changing the Agent Spec changes the live Agent").
- The ESO `ExternalSecret` was checked by kubeconform and a server dry run only; a real key flowing to a `ModelConfig` is ticket 10.
- `smoke` and `limits` are validated by the schema but not rendered (tickets 07 and 03).
- `agent.yaml` and `skills.yaml` share the top-level keys `apiVersion` and `kind`; the later values file wins. The chart reads neither, but a future top-level key in `skills.yaml` must not collide with the Agent Spec's (`metadata`, `spec`).
