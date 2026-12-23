#!/usr/bin/env bash
# Memo — uninstaller for Linux arm64: cleans up whichever install method(s)
# are actually present on this machine — a curl/get_memo_arm.sh (native)
# install, a Docker install (docker/docker-compose.yml, CasaOS included), or
# both. One script, not two: a Pi being torn down doesn't care which one put
# Memo there, and someone who tried the native install then switched to
# Docker (or vice versa) shouldn't need to know which cleanup script to run.
#
#   curl -fsSL https://data.memocpp.com/uninstall-arm.sh | bash
#   bash uninstall-arm.sh [-y|--yes]   # no questions: saves your memory, then removes Memo
#
# Optionally backs up your memory data (from either source) before removal; when a
# backup fails, nothing is removed.
set -euo pipefail

# ── colours ──────────────────────────────────────────────────────────────────
BOLD="\033[1m"
GREEN="\033[32m"
CYAN="\033[36m"
YELLOW="\033[33m"
RED="\033[31m"
BLUE="\033[34m"
NC="\033[0m"

ASSUME_YES=false
case "${1:-}" in
    -y|--yes) ASSUME_YES=true ;;
    "")       ;;
    *) echo -e "${RED}Unknown argument: $1${NC}" >&2; exit 1 ;;
esac

# clear fails (nonzero exit) when $TERM isn't set - happens any time this
# runs without a real pty (piped curl | bash over some SSH/provisioning
# setups, cron). Under 'set -e' that would kill the WHOLE script right
# here, before anything is downloaded/installed/removed - never let it
# be fatal.
clear 2>/dev/null || true

# ── banner ───────────────────────────────────────────────────────────────────
echo -e "${CYAN}${BOLD}"
echo "  __  __ _____ __  __  ___  "
echo " |  \\/  | ____|  \\/  |/ _ \\ "
echo " | |\\/| |  _| | |\\/| | | | |"
echo " | |  | | |___| |  | | |_| |"
echo " |_|  |_|_____|_|  |_|\\___/ "
echo -e "${NC}"
echo -e "  ${BOLD}Uninstaller (Linux arm64)${NC}"
echo ""

# ── detect what's installed ──────────────────────────────────────────────────
MEMO_HOME="$HOME/.memo"
SERVICE_FILE="$HOME/.config/systemd/user/memo.service"
DOCKER_IMAGE_REF="ghcr.io/bugraakdemir/memo-backend"

# Not using `systemctl --user list-unit-files memo.service` to detect this:
# it exits 0 and just prints an empty listing when the unit doesn't exist —
# there's nothing to check the exit code of. The unit file's own presence on
# disk is the actual signal, and get_memo_arm.sh always writes it to exactly
# this path, so checking that is both simpler and correct.
HAS_NATIVE=false
if [ -d "$MEMO_HOME" ] || [ -f "$HOME/.local/bin/memo" ] || [ -f "$SERVICE_FILE" ]; then
    HAS_NATIVE=true
fi

# Docker detection: a container is matched by which image it was actually
# created from, not by assuming it's named "memo" — docker-compose.yml does
# set container_name: memo, but someone could have renamed it in their own
# copy, and `docker inspect memo` would then either 404 or (worse) match an
# unrelated container that happens to share the name. Checked both ways:
# ancestor filter first (fast, correct for an unrenamed container), name
# fallback second (only trusted if its image also actually matches).
HAS_DOCKER=false
DOCKER_CONTAINER=""
DOCKER_DATA_DIR=""
DOCKER_IMAGE_IDS=""
if command -v docker >/dev/null 2>&1; then
    DOCKER_CONTAINER="$(docker ps -a --filter "ancestor=${DOCKER_IMAGE_REF}" --format '{{.Names}}' 2>/dev/null | head -n1 || true)"
    if [ -z "$DOCKER_CONTAINER" ] && docker inspect memo >/dev/null 2>&1; then
        case "$(docker inspect -f '{{.Config.Image}}' memo 2>/dev/null || true)" in
            *memo-backend*) DOCKER_CONTAINER="memo" ;;
        esac
    fi
    DOCKER_IMAGE_IDS="$(docker images "$DOCKER_IMAGE_REF" -q 2>/dev/null | sort -u || true)"
    if [ -n "$DOCKER_CONTAINER" ] || [ -n "$DOCKER_IMAGE_IDS" ]; then
        HAS_DOCKER=true
    fi
    if [ -n "$DOCKER_CONTAINER" ]; then
        # docker-compose.yml's own /memo mount is a bind mount (a plain host
        # directory, e.g. /DATA/AppData/memo under CasaOS), not a named
        # Docker volume — so once we know the real host path, the container
        # doesn't even need to be running to read or back up its data; it's
        # just files. Discovered rather than assumed, since CasaOS/users can
        # point it at a different host path.
        DOCKER_DATA_DIR="$(docker inspect -f '{{ range .Mounts }}{{ if eq .Destination "/memo" }}{{ .Source }}{{ end }}{{ end }}' "$DOCKER_CONTAINER" 2>/dev/null || true)"
    fi
