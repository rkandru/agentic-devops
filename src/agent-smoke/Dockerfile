# The agents' post-sync smoke check (charts/kagent-agent smoke Jobs). Build
# context is this directory; scripts/agent-smoke-build.sh builds and pushes it.
# The base image is pinned by digest. The result is one static binary and the
# CA bundle on scratch: no shell, no package manager, uid 65532.
FROM golang:1.27.3-alpine@sha256:b8c9b82affbbb82a020bbcf998dad2ba9516944ac7e883524642a481a9505e9c AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/agent-smoke . \
 && test -s /etc/ssl/certs/ca-certificates.crt

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /out/agent-smoke /agent-smoke
USER 65532:65532
ENTRYPOINT ["/agent-smoke"]
