# The Dispatcher. Build context is this directory:
#   docker build -t factory-dispatcher src/factory-dispatcher
# Base images are pinned by digest. The runtime needs git, which the GitHub
# adapter uses to read and push Coder bundles; nothing else.
FROM golang:1.27.3-alpine@sha256:b8c9b82affbbb82a020bbcf998dad2ba9516944ac7e883524642a481a9505e9c AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -o /out/factory-dispatcher ./cmd/factory-dispatcher

FROM alpine:3.22@sha256:2e0b81d60597f449baa56dc25d355367869d2dca4cd57e866f1e2b52af3eb55f
RUN apk add --no-cache git ca-certificates && adduser -D -u 10001 dispatcher \
 && mkdir -p /var/cache/factory && chown dispatcher /var/cache/factory
COPY --from=build /out/factory-dispatcher /usr/local/bin/factory-dispatcher
USER 10001
ENV GIT_CACHE_DIR=/var/cache/factory
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/factory-dispatcher"]
