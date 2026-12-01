# ---- build stage ----
FROM golang:1.26-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ENV CGO_ENABLED=0
RUN go build -trimpath -ldflags "-s -w" -o /out/poskill-server ./cmd/rmm-server
# Prebuilt full-feature agents (fallback when the toolchain is removed) - this
# also warms the Go build cache so custom agent builds take seconds.
RUN set -e; mkdir -p /out/agents; \
    for t in linux/amd64 linux/arm64 linux/arm linux/386 windows/amd64 windows/arm64 windows/386 darwin/amd64 darwin/arm64 freebsd/amd64; do \
      os=${t%/*}; arch=${t#*/}; ext=""; [ "$os" = windows ] && ext=".exe"; \
      GOOS=$os GOARCH=$arch GOARM=7 go build -trimpath -ldflags "-s -w" -o /out/agents/poskill-agent-$os-$arch$ext ./cmd/rmm-agent; \
    done

# ---- runtime ----
# The runtime keeps the Go toolchain so the server can compile agents tailored
# to each enrollment token's feature set and OS/arch (no internet needed).
FROM golang:1.26-bookworm
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates tzdata ipmitool osslsigncode && rm -rf /var/lib/apt/lists/*
WORKDIR /app
COPY --from=build /go/pkg/mod /go/pkg/mod
COPY --from=build /root/.cache/go-build /root/.cache/go-build
COPY --from=build /src /app/src
COPY --from=build /out/agents /app/agents
COPY --from=build /out/poskill-server /app/poskill-server
ENV RMM_DATA_DIR=/data \
    RMM_AGENT_SRC=/app/src \
    RMM_AGENT_PREBUILT=/app/agents \
    GOTOOLCHAIN=local \
    GOPROXY=off \
    GOFLAGS=-mod=readonly \
    CGO_ENABLED=0
VOLUME /data
EXPOSE 443 80
ENTRYPOINT ["/app/poskill-server"]
