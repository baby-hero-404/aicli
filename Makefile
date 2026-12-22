.DEFAULT_GOAL := help

IMAGE_OWNER := aicli
BUILD_ARGS := --build-arg USER_UID=$(shell id -u) --build-arg USER_GID=$(shell id -g)

.PHONY: run try try-image try-clean example example-build help verify test test-docker lint tidy mod upgrade image-base lint-docker web-install web-lint web-test web-build web-verify web-example tools

help: ## Hiển thị danh sách target
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | sort | \
		awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-15s\033[0m %s\n", $$1, $$2}'

test: ## Chạy test suite với race detector và coverage
	go test ./... -race -cover

verify: lint test web-verify web-example ## Chạy lint và test cho Go và web (cổng kiểm tra trước khi hoàn tất)

lint: ## Kiểm tra format (fail nếu có file chưa gofmt) và chạy go vet
	@out="$$(find . \( -name vendor -o -name node_modules \) -prune -o -name '*.go' -exec gofmt -l {} +)"; \
	test -z "$$out" || { echo "$$out"; echo "gofmt: các file trên chưa được format"; exit 1; }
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

# Two ways to use the example UI (both go through aicli.Client):
#   make run   simulated CLI output, no Docker, no login
#   make try   real CLIs in Docker. Starts with no account: sign in from the page (Accounts), then
#              return to Chat. It uses your logins and spends their quota. Everything is kept in
#              $(TRY_DIR), so the logins are still there next time; `make try-clean` deletes it.
#              With the current pinned image: conversations run on providers listed in ROUTING
#              (claude 2.1.348, codex 0.177.3; agy 1.6.1 has no recorded list yet); Ask supports
#              Claude only (codex 0.177.3 and agy have no recorded no-tools check).
# Options: PORT=N; for `make try` also IMAGE=NAME (default: built from docker/base on first use),
# ACCOUNT_STORE=DIR (for example ~/.aicli/v2/accounts, the accounts of aicli-auth) and
# ROUTING=FILE (JSON with static_models and model_rules; default: examples/go-server/routing.example.json).
PORT ?= 8799
ROUTING ?= examples/go-server/routing.example.json
# Not under $HOME: the sandbox refuses to mount CLI sessions from there.
TRY_DIR := /var/tmp/aicli-try-$(shell id -u)
ACCOUNT_STORE ?= $(TRY_DIR)/accounts
base_arg = $(shell sed -n 's/^ARG $(1)=//p' docker/base/Dockerfile)
TRY_IMAGE := $(IMAGE_OWNER)/base:claude$(call base_arg,CLAUDE_CODE_VERSION)-codex$(call base_arg,CODEX_VERSION)-agy$(call base_arg,AGY_VERSION)-uid$(shell id -u)
IMAGE ?= $(TRY_IMAGE)

run: example-build ## Example UI with simulated CLIs via aicli.Client (no Docker, no login)
	@echo "Open http://127.0.0.1:$(PORT)"
	./bin/aicli-example -demo -web -addr 127.0.0.1:$(PORT)

try: try-image example-build ## Example UI with real CLIs via aicli.Client (needs Docker, spends quota)
	@install -d -m 700 $(TRY_DIR)
	@echo "Open http://127.0.0.1:$(PORT)  (logins: $(ACCOUNT_STORE), routing: $(ROUTING))"
	./bin/aicli-example -web -addr 127.0.0.1:$(PORT) -data $(TRY_DIR)/data -account-store $(ACCOUNT_STORE) \
		-image '$(IMAGE)' -routing '$(ROUTING)' -profiles claude_code,openai_codex,antigravity

try-image: ## Build the image `make try` uses, unless it is there
	@docker info >/dev/null 2>&1 || { echo "Docker is not running, or you may not use it."; exit 1; }
	@docker image inspect '$(IMAGE)' >/dev/null 2>&1 || { \
		test '$(IMAGE)' = '$(TRY_IMAGE)' || { echo "There is no Docker image $(IMAGE)."; exit 1; }; \
		echo "Building $(IMAGE) (first time only)"; docker build $(BUILD_ARGS) -t '$(IMAGE)' docker/base; }

try-clean: ## Delete the logins, sessions and workspaces of `make try`
	rm -rf -- /var/tmp/aicli-try-$(shell id -u)

example: run ## Alias of run

# ---- Host-installed CLIs (package toolchain) ----
tools: ## Build the aicli-tools, aicli-run and aicli-auth commands into bin/
	go build -o bin/aicli-tools ./cmd/aicli-tools
	go build -o bin/aicli-run ./cmd/aicli-run
	go build -o bin/aicli-auth ./cmd/aicli-auth
