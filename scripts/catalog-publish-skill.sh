#!/usr/bin/env bash
# Publish one central skill version as a digest-pinned OCI image, the form
# kagent alpha16 can actually load (catalog/README.md, "Why skills are OCI").
#
#   scripts/catalog-publish-skill.sh <name> <version>     e.g. diagnosing-bugs v1.0
#
# Builds from the git tag skills/<name>/<version> (never the working tree), so
# the image holds exactly the reviewed commit. The image is FROM scratch with
# SKILL.md at its root, as kagent requires ("arbitrary ORAS artifact layouts are
# not supported"). Prints the catalog/skills.yaml entry to paste.
#
# Needs: docker with buildx, and `docker login ghcr.io` with write:packages.
# The node pulls the image with no registry credential, so the package must be
# public (a one-time GitHub setting per package; see catalog/README.md).
set -euo pipefail

name="${1:?usage: $0 <skill-name> <version>}"
version="${2:?usage: $0 <skill-name> <version>}"
registry="${SKILL_REGISTRY:-ghcr.io/rkandru/agent-skills}"
here="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
tag="skills/${name}/${version}"

[[ "${name}" =~ ^[a-z0-9][a-z0-9-]*$ ]] || { echo "bad skill name: ${name}" >&2; exit 1; }
[[ "${version}" =~ ^v[0-9]+\.[0-9]+$ ]] || { echo "version must be vX.Y: ${version}" >&2; exit 1; }

git -C "${here}" fetch --quiet origin "refs/tags/${tag}:refs/tags/${tag}" 2>/dev/null || true
commit="$(git -C "${here}" rev-parse --verify --quiet "${tag}^{commit}")" \
  || { echo "tag ${tag} not found; tag the reviewed commit first" >&2; exit 1; }

ctx="$(mktemp -d)"
trap 'rm -rf "${ctx}"' EXIT
mkdir -p "${ctx}/pkg"
git -C "${here}" archive "${commit}" "skills/${name}" | tar -x -C "${ctx}/pkg" --strip-components=2
[[ -f "${ctx}/pkg/SKILL.md" ]] || { echo "skills/${name}/SKILL.md missing at ${tag}" >&2; exit 1; }
cat > "${ctx}/Dockerfile" <<'EOF'
FROM scratch
COPY pkg/ /
EOF

image="${registry}/${name}:${version}"
docker buildx build --quiet --push --provenance=false --sbom=false \
  --platform linux/amd64,linux/arm64 \
  --label "org.opencontainers.image.source=https://github.com/rkandru/agentic-devops" \
  --label "org.opencontainers.image.revision=${commit}" \
  --label "org.opencontainers.image.version=${version}" \
  -t "${image}" "${ctx}" >/dev/null
digest="$(docker buildx imagetools inspect "${image}" --format '{{json .Manifest}}' \
  | python3 -c 'import json,sys; print(json.load(sys.stdin)["digest"])')"

echo "pushed ${image} (${digest}) from ${tag} = ${commit}"
echo "catalog/skills.yaml entry:"
echo "  ${name}:"
echo "    ${version}: {commit: ${commit}, path: skills/${name}, oci: ${registry}/${name}@${digest}}"
