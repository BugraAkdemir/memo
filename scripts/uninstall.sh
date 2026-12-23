#!/usr/bin/env bash
# Memo — uninstaller for Linux / macOS.
#
#   curl -fsSL https://data.memocpp.com/uninstall.sh | bash
#   bash uninstall.sh [-y|--yes]   # no questions: saves your memory, then removes Memo
#
# Removes all Memo files. Optionally backs up your memory data before removal; when
# that backup fails, nothing is removed.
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
echo -e "  ${BOLD}Uninstaller${NC}"
echo ""

# ── check install ────────────────────────────────────────────────────────────
MEMO_HOME="$HOME/.memo"

if [ ! -d "$MEMO_HOME" ] && [ ! -f "$HOME/.local/bin/memo" ]; then
    echo -e "${YELLOW}Memo does not appear to be installed. Nothing to do.${NC}"
    exit 0
fi

echo -e "${BOLD}This will remove:${NC}"
echo -e "  ${RED}▸${NC} ~/.memo/         (app, config, data, engine binaries)"
echo -e "  ${RED}▸${NC} ~/.local/bin/memo  (CLI wrapper)"
echo -e "  ${RED}▸${NC} The PATH line Memo's installer added to your shell files (kept when other programs use it)"
echo -e "  ${RED}▸${NC} ~/.local/share/applications/memo.desktop"
echo -e "  ${RED}▸${NC} ~/.local/share/icons/hicolor/*/apps/memo.png"
echo -e "  ${RED}▸${NC} ~/.local/share/com.memo.memo_flutter/  (app preferences: language, theme, setup wizard)"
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
# In this order: a database that is being written to does not make a good backup. Only
# programs from Memo's own folder are stopped.
for pat in "$MEMO_HOME/memo-backend" "$MEMO_HOME/bin/memo" "$MEMO_HOME/.*llama-server"; do
    pkill -TERM -f "$pat" 2>/dev/null || true
done
sleep 1

if $DO_BACKUP; then
    # find a writable Documents folder
    DOCS_DIR=""
    for d in "$HOME/Documents" "$HOME/Belgeler" "$HOME/Documentos" "$HOME/Dokumente"; do
        if [ -d "$d" ]; then DOCS_DIR="$d"; break; fi
    done
    [ -z "$DOCS_DIR" ] && DOCS_DIR="$HOME"

    echo -e "${BOLD}Saving your memory...${NC}"
    save_memory "$MEMO_HOME/data" "$DOCS_DIR/memo-memory-$(date +%Y%m%d-%H%M%S).zip" || backup_failed
    echo -e "  ${GREEN}Saved: $SAVED_TO${NC}  (keep it private: chats and API keys are in it)"
    echo ""
fi

# ── remove ───────────────────────────────────────────────────────────────────
echo -e "${BOLD}Removing Memo...${NC}"

echo -e "  ${RED}▸${NC} ~/.memo/"
rm -rf "$MEMO_HOME"

echo -e "  ${RED}▸${NC} CLI wrapper"
rm -f "$HOME/.local/bin/memo"

# The starter get-memo.sh puts there on a Mac, never another app of that name.
for app in "$HOME/Applications/Memo.app" "$HOME/Applications/Memo AI.app"; do
    if [ -f "$app/Contents/MacOS/memo-launcher" ]; then
        echo -e "  ${RED}▸${NC} $app"
        rm -rf "$app"
    fi
done

echo -e "  ${RED}▸${NC} App menu entry"
rm -f "$HOME/.local/share/applications/memo.desktop"

echo -e "  ${RED}▸${NC} Icons"
rm -f "$HOME/.local/share/icons/hicolor/"*"/apps/memo.png" 2>/dev/null || true

# Flutter's shared_preferences_linux plugin stores app-level UI prefs
# (setup wizard completed, language, theme, onboarding tour seen) here,
# keyed by the app's fixed APPLICATION_ID (frontend/linux/CMakeLists.txt),
# independent of which Memo build/version is installed. Without removing
# this, those prefs silently survive a full uninstall+reinstall and the
# setup wizard never reappears on what looks like a fresh install.
echo -e "  ${RED}▸${NC} App preferences"
rm -rf "$HOME/.local/share/com.memo.memo_flutter"

# Same data on macOS lives in NSUserDefaults, backed by this plist.
rm -f "$HOME/Library/Preferences/com.bugrakaptan.memo.plist" 2>/dev/null || true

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
echo -e "${GREEN}${BOLD}  Memo has been uninstalled.${NC}"
echo ""
echo -e "  ${BOLD}Guide:${NC}  ${BLUE}https://memocpp.com/guide${NC}"

if $DO_BACKUP; then
    echo -e "  ${BOLD}Memory:${NC} $SAVED_TO"
fi

echo ""
echo -e "  ${BOLD}Thank you for using Memo. See you again!${NC}"
