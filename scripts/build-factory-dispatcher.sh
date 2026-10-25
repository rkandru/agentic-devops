#!/usr/bin/env bash
# Build and push the multi-arch Dispatcher image, then print its digest
# reference for scripts/factory-dispatcher-deploy.sh. Needs `docker login
# ghcr.io` with a token that has write:packages.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
image="${FACTORY_DISPATCHER_IMAGE:-ghcr.io/rkandru/factory-dispatcher}"
tag="${1:-$(git -C "${here}" rev-parse --short HEAD)}"
meta="$(mktemp)"; trap 'rm -f "${meta}"' EXIT
docker buildx build --platform linux/arm64,linux/amd64 --push \
  -t "${image}:${tag}" --metadata-file "${meta}" "${here}/src/factory-dispatcher" >&2
echo "${image}@$(sed -n 's/.*"containerimage.digest": *"\([^"]*\)".*/\1/p' "${meta}")"
