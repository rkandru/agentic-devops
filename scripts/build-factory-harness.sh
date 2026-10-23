#!/usr/bin/env bash
# Build and push the multi-arch Coder harness image, then print its digest.
# Needs `docker login ghcr.io` with a token that has write:packages.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
image="${FACTORY_HARNESS_IMAGE:-ghcr.io/rkandru/factory-harness}"
tag="${1:-spike}"
meta="$(mktemp)"; trap 'rm -f "${meta}"' EXIT
docker buildx build --platform linux/arm64,linux/amd64 --push \
  -t "${image}:${tag}" --metadata-file "${meta}" "${here}/deploy/factory-harness" >&2
echo "${image}@$(sed -n 's/.*"containerimage.digest": *"\([^"]*\)".*/\1/p' "${meta}")"
