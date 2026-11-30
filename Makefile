# PoskillRMM build helpers
TARGETS := linux/amd64 linux/arm64 linux/arm linux/386 windows/amd64 windows/arm64 windows/386 darwin/amd64 darwin/arm64 freebsd/amd64
export CGO_ENABLED=0

.PHONY: all server agent agents test docker clean

all: server agents

server:
	go build -trimpath -ldflags "-s -w" -o dist/poskill-server ./cmd/rmm-server

agent:
	go build -trimpath -ldflags "-s -w" -o dist/poskill-agent ./cmd/rmm-agent

# Full-feature agents for every platform (used as the server's prebuilt fallback)
agents:
	@mkdir -p dist/agents
	@for t in $(TARGETS); do \
	  os=$${t%/*}; arch=$${t#*/}; ext=""; [ "$$os" = windows ] && ext=".exe"; \
	  echo "building agent $$os/$$arch"; \
	  GOOS=$$os GOARCH=$$arch GOARM=7 go build -trimpath -ldflags "-s -w" -o dist/agents/poskill-agent-$$os-$$arch$$ext ./cmd/rmm-agent || exit 1; \
	done

test:
	go vet ./...
	go test ./...

docker:
	docker build -t poskillrmm:latest .

clean:
	rm -rf dist
