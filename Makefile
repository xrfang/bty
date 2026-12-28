HASH := $(shell git log -n1 --pretty=format:%h)
# 版本号三段 MAJOR.MINOR.PATCH：MAJOR=最近 tag 的 YYMM，MINOR=tag 次段（缺省 0），
# PATCH=tag 之后的提交数；无 tag 时 MAJOR=MINOR=0、PATCH=总提交数。
TAG := $(shell git describe --tags --abbrev=0 --match '[0-9][0-9][0-9][0-9]*' 2>/dev/null)
ifeq ($(TAG),)
MAJOR := 0
MINOR := 0
PATCH := $(shell git rev-list --count HEAD)
else
MAJOR := $(firstword $(subst ., ,$(TAG)))
MINOR := $(or $(word 2,$(subst ., ,$(TAG))),0)
PATCH := $(shell git rev-list --count $(TAG)..HEAD)
endif
VERSION := $(MAJOR).$(MINOR).$(PATCH)
BUILD_ARGS := "-s -w"
BINARY = bty
ARM_BINARY = bty-arm64
NPM_REGISTRY ?= https://registry.npmmirror.com

ifeq ($(MAKECMDGOALS),)
.DEFAULT_GOAL := build
endif

.PHONY: build run dev clean help --frontend --setver

build: clean --frontend --setver ## 编译当前平台版（默认）
	CGO_ENABLED=0 go build -ldflags $(BUILD_ARGS) -o $(BINARY) .

arm: clean --frontend --setver ## 编译ARM版
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -ldflags $(BUILD_ARGS) -o $(ARM_BINARY) .

run: clean frontend --setver ## 编译并运行程序
	CGO_ENABLED=0 go build -ldflags $(BUILD_ARGS) -o $(BINARY) .
	./$(BINARY) serve

dev: ## 运行前端开发服务
	cd frontend && npm run dev

clean: ## 清理编译产物
	rm -f $(BINARY) $(ARM_BINARY)
	find assets/frontend -mindepth 1 ! -name placeholder.txt -exec rm -rf {} + 2>/dev/null || true

help: ## 显示帮助
	@echo "可用命令:"
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-15s\033[0m %s\n", $$1, $$2}'

frontend/node_modules/.package-lock.json: frontend/package.json frontend/package-lock.json
	cd frontend && npm install --registry=$(NPM_REGISTRY)

--frontend: frontend/node_modules/.package-lock.json
	cd frontend && npm run build
	@mkdir -p assets/frontend
	@printf '%s\n' '占位文件：确保未构建前端时 go test ./... 也能通过编译。' > assets/frontend/placeholder.txt

--setver:
	cp internal/verinfo.tpl internal/version.go
	sed -i 's/{VERSION}/$(VERSION)/' internal/version.go
	sed -i 's/{HASH}/$(HASH)/' internal/version.go
