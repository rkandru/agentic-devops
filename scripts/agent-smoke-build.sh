#!/usr/bin/env bash
# Build and push the multi-arch agent-smoke image (src/agent-smoke), then print
# the digest reference for charts/kagent-agent/values.yaml smokeCheck.image.
# Needs docker buildx and `docker login ghcr.io` with write:packages.
#
# The cluster pulls it with no registry credential, so the GHCR package must be
# public (a one-time setting: github.com/users/rkandru/packages/container/
# agent-smoke/settings, "Change visibility"). The code is in this repo anyway.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
image="${AGENT_SMOKE_IMAGE:-ghcr.io/rkandru/agent-smoke}"
tag="${1:-$(git -C "${here}" rev-parse --short HEAD)}"
(cd "${here}/src/agent-smoke" && go test ./... >/dev/null)
meta="$(mktemp)"; trap 'rm -f "${meta}"' EXIT
docker buildx build --platform linux/arm64,linux/amd64 --push --provenance=false \
  --label "org.opencontainers.image.source=https://github.com/rkandru/agentic-devops" \
  --label "org.opencontainers.image.revision=$(git -C "${here}" rev-parse HEAD)" \
  -t "${image}:${tag}" --metadata-file "${meta}" "${here}/src/agent-smoke" >&2
echo "${image}@$(sed -n 's/.*"containerimage.digest": *"\([^"]*\)".*/\1/p' "${meta}")"
