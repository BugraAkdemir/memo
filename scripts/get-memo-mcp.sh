#!/usr/bin/env bash
# Memo MCP — install Memo for use from other agents only (Linux / macOS).
#
#   curl -fsSL https://data.memocpp.com/get-memo-mcp.sh | bash
#
# For people who want Memo's memory, calendar, web search and skills inside
# Claude Code, Codex or Antigravity but not the Memo desktop app
# (docs/MCP.md, docs/plans/PLAN_mcp_server.md §10). Deliberately thin:
#   1. the existing server-only installer puts the backend and the `memo`
#      CLI in place (no Flutter app, no desktop entry), then
#   2. `memo mcp setup` turns the MCP server on and connects the agents it
#      finds (it asks first; MEMO_MCP_SETUP_ARGS="--yes" takes defaults).
# Nothing here runs as root, and installing the desktop app later reuses
# the same ~/.memo data.
#
# NOT PUBLISHED YET: CI does not upload this file (build-linux.yml's R2
# list), and there is no Windows equivalent until a backend-only Windows
# archive exists.
set -euo pipefail

BASE="${MEMO_DOWNLOAD_BASE:-https://data.memocpp.com}"

echo "Memo MCP: installing the Memo backend (no desktop app)…"
curl -fsSL "$BASE/get-memo-server.sh" | bash

MEMO="$HOME/.local/bin/memo"
if [ ! -x "$MEMO" ]; then
    MEMO="$(command -v memo || true)"
fi
if [ -z "$MEMO" ] || [ ! -x "$MEMO" ]; then
    echo "Memo MCP: the memo command was not found after installing; open a new terminal and run: memo mcp setup" >&2
    exit 1
fi

echo
echo "Memo MCP: connecting your agents…"
# shellcheck disable=SC2086 # MEMO_MCP_SETUP_ARGS is a flag list on purpose
"$MEMO" mcp setup ${MEMO_MCP_SETUP_ARGS:-} </dev/tty
