# MusicGo 常用命令。需要 Go 和 Bun；发布与部署测试另需 Python 3。
export CGO_ENABLED = 0

VERSION ?=

.PHONY: build server mcp web run test test-go test-web test-deploy lint notices release

build: server mcp web

server:
	cd server && go build -trimpath -o ../bin/musicgo ./cmd/musicgo

mcp:
	cd mcp && go build -trimpath -o ../bin/musicgo-mcp ./cmd/musicgo-mcp

web: web/node_modules
	cd web && bun run build

web/node_modules: web/package.json web/bun.lock
	cd web && bun install --frozen-lockfile
	@touch $@

# 在 http://127.0.0.1:8870 运行，数据放在仓库根目录的 musicgo.db
run: server web
	MUSICGO_WEB_DIST=web/dist bin/musicgo serve --db musicgo.db

test: test-go test-web

# mcp/e2e 会编译并启动真实的服务端
test-go:
	cd server && go test ./...
	cd mcp && go test ./...

test-web: web/node_modules
	cd web && bun test

# 在临时目录里跑备份、恢复、升级、回滚；构建的是已提交的代码
test-deploy:
	deploy/tests/static.sh
	deploy/tests/integration.sh

lint: web/node_modules
	@files="$$(gofmt -l server mcp)"; test -z "$$files" || { echo "需要 gofmt：$$files"; exit 1; }
	cd server && go vet ./...
	cd mcp && go vet ./...
	cd web && bun run typecheck && bun run lint

# 依赖变化后重新生成 third_party/
notices: web/node_modules
	python3 scripts/notices.py

# make release VERSION=v1.0.0：从当前提交构建，输出到 release/v1.0.0
release:
	@test -n "$(VERSION)" || { echo '用法：make release VERSION=v1.0.0' >&2; exit 2; }
	deploy/scripts/build-release.sh --version "$(VERSION)" --output "$(CURDIR)/release/$(VERSION)"
