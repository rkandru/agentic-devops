# Factory Coder harness image (ADR 0008): kagent's codex harness plus git,
# a toolchain, the pinned skills and the factory AGENTS.md.
# Build with scripts/build-factory-harness.sh (multi-arch, pushed to GHCR).
FROM ghcr.io/kagent-dev/kagent/codex-harness@sha256:852fd192f5e2f2e76f17d018de0a1c1eeaeecac72c69b132fbdfb98516ae85cd

USER root
# git is already in the base; the spike toolchain is what talos-homelab's
# checks need (ticket 16 makes this per-repo).
RUN apk add --no-cache git curl yamllint shellcheck helm kubeconform \
    || apk add --no-cache git curl yamllint shellcheck
COPY --chown=65532:65532 skills/ /data/codex/skills/
COPY --chown=65532:65532 AGENTS.md /data/codex/AGENTS.md
COPY --chown=65532:65532 AGENTS.md /opt/factory/AGENTS.md
COPY --chown=65532:65532 skills/ /opt/factory/skills/
USER 65532:65532