fi

if ! $HAS_NATIVE && ! $HAS_DOCKER; then
    echo -e "${YELLOW}Memo does not appear to be installed (no curl/get_memo_arm.sh install, no Docker container or image). Nothing to do.${NC}"
    exit 0
fi

echo -e "${BOLD}This will remove:${NC}"
if $HAS_NATIVE; then
    echo -e "  ${RED}▸${NC} The memo.service systemd user service (stopped + disabled first)"
    echo -e "  ${RED}▸${NC} ~/.memo/         (app, config, data, engine binaries)"
    echo -e "  ${RED}▸${NC} ~/.local/bin/memo  (CLI wrapper)"
    echo -e "  ${RED}▸${NC} The PATH line Memo's installer added to your shell files (kept when other programs use it)"
    echo -e "  ${RED}▸${NC} ~/.local/share/applications/memo.desktop  (if present)"
    echo -e "  ${RED}▸${NC} ~/.local/share/icons/hicolor/*/apps/memo.png  (if present)"
fi
if $HAS_DOCKER; then
    [ -n "$DOCKER_CONTAINER" ]  && echo -e "  ${RED}▸${NC} Docker container '${DOCKER_CONTAINER}'"
    [ -n "$DOCKER_IMAGE_IDS" ]  && echo -e "  ${RED}▸${NC} Docker image(s): ${DOCKER_IMAGE_REF} (all tags pulled locally)"
    [ -n "$DOCKER_DATA_DIR" ]   && echo -e "  ${RED}▸${NC} ${DOCKER_DATA_DIR}  (mounted /memo data — asked about separately below, not deleted by default)"
fi
echo ""
if $HAS_NATIVE; then
    echo -e "  ${YELLOW}Note:${NC} if 'loginctl enable-linger' was turned on for this user during"
    echo -e "  install, it's left as-is — it may be relied on by other services besides"
    echo -e "  Memo, so this script doesn't touch it. Disable it yourself if you want to:"
    echo -e "  ${CYAN}sudo loginctl disable-linger $(whoami)${NC}"
    echo ""
fi

# ── memory backup ────────────────────────────────────────────────────────────
# $1 = the "data" folder, $2 = label for the question (so the user can tell which
# install's data they're backing up if, unusually, both are present). 0 = save it.
want_backup() {
    local src_data="$1" label="$2" answer=""
    [ -d "$src_data/memory" ] && [ -n "$(ls -A "$src_data/memory" 2>/dev/null)" ] || return 1
    if $ASSUME_YES; then return 0; fi

    if [ -t 0 ]; then
        echo -ne "${YELLOW}Save ${label} memory data before uninstalling? (yes/no) [yes]: ${NC}"
        read -r answer
    else
        echo -ne "${YELLOW}Save ${label} memory data before uninstalling? (yes/no) [yes]: ${NC}" 2>/dev/null >/dev/tty || true
        read -r answer 2>/dev/null </dev/tty || true
    fi
    case "${answer:-yes}" in
        [Yy]|[Yy][Ee][Ss]) return 0 ;;
        *) return 1 ;;
    esac
}

# save_memory <data folder> <zip file to write> — 0 only when everything is really in the
# backup; the caller removes nothing otherwise. machine.key belongs in it: without that
# file the API keys in providers.json (encrypted at rest, internal/provider/config.go)
# cannot be read again after a reinstall.
save_memory() {
    local data="$1" zipfile="$2" item folder
    local items=()
    umask 077 # the backup holds the chats, and the API keys with the file that opens them
    for item in memory sessions providers.json machine.key; do
        if [ -e "$data/$item" ]; then items+=("$item"); fi
    done
    SAVED_TO="$zipfile"
    if command -v zip >/dev/null 2>&1; then
        (cd "$data" && zip -qr "$zipfile" "${items[@]}") && [ -s "$zipfile" ] && return 0
    elif command -v python3 >/dev/null 2>&1; then
        (cd "$data" && python3 - "$zipfile" "${items[@]}" <<'PY') && [ -s "$zipfile" ] && return 0
import os, sys, zipfile
def stop(err):
    raise err
with zipfile.ZipFile(sys.argv[1], "w", zipfile.ZIP_DEFLATED) as zf:
    for item in sys.argv[2:]:
        if os.path.isfile(item):
            zf.write(item)
            continue
        for root, _, files in os.walk(item, onerror=stop):
            for name in files:
                zf.write(os.path.join(root, name))
PY
    else
        folder="${zipfile%.zip}"
        SAVED_TO="$folder"
        mkdir -p "$folder" && (cd "$data" && cp -R "${items[@]}" "$folder/") && return 0
        rm -rf "$folder"
        return 1
    fi
    rm -f "$zipfile"
    return 1
}

