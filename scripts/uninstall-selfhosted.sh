#!/usr/bin/env bash
# Memo — self-hosted SERVER uninstaller (no desktop app).
#
#   curl -fsSL https://data.memocpp.com/uninstall-selfhosted.sh | bash
#   bash uninstall-selfhosted.sh [-y|--yes]   # no questions: saves the data, then removes Memo
#
# Removes everything the self-hosted installer (get-memo-server.sh /
# get-memo-server-beta.sh) puts on the machine:
#   • the systemd --user memo.service unit (if `memo service install` was
#     used) — leaves the machine with no auto-started backend,
#   • every running Memo process started from $MEMO_HOME (manual
#     `memo --headless` runs included),
#   • ~/.memo/ itself (backend, CLI, config, ALL data — memory, sessions,
#     models, skills, WhatsApp store),
#   • the ~/.local/bin/memo PATH wrapper,
#   • the PATH line the installer appended to shell rc files, unless other
#     programs live in ~/.local/bin.
# Optionally backs up memory + sessions first (same as uninstall.sh; when the
# backup fails, nothing is removed). Desktop-app leftovers (menu entry, icons, Flutter prefs)
# are also cleaned in case a desktop install ever shared this $MEMO_HOME.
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

MEMO_HOME="${MEMO_HOME:-$HOME/.memo}"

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
echo -e "${BOLD}  Self-hosted server uninstaller${NC}"
echo ""

# ── check install ────────────────────────────────────────────────────────────
UNIT_FILE="$HOME/.config/systemd/user/memo.service"
if [ ! -d "$MEMO_HOME" ] && [ ! -f "$HOME/.local/bin/memo" ] && [ ! -f "$UNIT_FILE" ]; then
    echo -e "${YELLOW}No self-hosted Memo server install found. Nothing to do.${NC}"
    exit 0
fi

echo -e "${BOLD}This will remove:${NC}"
echo -e "  ${RED}▸${NC} $MEMO_HOME/          (backend, CLI, config, ALL data, engine binaries)"
echo -e "  ${RED}▸${NC} ~/.local/bin/memo    (PATH wrapper)"
if [ -f "$UNIT_FILE" ]; then
    echo -e "  ${RED}▸${NC} $UNIT_FILE  (systemd --user service — stops & disables it)"
fi
echo -e "  ${RED}▸${NC} The PATH line Memo's installer added to your shell files (kept when other programs use it)"
echo -e "  ${RED}▸${NC} desktop leftovers (app-menu entry, icons, Flutter prefs)"
echo ""

# ── memory backup ────────────────────────────────────────────────────────────
HAS_MEMORY=false
if [ -d "$MEMO_HOME/data/memory" ] && [ -n "$(ls -A "$MEMO_HOME/data/memory" 2>/dev/null)" ]; then
    HAS_MEMORY=true
fi

DO_BACKUP=false
if $HAS_MEMORY; then
    answer=""
    if $ASSUME_YES; then
        answer="yes"
    elif [ -t 0 ]; then
        echo -ne "${YELLOW}Save your memory data before uninstalling? (yes/no) [yes]: ${NC}"
        read -r answer
    else
        echo -ne "${YELLOW}Save your memory data before uninstalling? (yes/no) [yes]: ${NC}" 2>/dev/null >/dev/tty || true
        read -r answer 2>/dev/null </dev/tty || true
    fi
    case "${answer:-yes}" in
        [Yy]|[Yy][Ee][Ss]) DO_BACKUP=true ;;
        *)                  DO_BACKUP=false ;;
    esac
fi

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

# ── confirm ──────────────────────────────────────────────────────────────────
if ! $ASSUME_YES; then
    if [ -t 0 ]; then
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
fi

echo ""

# Stopped first, removed only once the data is safe.
if command -v systemctl >/dev/null 2>&1 && [ -f "$UNIT_FILE" ]; then
    systemctl --user stop memo.service >/dev/null 2>&1 || true
fi

