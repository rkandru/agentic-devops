# syntax=docker/dockerfile:1.7
# Backstage for the agent platform. Multi-stage, multi-arch (linux/amd64,
# linux/arm64), runs as uid 1000 with a read-only root filesystem.
# Build: scripts/backstage-image.sh (builds, pushes by digest, scans, SBOM).
#
# Base images are pinned by digest; Renovate (renovate.json) bumps them.
ARG NODE_IMAGE=node:24.24.0-trixie-slim@sha256:dba4ec110a0d6a2f5c030319586a231e634325e344b80577e25f9cbf303aa6f7

# ---- 1. build: install everything, type-check, build the backend bundle ----
FROM ${NODE_IMAGE} AS build
RUN apt-get update && apt-get install -y --no-install-recommends python3 g++ make \
    && rm -rf /var/lib/apt/lists/*
WORKDIR /src
ENV CI=1
COPY .yarn ./.yarn
COPY .yarnrc.yml package.json yarn.lock backstage.json tsconfig.json ./
COPY packages/app/package.json packages/app/
COPY packages/backend/package.json packages/backend/
RUN --mount=type=cache,target=/root/.yarn/berry/cache,sharing=locked \
    node .yarn/releases/yarn-*.cjs install --immutable
COPY . .
RUN node .yarn/releases/yarn-*.cjs tsc \
    && node .yarn/releases/yarn-*.cjs build:backend

# ---- 2. prod-deps: production node_modules only ----
FROM ${NODE_IMAGE} AS prod-deps
RUN apt-get update && apt-get install -y --no-install-recommends python3 g++ make \
    && rm -rf /var/lib/apt/lists/*
WORKDIR /app
ENV NODE_ENV=production CI=1
COPY .yarn ./.yarn
COPY .yarnrc.yml backstage.json ./
COPY --from=build /src/yarn.lock /src/package.json /src/packages/backend/dist/skeleton.tar.gz ./
RUN tar xzf skeleton.tar.gz && rm skeleton.tar.gz
RUN --mount=type=cache,target=/root/.yarn/berry/cache,sharing=locked \
    node .yarn/releases/yarn-*.cjs workspaces focus --all --production

# ---- 3. runtime ----
FROM ${NODE_IMAGE}
# No package manager, no build tools at runtime: drop npm, npx, corepack and
# the bundled yarn v1 (they are never used and carry their own CVEs).
RUN rm -rf /usr/local/lib/node_modules /usr/local/bin/npm /usr/local/bin/npx \
      /usr/local/bin/corepack /usr/local/bin/yarn /usr/local/bin/yarnpkg /opt/yarn-*
WORKDIR /app
ENV NODE_ENV=production
COPY --from=prod-deps --chown=root:root /app/node_modules ./node_modules
COPY --from=prod-deps --chown=root:root /app/packages ./packages
COPY --from=build --chown=root:root /src/packages/backend/dist/bundle.tar.gz ./
COPY --chown=root:root package.json app-config.yaml app-config.production.yaml app-config.github-app.yaml start.sh ./
# The bundle's tarball carries its build directory's mode (0700); normalise:
# everything readable, nothing writable, by the runtime user.
RUN tar xzf bundle.tar.gz --no-same-owner --no-overwrite-dir && rm bundle.tar.gz \
    && chmod -R a+rX,go-w /app && chmod 0755 /app/start.sh
# Files are owned by root and not writable by the runtime user; the only
# writable path is /tmp (an emptyDir in Kubernetes: scaffolder workspaces).
USER 1000:1000
EXPOSE 7007
ENTRYPOINT ["/app/start.sh"]
