#!/usr/bin/env bash
# Build and push the multi-arch agent-builder image (src/agent-builder), then
# print the digest reference for deploy/agent-builder/agent-builder.yaml.
# Needs docker buildx and `docker login ghcr.io` with write:packages.
#
# The cluster pulls it with no registry credential, so the GHCR package must be
# public (a one-time setting: github.com/users/rkandru/packages/container/
# agent-builder/settings, "Change visibility"). The code is in this public repo.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
image="${AGENT_BUILDER_IMAGE:-ghcr.io/rkandru/agent-builder}"
tag="${1:-$(git -C "${here}" rev-parse --short HEAD)}"
(cd "${here}/src/agent-builder" && go test ./... >/dev/null)
meta="$(mktemp)"; trap 'rm -f "${meta}"' EXIT
docker buildx build --platform linux/arm64,linux/amd64 --push --provenance=false \
  --label "org.opencontainers.image.source=https://github.com/rkandru/agentic-devops" \
  --label "org.opencontainers.image.revision=$(git -C "${here}" rev-parse HEAD)" \
  -f "${here}/src/agent-builder/Dockerfile" \
  -t "${image}:${tag}" --metadata-file "${meta}" "${here}/src" >&2
echo "${image}@$(sed -n 's/.*"containerimage.digest": *"\([^"]*\)".*/\1/p' "${meta}")"
