# LEAP 构建脚本
#
# 前端产物 embed 进 Go 二进制，因此构建顺序为：web → go
#
# 环境准备（Go 不在系统路径时）：
#   export PATH="$HOME/.local/go1.23/bin:$PATH"
#   export GOPROXY=https://goproxy.cn,direct
#   export GOSUMDB="sum.golang.org https://goproxy.cn/sumdb/sum.golang.org"

SHELL := /bin/bash
GO ?= go
VERSION := $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)
DIST := dist
# 发布包固定只输出这三个二进制，外加 SHA256SUMS；不再生成 tar.gz。
RELEASE_BINS := bench-linux-amd64 bench-linux-arm64 bench-darwin-arm64

# 目标平台（可覆盖）：make build PLATFORM=linux/amd64
PLATFORM ?= $(shell $(GO) env GOOS)/$(shell $(GO) env GOARCH)
BINARY  := bench-$(subst /,-,$(PLATFORM))

export CGO_ENABLED := 0

.PHONY: all
all: build

.PHONY: deps
deps:
	cd web && npm install --no-audit --no-fund

## 构建前端产物（embed 到 internal/webui/dist）
.PHONY: web
web:
	cd web && npm run build

## 开发构建当前平台到 dist/（不是发布包）
.PHONY: build
build: web
	$(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $(DIST)/$(BINARY) ./cmd/bench

## 仅构建当前平台到 dist/（不是发布包）
.PHONY: build-local
build-local: web
	$(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $(DIST)/bench ./cmd/bench

## 发布打包：清理 dist/，只生成 3 个二进制 + SHA256SUMS（不生成 tar.gz）
.PHONY: release
release: web
	rm -rf $(DIST)
	mkdir -p $(DIST)
	@for p in linux/amd64 linux/arm64 darwin/arm64; do \
		out=$(DIST)/bench-$$(echo $$p | tr / -); \
		echo "building $$out"; \
		GOOS=$${p%/*} GOARCH=$${p#*/} $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $$out ./cmd/bench || exit 1; \
	done
	@cd $(DIST) && if command -v shasum >/dev/null 2>&1; then \
		shasum -a 256 $(RELEASE_BINS) > SHA256SUMS; \
	else \
		sha256sum $(RELEASE_BINS) > SHA256SUMS; \
	fi
	@ls -lh $(DIST)

## 运行测试
.PHONY: test
test:
	$(GO) test ./... -count=1

## 测试 + 竞态检测
.PHONY: test-race
test-race:
	$(GO) test ./... -race -count=1

## 覆盖率
.PHONY: cover
cover:
	$(GO) test ./... -coverprofile=coverage.out -count=1
	$(GO) tool cover -func=coverage.out | tail -20

## 静态检查
.PHONY: vet
vet:
	$(GO) vet ./...

## 格式化
.PHONY: fmt
fmt:
	gofmt -l -w ./cmd ./internal

.PHONY: clean
clean:
	rm -rf dist coverage.out web/dist internal/webui/dist

.PHONY: help
help:
	@grep -E '^##|^[a-z-]+:' Makefile | sed 's/^## /  /'
