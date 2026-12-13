# The Catalog

What an Agent Spec (`agents/<team>/<agent>/agent.yaml`) may pick from, curated only by DevOps (CODEOWNERS). File formats are fixed in `.scratch/agent-onboarding/contracts.md`; every file has `apiVersion: platform.agentic/v1`, and a file's name is its `metadata.name`.

| Path | What it is | On the cluster (namespace `kagent`) |
|---|---|---|
| `mcp/<server>.yaml` | an MCP server, its credential path, every tool tagged `read` or `write` | `RemoteMCPServer <server>`, plus `ExternalSecret`/`Secret <server>-credential` |
| `external/<service>.yaml` | an external origin an agent may call directly, `read` or `write` | `EgressPolicy <service>` (agents list it in `egressPolicyRefs`) |
| `runtimes/<name>.yaml` | a shared runtime: `kagent`, `claude`, `codex` | `Harness runtime-<name>` |
| `skills.yaml` | central skill versions → digest-pinned OCI image (+ the commit it was built from) | nothing; read by the `kagent-agent` chart and CI |
| `skill-sources.yaml` | external skill repos and their approved commits | nothing; read by CI |
| `teams.yaml` | registered teams: GitHub owner, OpenBao path, budget cap | nothing; read by CI |
| `policy.yaml` | the default budget cap | nothing; read by CI |

## How the cluster resources are made

`charts/agent-catalog` renders them **straight from these files**: its `catalog` entry is a symlink to this directory, and its templates `.Files.Glob` `mcp/`, `external/` and `runtimes/`. Nothing is written twice, so there is no generated YAML to drift and no consistency check to keep. The chart's values hold only environment settings (worker pool, Snapshot S3 location, secret store name), which the Argo Application sets.

The `agent-catalog` Argo Application (`talos-homelab` `apps/agent-catalog.yaml`) syncs the chart into `kagent` with prune and self-heal. Developers never touch it. Preview a change locally:

```sh
helm template agent-catalog charts/agent-catalog -n kagent \
  --set substrate.snapshotLocation=s3://<bucket>/factory-local/substrate/ \
  --set externalSecrets.enabled=true
```

The chart fails the render on a wrong `apiVersion`/`kind`, a file name that isn't `<metadata.name>.yaml`, or a tool or service without `access: read|write`.

## Add an MCP server

1. Run the server somewhere `kagent` can reach (its own Argo app, usually in `agentic`), with caller authentication. Its network policy must admit the `kagent` namespace (the controller discovers tools) **and** Substrate's egress proxy (`ate-system`, `app: atenet-egress`), through which every tool call from an agent sandbox arrives: add a rule to `charts/agent-catalog/templates/netpol-mcp-servers.yaml`. Prefer the server's own read-only switch (as `grafana-mcp` runs `--disable-write`).
2. List its real tools: call `tools/list` on it (port-forward and `curl` the MCP endpoint, as in ticket 02's notes), and write **every** tool into `mcp/<server>.yaml` with `access: read` only if it cannot change anything (server-side read-only, GET-only), otherwise `write`. An Agent Spec can only allow tools listed here, and any `write` tool makes the agent PR `needs-platform-review`.
3. If it needs a credential, set `spec.credential.secretPath: platform/mcp/<server>` and `header` (e.g. `Authorization`), and store the **whole header value** (e.g. `Bearer <token>`) in OpenBao at `secret/platform/mcp/<server>`, property `value`. Add the source to `SOURCES` in `scripts/catalog-seed-secrets.sh` and run it, or write it with `bao kv put` yourself. Agents never see the Secret; only the `RemoteMCPServer` refers to it.
4. Open the PR (DevOps CODEOWNER review). After merge, check `kubectl -n kagent get remotemcpserver <server>` is `ACCEPTED=True` and its tools appear in the kagent UI.

When the server gains a tool, a Catalog PR adds it with its tag; until then no agent can allow it.

## Add an external service

1. Write `external/<service>.yaml`: `origin` is one scheme+host(+port), e.g. `https://api.github.com`; `access: read` only if nothing an agent can do through it changes state (anonymous or read-only credentials), else `write`. Name read and write variants separately (`github-api-read`, `github-api-write`).
2. Open the PR. The chart renders `EgressPolicy <service>`; agents that list the service get it in `egressPolicyRefs`, and kagent's egress proxy admits only those origins.

Not yet supported: a credential on an external service. kagent's `EgressPolicy` can inject a header from a Secret (`destinations[].authentication`), but the contract has no field for it yet; add one (contracts.md) when the first authenticated service is needed.

## Add or change a runtime

Shared runtimes are `kagent`, `claude` and `codex`, each a `Harness runtime-<name>` on the `kagent-default` worker pool with the image the kagent install pins. `byo` is never a shared Harness: a `byo` agent brings its own image and always needs review.

## Central skills

Skills live in `/skills/<name>/` (`SKILL.md` plus files), owned by the skill's CODEOWNERS and DevOps. To release a version:

1. Merge the change, then tag that commit `skills/<name>/vX.Y` and push the tag.
2. `scripts/catalog-publish-skill.sh <name> vX.Y` builds an image `FROM scratch` with the skill at its root from the tag, pushes it to `ghcr.io/rkandru/agent-skills/<name>`, and prints the `skills.yaml` line.
3. The first time only: make the GHCR package public (GitHub → Packages → the package → Package settings → Change visibility).
4. Add the printed line to `skills.yaml` in a PR.

### Why skills are OCI images, not git

Checked on the cluster (kagent 1.0.0-alpha16, Substrate v0.6.0-alpha3):
- kagent fetches a `git` skill (and an `s3` one) **inside the agent's golden runtime** while it builds the template Snapshot. That runtime has no egress policy at all ("Actor has no egress policy; blocking all DNS queries"), even when the Agent lists one, so `git clone` fails with `Could not resolve host: github.com`, the golden actor crashes and the Agent never becomes Ready. This happens for public repos too, and `source.git` has no credential field for private ones. kagent's own docs say git and S3 fetches "retain their golden-runtime networking limitations".
- An `oci` skill is pulled by the Substrate worker, like a workload image, and mounted read-only before the runtime starts. The worker has no registry credential, so a private GHCR package fails (`UNAUTHORIZED: authentication required`, seen in `atelet`'s log). A public package pulls anonymously, as `ghcr.io/rkandru/factory-harness` already does.

So central skills are public OCI images. A skill must therefore contain nothing private. External `git` skills (`skill-sources.yaml`) can't load until kagent fixes the golden-runtime network; the allowlist is kept for then.

## Teams

Registering a team is one DevOps PR that adds it to `teams.yaml` and adds `/agents/<team>/  @<githubTeam> @<DevOps>` to `/CODEOWNERS` (on the homelab both are `@rkandru`, so the line has one owner). `agentspec teams` checks they agree. Team keys go under OpenBao `agents/<team>/` (`secretPath`).
