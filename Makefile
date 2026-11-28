# 常用命令（Windows 上用 Git Bash / WSL 均可）
BIN     := portal
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: run build test vet fmt image up logs

run:   ## 本地跑（需要先准备 data/sites.json；前端需先 make web）
	go run ./cmd/portal -listen 127.0.0.1:9000 -data ./data -admin-token dev

web:
	cd web && npm ci --no-audit --no-fund && npm run build

build: web
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o $(BIN).exe ./cmd/portal

test:
	go test ./...

vet:
	go vet ./...

fmt:
	gofmt -l -w .

image:
	docker build -t intranet-portal:$(VERSION) --build-arg VERSION=$(VERSION) .

smoke:
	bash scripts/smoke.sh

up:
	docker compose up -d --build

logs:
	docker compose logs -f --tail=100
