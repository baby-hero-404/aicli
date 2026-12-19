.DEFAULT_GOAL := help

.PHONY: run example example-build help verify test test-docker lint tidy mod upgrade image-base lint-docker web-install web-lint web-test web-build web-verify web-example tools

help: ## Hiển thị danh sách target
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | sort | \
		awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-15s\033[0m %s\n", $$1, $$2}'

test: ## Chạy test suite với race detector và coverage
	go test ./... -race -cover

verify: lint test web-verify web-example ## Chạy lint và test cho Go và web (cổng kiểm tra trước khi hoàn tất)

lint: ## Kiểm tra format (fail nếu có file chưa gofmt) và chạy go vet
	@test -z "$$(gofmt -l .)" || { gofmt -l .; echo "gofmt: các file trên chưa được format"; exit 1; }
	go vet ./...

tidy: ## Dọn dẹp go.mod và go.sum
	go mod tidy

mod: upgrade ## Cập nhật toàn bộ dependency lên bản mới nhất (alias của upgrade)

upgrade: ## Nâng cấp dependency lên bản mới nhất và chạy test kiểm tra
	go get -u $$(go list ./...)
	go mod tidy
	$(MAKE) test

test-docker: ## Chạy Docker integration test
	AICLI_DOCKER_TESTS=1 go test ./... -race -count=1 -run "Docker|^TestRuntime" -v

# ---- Reference base image (agent CLIs + non-root agent user). Build your own runtime images FROM it. ----
IMAGE_OWNER := aicli
BUILD_ARGS := --build-arg USER_UID=$(shell id -u) --build-arg USER_GID=$(shell id -g)

image-base: ## Build aicli/base
	docker build $(BUILD_ARGS) -t $(IMAGE_OWNER)/base:latest docker/base

lint-docker: ## Lint the Dockerfile with BuildKit's checks
	docker buildx build --check docker/base

# ---- web/: @aicli/ui (API client + React components), pnpm ----
web-install: ## Cài dependency của web/ (đúng lockfile, chặn script cài đặt)
	cd web && pnpm install --frozen-lockfile --ignore-scripts

web-lint: web-install ## Typecheck và eslint cho web/
	cd web && pnpm run typecheck && pnpm run lint

web-test: web-install ## Chạy test của web/
	cd web && pnpm run test

web-build: web-install ## Build web/ rồi kiểm tra dist, exports (publint, attw)
	cd web && pnpm run build

web-verify: web-lint web-test web-build ## Toàn bộ kiểm tra của web/

web-example: web-build ## Build examples/web (Vite + React) với @aicli/ui vừa build, để biết ví dụ không bị hỏng
	cd examples/web && pnpm install --frozen-lockfile --ignore-scripts && pnpm run build

example-build: tools web-example ## Build the Go server, UI and all three CLI commands
	go build -o bin/aicli-example ./examples/go-server

# `make run` builds everything and serves the UI at http://127.0.0.1:$(PORT) with simulated CLI
# output. `make run REAL=1` uses Docker and the accounts in $(ACCOUNT_STORE) instead (it runs real
# CLIs with your logins, so it spends quota); set AICLI_ACCOUNT_PASSPHRASE_FILE if the store is encrypted.
PORT ?= 8799
ACCOUNT_STORE ?= $(HOME)/.aicli/accounts
run: example-build ## Build and run the example UI (demo; REAL=1 for Docker and real accounts)
ifdef REAL
	./bin/aicli-example -web -addr 127.0.0.1:$(PORT) -account-store $(ACCOUNT_STORE) -profiles antigravity,claude_code,openai_codex
else
	./bin/aicli-example -demo -web -addr 127.0.0.1:$(PORT)
endif

example: run ## Alias of run

# ---- Host-installed CLIs (package toolchain) ----
tools: ## Build the aicli-tools, aicli-run and aicli-auth commands into bin/
	go build -o bin/aicli-tools ./cmd/aicli-tools
	go build -o bin/aicli-run ./cmd/aicli-run
	go build -o bin/aicli-auth ./cmd/aicli-auth
