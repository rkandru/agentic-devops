# kagent-agent

The one chart that turns an Agent Spec (`agents/<team>/<agent>/agent.yaml`) into kagent resources (ADR 0012). Developers never edit what it renders; DevOps changes how every agent renders by changing this chart once.

## What it renders (namespace `kagent`)

| Object | Name | When |
|---|---|---|
| `Agent` (`api.kagent.dev/v1alpha3`) | `<team>-<agent>` | always |
| `ConfigMap` with key `prompt.md` | `<team>-<agent>-prompt` | always |
| `ExternalSecret` (`external-secrets.io/v1`) and `ModelConfig` | `<team>-<agent>-model` | `spec.model` is set |

The `Agent` has:
- `harnessRef: runtime-<spec.runtime>`
- `template.inline` with the description, `modelConfig` (`default-model-config`, or the per-agent one), `systemPromptFrom` the prompt ConfigMap, `skills[]` and `tools[].mcp` (server plus its `tools` allowlist)
- `egressPolicyRefs` for each `spec.externalServices` entry

Skills:
- `central: {name, version}` is looked up in `catalog/skills.yaml`. An entry with `oci` renders `source.oci` (its `commit` is provenance only and is not rendered). An entry with only `commit` (and `path`) renders `source.git` at the index's `repo`.
- `git: {url, commit, path}` renders `source.git` with `path`. Its name is the last segment of `path`, or the repo name.

The team model key: the `ExternalSecret` reads property `apiKey` at `spec.model.keyRef` (KV v2 mount `secret`) through the `ClusterSecretStore` `platform-secrets`, into a Secret of the same name, which the `ModelConfig` uses (`apiKeySecretKey: apiKey`). It refreshes every 15 minutes.

Every object is labelled `platform.agentic/team`, `platform.agentic/agent` and `app.kubernetes.io/managed-by: kagent-agent-chart`.

## Inputs

The chart reads three files from elsewhere in the repo:

| Input | How | Becomes |
|---|---|---|
| `agents/<team>/<agent>/agent.yaml` | values file | `.Values.metadata`, `.Values.spec` |
| `catalog/skills.yaml` | values file | `.Values.repo`, `.Values.skills` |
| `agents/<team>/<agent>/prompt.md` | file parameter `promptText` | the prompt ConfigMap |

Locally:

```sh
helm template demo-hello charts/kagent-agent -n kagent \
  -f agents/demo/hello/agent.yaml -f catalog/skills.yaml \
  --set-file promptText=agents/demo/hello/prompt.md
```

As an Argo CD source (the ApplicationSet in ticket 04 uses the same shape). Paths are relative to the chart folder, and Argo CD accepts them because they stay inside the repo (verified on Argo CD v3.4.4, see ticket 01):

```yaml
source:
  repoURL: https://github.com/rkandru/agentic-devops.git
  targetRevision: main
  path: charts/kagent-agent
  helm:
    valueFiles:
      - ../../agents/<team>/<agent>/agent.yaml
      - ../../catalog/skills.yaml
    fileParameters:
      - name: promptText
        path: ../../agents/<team>/<agent>/prompt.md
```

`agent.yaml` and `skills.yaml` both have top-level `apiVersion` and `kind`. The later file wins, and the chart reads neither.

## Tests

`src/agentspec/chart` holds the golden tests (`go test ./chart`, `-update` to rewrite them after a chart change), `kubeconform` against the committed CRD schemas, a label check, and the inputs the chart refuses. `schemas/regen-crd-schemas.sh` regenerates the CRD schemas after a kagent or External Secrets upgrade.