# Nothing has been removed yet when this runs, and nothing will be.
backup_failed() {
    echo -e "\n${RED}${BOLD}Your memory could not be saved to $SAVED_TO, so nothing was removed.${NC}" >&2
    echo -e "Memo was stopped; you can start it again as usual. Free some disk space (or check" >&2
    echo -e "the folder's permissions) and run this again, or answer 'no' when it asks about" >&2
    echo -e "saving your memory." >&2
    exit 1
}

# $1 = the "data" folder, $2 = label
back_up() {
    local src_data="$1" label="$2" d docs_dir=""
    for d in "$HOME/Documents" "$HOME/Belgeler" "$HOME/Documentos" "$HOME/Dokumente"; do
        [ -d "$d" ] && { docs_dir="$d"; break; }
    done
    [ -z "$docs_dir" ] && docs_dir="$HOME"
    echo -e "${BOLD}Saving ${label} memory...${NC}"
    save_memory "$src_data" "$docs_dir/memo-memory-${label}-$(date +%Y%m%d-%H%M%S).zip" || backup_failed
    echo -e "  ${GREEN}Saved: $SAVED_TO${NC}  (keep it private: chats and API keys are in it)"
    echo ""
}

BACKUP_NATIVE=false
BACKUP_DOCKER=false
if $HAS_NATIVE && want_backup "$MEMO_HOME/data" "native"; then BACKUP_NATIVE=true; fi
if $HAS_DOCKER && [ -n "$DOCKER_DATA_DIR" ] && want_backup "$DOCKER_DATA_DIR/data" "docker"; then BACKUP_DOCKER=true; fi

# Data written by the container is very often root-owned on the host (this
# repo's own Dockerfile never drops to a non-root USER), so its backup can
# fail for lack of permission (running this script with sudo helps). A
# Docker data directory is deliberately never auto-deleted below regardless
# of backup outcome (unlike ~/.memo/, which the user owns outright): it's
# usually a bind mount CasaOS itself manages (/DATA/AppData/memo), and this
# script has no reliable way to tell "safe to delete" from "CasaOS still
# expects this path to exist." Removed by hand if wanted, see the closing
# message.

# ── confirm ──────────────────────────────────────────────────────────────────
confirm=""
if $ASSUME_YES; then
    confirm="yes"
elif [ -t 0 ]; then
    echo -ne "${RED}${BOLD}Proceed with uninstall? (yes/no) [no]: ${NC}"
    read -r confirm
else
    echo -ne "${RED}${BOLD}Proceed with uninstall? (yes/no) [no]: ${NC}" 2>/dev/null >/dev/tty || true
    read -r confirm 2>/dev/null </dev/tty || true
fi
case "${confirm:-no}" in
    [Yy]|[Yy][Ee][Ss]) ;;
    *)
        echo -e "\n${YELLOW}Cancelled.${NC}"
        exit 0
        ;;
esac

echo ""

# ── stop Memo, then save the memory ──────────────────────────────────────────
# In this order: a database that is being written to does not make a good backup.
# Nothing is removed until every wanted backup is written.
if $HAS_NATIVE; then
    if command -v systemctl >/dev/null 2>&1 && [ -f "$SERVICE_FILE" ]; then
        systemctl --user stop memo.service >/dev/null 2>&1 || true
    fi
    # In case it was started by hand. Only programs from Memo's own folder.
    for pat in "$MEMO_HOME/memo-backend" "$MEMO_HOME/bin/memo" "$MEMO_HOME/.*llama-server"; do
        pkill -TERM -f "$pat" 2>/dev/null || true
    done
    sleep 1
fi
if $BACKUP_NATIVE; then back_up "$MEMO_HOME/data" "native"; fi
if $BACKUP_DOCKER; then
    docker stop "$DOCKER_CONTAINER" >/dev/null 2>&1 || true
    back_up "$DOCKER_DATA_DIR/data" "docker"
fi

