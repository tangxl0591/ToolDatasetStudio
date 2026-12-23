# ToolDatasetStudio Makefile
# 构建顺序：先构建前端（web/dist），再编译后端（embed 前端产物）。

BINARY := tool-dataset-studio
GO ?= go
NPM ?= npm

.PHONY: all build build-server web run dev-web clean

all: build

## build: 构建前端 + 后端，产出单二进制 ./tool-dataset-studio
build: web build-server

## web: 安装前端依赖并构建到 web/dist
web:
	cd web && $(NPM) install && $(NPM) run build

## build-server: 仅编译后端（要求 web/dist 已存在，仓库内含占位页）
build-server:
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags="-s -w" -o $(BINARY) ./cmd/server

## run: 构建并运行（默认 http://127.0.0.1:8080）
run: build
	./$(BINARY)

## dev-web: 前端开发服务器（http://127.0.0.1:5173，需另行启动后端）
dev-web:
	cd web && $(NPM) install && $(NPM) run dev

## clean: 删除二进制与前端构建产物，恢复 dist 占位页
clean:
	rm -f $(BINARY)
	rm -rf web/dist
	mkdir -p web/dist
	printf '%s\n' '<!doctype html>' '<html lang="zh-CN"><head><meta charset="UTF-8" /><title>ToolDatasetStudio</title></head>' '<body><p>前端尚未构建。请先执行 <code>make build</code>。</p></body></html>' > web/dist/index.html
