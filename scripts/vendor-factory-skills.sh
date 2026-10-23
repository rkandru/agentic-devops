#!/usr/bin/env bash
# Copy the pinned Matt Pocock skills (already in Codex format: SKILL.md plus
# agents/openai.yaml) into deploy/factory-harness/skills for the image build
# (ADR 0008). Source: the installed plugin, or SKILLS_SRC.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
src="${SKILLS_SRC:-$(ls -d "${HOME}"/.claude/plugins/cache/claude-plugins-official/mattpocock-skills/*/skills/engineering | sort -V | tail -1)}"
dest="${here}/deploy/factory-harness/skills"
rm -rf "${dest}"; mkdir -p "${dest}"
for s in implement tdd code-review diagnosing-bugs; do
  cp -R "${src}/${s}" "${dest}/${s}"
done
printf 'source: %s\n' "${src}" > "${dest}/VERSION"
echo "vendored into ${dest} from ${src}"
