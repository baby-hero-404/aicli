# syntax=docker/dockerfile:1.7
#
# aicli base image: the foundation every runtime image builds on.
# Contains the agent CLIs (Claude Code, Codex, Antigravity), common build tools and a
# non-root "agent" user whose home is /home/agent (sandbox.HomeDir).
#
# Build:  make image-base   (or: docker build -t aicli/base:latest docker/base)

# Official Node.js image, pinned by digest for reproducible builds (the CLIs need Node 22+).
# Refresh the tag and digest periodically to pick up security fixes.
ARG NODE_IMAGE=node:24-bookworm-slim@sha256:a5f4366e834695d5f363b920c104953a535d3a9864d1bdf74566a0ebe01daee5
FROM ${NODE_IMAGE}

# Agent CLI versions are pinned: a surprise upgrade must never change behavior silently.
ARG CLAUDE_CODE_VERSION=2.1.348
ARG CODEX_VERSION=0.177.3
# UID/GID of the agent user. Match the host user that owns bind-mounted workspaces to avoid
# permission errors (the Makefile passes the invoking user's IDs).
ARG USER_UID=1000
ARG USER_GID=1000
# Antigravity CLI (agy). Its official installer (antigravity.google/cli/install.sh) only reads a
# release manifest, downloads one tarball and checks its SHA-512, so the build does those steps
# itself with the values pinned here instead of running the script. To upgrade, read
# https://antigravity-cli-auto-updater-974169037036.us-central1.run.app/manifests/linux_<amd64|arm64>.json
# and copy version, url and sha512.
ARG AGY_VERSION=1.6.1
ARG AGY_URL_AMD64=https://storage.googleapis.com/antigravity-public/antigravity-cli/1.6.1-5833254750781440/linux-x64/cli_linux_x64.tar.gz
ARG AGY_SHA512_AMD64=30b9f46b8d3574f6b264ea4599d98ef026e32b46e0bcb1605221d8e2796968adf7ab5e5fafefde73719bca5fc3cc481fdc2716061d0463c76961533e3ebcf2c0
ARG AGY_URL_ARM64=https://storage.googleapis.com/antigravity-public/antigravity-cli/1.6.1-5833254750781440/linux-arm/cli_linux_arm64.tar.gz
ARG AGY_SHA512_ARM64=285b61051acd1d6ff45caf837e7ec8c967fd19ebaae3f9f497f1e1518d90c7eed0cff59a5d210d59f52488655868e405f4fef4cd3d9c9908cd7288edf75cd474
# Set by BuildKit to the platform being built (amd64, arm64).
ARG TARGETARCH

LABEL org.opencontainers.image.title="aicli-base" \
      org.opencontainers.image.description="Base sandbox image for AI coding CLIs" \
      org.opencontainers.image.source="https://github.com/baby-hero-404/aicli"

ENV DEBIAN_FRONTEND=noninteractive

RUN --mount=type=cache,target=/var/cache/apt,sharing=locked \
    --mount=type=cache,target=/var/lib/apt,sharing=locked \
    rm -f /etc/apt/apt.conf.d/docker-clean \
    && apt-get update \
    && apt-get install -y --no-install-recommends \
        bash \
        ca-certificates \
        curl \
        git \
        make \
        patch \
        tini \
    && rm -rf /var/lib/apt/lists/*

RUN --mount=type=cache,target=/root/.npm \
    npm install -g --no-audit --no-fund \
        "@anthropic-ai/claude-code@${CLAUDE_CODE_VERSION}" \
        "@openai/codex@${CODEX_VERSION}"

# The official node image already owns UID/GID 1000 as user "node"; replace it with "agent".
RUN if getent passwd node >/dev/null; then userdel -r node; fi \
    && if getent group node >/dev/null; then groupdel node; fi \
    && groupadd --gid "${USER_GID}" agent \
    && useradd --uid "${USER_UID}" --gid "${USER_GID}" --create-home --shell /bin/bash agent

# agy updates itself in the background by default; a sandbox must keep the pinned version.
ENV AGY_CLI_DISABLE_AUTO_UPDATE=1

RUN set -eu; \
    case "${TARGETARCH:-amd64}" in \
        amd64) url="${AGY_URL_AMD64}"; sum="${AGY_SHA512_AMD64}" ;; \
        arm64) url="${AGY_URL_ARM64}"; sum="${AGY_SHA512_ARM64}" ;; \
        *) echo "agy: unsupported architecture ${TARGETARCH}" >&2; exit 1 ;; \
    esac; \
    tmp="$(mktemp -d)"; \
    curl -fsSL -o "$tmp/agy.tgz" "$url"; \
    echo "$sum  $tmp/agy.tgz" | sha512sum -c -; \
    tar -xzf "$tmp/agy.tgz" -C "$tmp" antigravity; \
    install -m 0755 "$tmp/antigravity" /usr/local/bin/agy; \
    test "$(HOME="$tmp" agy --version)" = "${AGY_VERSION}"; \
    rm -rf "$tmp"

WORKDIR /workspace
USER agent
ENV HOME=/home/agent

# tini reaps zombie processes and forwards signals; long agent runs spawn many children.
ENTRYPOINT ["/usr/bin/tini", "--"]
CMD ["bash"]
