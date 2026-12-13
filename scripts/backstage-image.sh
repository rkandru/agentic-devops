#!/usr/bin/env bash
# Builds Backstage's image for linux/amd64 and linux/arm64, pushes it to GHCR
# with an SBOM and provenance attached, scans the pushed image with Trivy,
# and prints the digest to put in deploy/backstage/values-homelab.yaml
# (image.digest). Runbook: docs/runbooks/backstage.md "Building the image".
#
#   scripts/backstage-image.sh [TAG]        # default tag: the Backstage release + git short sha
#
# Needs: docker with buildx, `docker login ghcr.io` with write:packages.
# Trivy runs from the aquasec/trivy image. The scan FAILS (exit 1) on any
# CRITICAL vulnerability not triaged in src/backstage/security/trivyignore.yaml;
# HIGH ones are listed for review. A CycloneDX SBOM is also written to
# src/backstage/security/sbom.cdx.json (git-ignored; the registry copy is
# the attestation).
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
APP="${ROOT}/src/backstage"
IMAGE="${BACKSTAGE_IMAGE:-ghcr.io/rkandru/backstage-agents}"
TRIVY="aquasec/trivy:0.77.0@sha256:6c905f47039ccead7e05e9c452b9a880e02d5a410d7eb6b70fa71fd9f7f54a36"
RELEASE="$(jq -r .version "${APP}/backstage.json")"
TAG="${1:-${RELEASE}-$(git -C "${ROOT}" rev-parse --short HEAD)}"
META="$(mktemp)"
trap 'rm -f "${META}"' EXIT

docker buildx build "${APP}" \
  --platform linux/amd64,linux/arm64 \
  --sbom=true --provenance=mode=max \
  --label "org.opencontainers.image.source=https://github.com/rkandru/agentic-devops" \
  --label "org.opencontainers.image.version=${TAG}" \
  -t "${IMAGE}:${TAG}" --metadata-file "${META}" --push >&2
DIGEST="$(jq -r '."containerimage.digest"' "${META}")"
REF="${IMAGE}@${DIGEST}"
echo "pushed ${REF} (${TAG})" >&2

# Scan what was pushed (the arm64 variant the homelab runs, then amd64).
for platform in linux/arm64 linux/amd64; do
  docker pull -q --platform "${platform}" "${REF}" >/dev/null
  echo "--- trivy ${platform}" >&2
  docker run --rm -v /var/run/docker.sock:/var/run/docker.sock \
    -v "${APP}/security:/security" -v trivy-cache:/root/.cache/trivy \
    "${TRIVY}" image --quiet --platform "${platform}" --scanners vuln \
    --ignorefile /security/trivyignore.yaml \
    --severity CRITICAL,HIGH --format table "${REF}" >&2 || true
  docker run --rm -v /var/run/docker.sock:/var/run/docker.sock \
    -v "${APP}/security:/security" -v trivy-cache:/root/.cache/trivy \
    "${TRIVY}" image --quiet --platform "${platform}" --scanners vuln \
    --ignorefile /security/trivyignore.yaml \
    --severity CRITICAL --exit-code 1 --format table "${REF}" >/dev/null \
    || { echo "FAIL: untriaged CRITICAL vulnerabilities in ${platform} (see above)" >&2; exit 1; }
done
docker run --rm -v /var/run/docker.sock:/var/run/docker.sock \
  -v "${APP}/security:/security" -v trivy-cache:/root/.cache/trivy \
  "${TRIVY}" image --quiet --platform linux/arm64 --format cyclonedx \
  --output /security/sbom.cdx.json "${REF}"
echo "SBOM: src/backstage/security/sbom.cdx.json; attestation: docker buildx imagetools inspect ${REF} --format '{{ json .SBOM }}'" >&2
echo "${REF}"
