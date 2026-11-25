# LEAP 构建脚本
#
# 前端产物 embed 进 Go 二进制，因此构建顺序为：web → go
#
# 环境准备（Go 不在系统路径时）：
#   export PATH="$HOME/.local/go1.23/bin:$PATH"
#   export GOPROXY=https://goproxy.cn,direct
#   export GOSUMDB="sum.golang.org https://goproxy.cn/sumdb/sum.golang.org"

SHELL := /bin/bash
VERSION := $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)

# 目标平台（可覆盖）：make build PLATFORM=linux/amd64
PLATFORM ?= $(shell go env GOOS)/$(shell go env GOARCH)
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

## 构建二进制（自动先构建前端）
.PHONY: build
build: web
	go build -trimpath -ldflags "$(LDFLAGS)" -o dist/$(BINARY) ./cmd/bench

## 仅构建当前平台到 dist/
.PHONY: build-local
build-local: web
	go build -trimpath -ldflags "$(LDFLAGS)" -o dist/bench ./cmd/bench

## 交叉编译到 dist/（默认 linux/amd64 + linux/arm64 + darwin/arm64）
.PHONY: release
release: web
	@for p in linux/amd64 linux/arm64 darwin/arm64; do \
		out=dist/bench-$$(echo $$p | tr / -); \
		echo "building $$out"; \
		GOOS=$${p%/*} GOARCH=$${p#*/} go build -trimpath -ldflags "$(LDFLAGS)" -o $$out ./cmd/bench || exit 1; \
	done
	@ls -la dist/

## 运行测试
.PHONY: test
test:
	go test ./... -count=1

## 测试 + 竞态检测
.PHONY: test-race
test-race:
	go test ./... -race -count=1

## 覆盖率
.PHONY: cover
cover:
	go test ./... -coverprofile=coverage.out -count=1
	go tool cover -func=coverage.out | tail -20

## 静态检查
.PHONY: vet
vet:
	go vet ./...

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
