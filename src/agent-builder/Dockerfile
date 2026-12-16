# The agent-builder MCP server (Agent Onboarding ticket 09). It imports the
# agentspec packages, so the build context is src/:
#   docker build -f src/agent-builder/Dockerfile src
# scripts/agent-builder-build.sh builds and pushes it. The base image is
# pinned by digest. The result is one static binary and the CA bundle on
# scratch: no shell, no package manager, uid 65532.
FROM golang:1.27.3-alpine@sha256:b8c9b82affbbb82a020bbcf998dad2ba9516944ac7e883524642a481a9505e9c AS build
WORKDIR /src
COPY agentspec/go.mod agentspec/go.sum agentspec/
COPY agent-builder/go.mod agent-builder/go.sum agent-builder/
RUN cd agent-builder && go mod download
COPY agentspec/ agentspec/
COPY agent-builder/ agent-builder/
RUN cd agent-builder && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/agent-builder . \
 && test -s /etc/ssl/certs/ca-certificates.crt

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /out/agent-builder /agent-builder
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/agent-builder"]