# ── PATH line ────────────────────────────────────────────────────────────────
# Takes back only the exact line the installers write, never another line that happens to
# mention the folder, and only when no other program (pipx, uv, …) lives in there. The
# file as it was stays beside it.
remove_path_lines() {
    local rc sh_line='export PATH="$HOME/.local/bin:$PATH"' fish_line='fish_add_path $HOME/.local/bin'
    local ours=(-e "$sh_line" -e "$sh_line # added by Memo" -e "$fish_line" -e "$fish_line # added by Memo")
    if [ -n "$(ls -A "$HOME/.local/bin" 2>/dev/null)" ]; then
        return 0
    fi
    for rc in "$HOME/.bashrc" "$HOME/.zshrc" "$HOME/.config/fish/config.fish"; do
        if [ -f "$rc" ] && grep -qxF "${ours[@]}" "$rc" && cp -p "$rc" "$rc.before-memo-uninstall"; then
            # Written in place, so a linked dotfile stays a link. grep answers 1 when
            # nothing else was in the file.
            grep -vxF "${ours[@]}" "$rc.before-memo-uninstall" > "$rc" || true
            echo -e "  ${RED}▸${NC} PATH line in $rc (the old file: $rc.before-memo-uninstall)"
        fi
    done
}

# ── remove: native ───────────────────────────────────────────────────────────
if $HAS_NATIVE; then
    echo -e "${BOLD}Removing native install...${NC}"

    # Systemd service first — has to be stopped/disabled before its unit file
    # is deleted, otherwise it'd keep restarting itself (Restart=on-failure)
    # against a memo-backend binary that's about to be rm -rf'd out from
    # under it.
    if command -v systemctl >/dev/null 2>&1; then
        echo -e "  ${RED}▸${NC} systemd service"
        systemctl --user stop memo.service >/dev/null 2>&1 || true
        systemctl --user disable memo.service >/dev/null 2>&1 || true
        rm -f "$SERVICE_FILE"
        systemctl --user daemon-reload >/dev/null 2>&1 || true
        systemctl --user reset-failed memo.service >/dev/null 2>&1 || true
    fi

    echo -e "  ${RED}▸${NC} ~/.memo/"
    rm -rf "$MEMO_HOME"

    echo -e "  ${RED}▸${NC} CLI wrapper"
    rm -f "$HOME/.local/bin/memo"

    echo -e "  ${RED}▸${NC} App menu entry (if any)"
    rm -f "$HOME/.local/share/applications/memo.desktop"

    echo -e "  ${RED}▸${NC} Icons (if any)"
    rm -f "$HOME/.local/share/icons/hicolor/"*"/apps/memo.png" 2>/dev/null || true

    remove_path_lines

    command -v update-desktop-database >/dev/null 2>&1 && \
        update-desktop-database "$HOME/.local/share/applications" 2>/dev/null || true
fi

# ── remove: Docker ───────────────────────────────────────────────────────────
if $HAS_DOCKER; then
    echo -e "${BOLD}Removing Docker install...${NC}"

    if [ -n "$DOCKER_CONTAINER" ]; then
        echo -e "  ${RED}▸${NC} Container '$DOCKER_CONTAINER'"
        if ! docker rm -f "$DOCKER_CONTAINER" >/dev/null 2>&1; then
            echo -e "    ${YELLOW}⚠${NC}  Couldn't remove it — permission denied? Try: ${CYAN}sudo docker rm -f $DOCKER_CONTAINER${NC}"
        fi
    fi

    if [ -n "$DOCKER_IMAGE_IDS" ]; then
        echo -e "  ${RED}▸${NC} Image(s): $DOCKER_IMAGE_REF"
        # shellcheck disable=SC2086
        if ! docker rmi $DOCKER_IMAGE_IDS >/dev/null 2>&1; then
            echo -e "    ${YELLOW}⚠${NC}  Couldn't remove one or more — still referenced by another container/tag? Try: ${CYAN}docker rmi -f $DOCKER_IMAGE_REF${NC}"
        fi
    fi

    if [ -n "$DOCKER_DATA_DIR" ]; then
        echo -e "  ${YELLOW}i${NC}  Data left in place: $DOCKER_DATA_DIR"
        echo -e "     (bind-mounted, likely CasaOS-managed — not auto-deleted. Remove it"
        echo -e "     yourself if you're sure: ${CYAN}rm -rf \"$DOCKER_DATA_DIR\"${NC} — may need sudo.)"
    fi
fi

# ── done ─────────────────────────────────────────────────────────────────────
echo ""
echo -e "${GREEN}${BOLD}  Memo has been uninstalled.${NC}"
echo ""
echo -e "  ${BOLD}Guide:${NC}  ${BLUE}https://memocpp.com/guide${NC}"
echo ""
echo -e "  ${BOLD}Thank you for using Memo. See you again!${NC}"