# ── kill running processes started from $MEMO_HOME ──────────────────────────
# Scoped to the actual executable paths on purpose: `memo --headless`
# (RPi-style manual runs), the $MEMO_HOME/binaries engine servers, and the
# CLI all run from these paths. No bare "memo" or whole-$MEMO_HOME pattern
# — something unrelated (e.g. the "memos" notes app) must never be caught,
# and this script's own invoking shell must not match itself.
echo -e "${BOLD}Stopping running Memo processes...${NC}"
for pat in "$MEMO_HOME/memo-backend" "$MEMO_HOME/bin/memo" "$MEMO_HOME/binaries" "$MEMO_HOME/memo"; do
    pkill -TERM -f "$pat" 2>/dev/null || true
done
sleep 1
for pat in "$MEMO_HOME/memo-backend" "$MEMO_HOME/bin/memo" "$MEMO_HOME/binaries" "$MEMO_HOME/memo"; do
    pkill -KILL -f "$pat" 2>/dev/null || true
done
echo -e "  ${GREEN}▸${NC} Processes stopped."

# ── save the data ────────────────────────────────────────────────────────────
# After Memo has stopped: a database that is being written to does not make a good
# backup.
if $DO_BACKUP; then
    DOCS_DIR=""
    for d in "$HOME/Documents" "$HOME/Belgeler" "$HOME/Documentos" "$HOME/Dokumente"; do
        if [ -d "$d" ]; then DOCS_DIR="$d"; break; fi
    done
    [ -z "$DOCS_DIR" ] && DOCS_DIR="$HOME"

    echo -e "${BOLD}Saving your memory...${NC}"
    save_memory "$MEMO_HOME/data" "$DOCS_DIR/memo-server-data-$(date +%Y%m%d-%H%M%S).zip" || backup_failed
    echo -e "  ${GREEN}Saved: $SAVED_TO${NC}  (keep it private: chats and API keys are in it)"
fi

# ── systemd --user service, if `memo service install` was used ─────────────
if command -v systemctl >/dev/null 2>&1 && [ -f "$UNIT_FILE" ]; then
    echo -e "${BOLD}Removing the memo.service unit...${NC}"
    # Prefer the CLI's own uninstall path (cli_service.go) — it does
    # `disable --now` and removes the unit in the right order. Fall back to
    # raw systemctl if the wrapper is already gone.
    if [ -x "$HOME/.local/bin/memo" ]; then
        "$HOME/.local/bin/memo" service uninstall >/dev/null 2>&1 || \
            systemctl --user disable --now memo.service >/dev/null 2>&1 || true
    else
        systemctl --user disable --now memo.service >/dev/null 2>&1 || true
    fi
    rm -f "$UNIT_FILE"
    systemctl --user daemon-reload >/dev/null 2>&1 || true
    echo -e "  ${GREEN}▸${NC} Service removed."
fi

# ── remove files ─────────────────────────────────────────────────────────────
echo -e "${BOLD}Removing files...${NC}"
rm -rf "$MEMO_HOME"
echo -e "  ${RED}▸${NC} $MEMO_HOME/"

rm -f "$HOME/.local/bin/memo"
echo -e "  ${RED}▸${NC} CLI wrapper"

# Desktop leftovers — the self-hosted installer never creates these, but a
# desktop install sharing the same $MEMO_HOME might have. Same cleanups as
# uninstall.sh.
rm -f "$HOME/.local/share/applications/memo.desktop"
rm -f "$HOME/.local/share/icons/hicolor/"*"/apps/memo.png" 2>/dev/null || true
rm -rf "$HOME/.local/share/com.memo.memo_flutter"
rm -f "$HOME/Library/Preferences/com.bugrakaptan.memo.plist" 2>/dev/null || true
echo -e "  ${RED}▸${NC} Desktop leftovers"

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
remove_path_lines

command -v update-desktop-database >/dev/null 2>&1 && \
    update-desktop-database "$HOME/.local/share/applications" 2>/dev/null || true

# ── done ─────────────────────────────────────────────────────────────────────
echo ""
echo -e "${GREEN}${BOLD}  Memo self-hosted server has been uninstalled.${NC}"
echo ""
if $DO_BACKUP; then
    echo -e "  ${BOLD}Data backup:${NC} $SAVED_TO"
fi
echo ""
echo -e "  ${BOLD}Thank you for using Memo. See you again!${NC}"