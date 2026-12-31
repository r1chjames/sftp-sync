#!/bin/bash
set -euo pipefail

REPO="r1chjames/sftp-sync"
LABEL="com.r1chjames.sftpsyncd"
PLIST_DIR="$HOME/Library/LaunchAgents"
PLIST_FILE="$PLIST_DIR/$LABEL.plist"

usage() {
  cat <<'EOF'
Usage: install.sh [OPTIONS] [VERSION]

Install sftpsync and sftpsyncd from GitHub releases.

Options:
  --prefix <dir>   Install binaries into <dir> (default: /usr/local/bin)
  --no-gui         Skip installing sftpsyncbar.app (macOS)
  --no-service     Skip installing the service (LaunchAgent / systemd user unit)
  -h, --help       Show this help and exit

VERSION            Release tag to install, e.g. v0.1.11 (default: latest)
EOF
}

expand_tilde() {
  case "$1" in
    "~") echo "$HOME" ;;
    "~/"*) echo "$HOME/${1#\~/}" ;;
    *) echo "$1" ;;
  esac
}

sha256_verify() {
  local file="$1" checksum_file="$2"
  local name expected actual

  if command -v sha256sum >/dev/null 2>&1; then
    :
  elif command -v shasum >/dev/null 2>&1; then
    :
  else
    echo "Neither sha256sum nor shasum is available; cannot verify $file" >&2
    return 1
  fi

  name="$(basename "$file")"
  expected="$(awk -v f="$name" '$2 == f { print $1; exit } NF == 1 { print $1; exit }' "$checksum_file")"
  if [ -z "$expected" ]; then
    echo "No checksum entry for $name in $checksum_file" >&2
    return 1
  fi

  if command -v sha256sum >/dev/null 2>&1; then
    actual="$(sha256sum "$file" | awk '{print $1}')"
  else
    actual="$(shasum -a 256 "$file" | awk '{print $1}')"
  fi

  if [ "$actual" != "$expected" ]; then
    echo "Checksum mismatch for $name:" >&2
    echo "  expected: $expected" >&2
    echo "  actual:   $actual" >&2
    return 1
  fi
}

target_not_writable() {
  local target="$1" parent
  if [ -e "$target" ]; then
    [ ! -w "$target" ]
    return $?
  fi
  parent="$target"
  while [ ! -e "$parent" ]; do
    parent="$(dirname "$parent")"
  done
  [ ! -w "$parent" ]
}

# Parse flags before doing any work so --help works everywhere.
VERSION=""
PREFIX="/usr/local/bin"
NO_GUI=0
NO_SERVICE=0

while [ $# -gt 0 ]; do
  case "$1" in
    --prefix)
      [ $# -ge 2 ] || { echo "--prefix requires a directory" >&2; exit 1; }
      PREFIX="$2"
      shift 2
      ;;
    --prefix=*)
      PREFIX="${1#--prefix=}"
      shift
      ;;
    --no-gui)
      NO_GUI=1
      shift
      ;;
    --no-service)
      NO_SERVICE=1
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    --)
      shift
      break
      ;;
    -*)
      echo "Unknown option: $1" >&2
      usage >&2
      exit 1
      ;;
    *)
      if [ -n "$VERSION" ]; then
        echo "Unexpected argument: $1" >&2
        exit 1
      fi
      VERSION="$1"
      shift
      ;;
  esac
done

while [ $# -gt 0 ]; do
  if [ -n "$VERSION" ]; then
    echo "Unexpected argument: $1" >&2
    exit 1
  fi
  VERSION="$1"
  shift
done

INSTALL_DIR="$(expand_tilde "$PREFIX")"

# Detect OS and architecture
OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
ARCH="$(uname -m)"
case "$ARCH" in
  x86_64)  ARCH="amd64" ;;
  arm64|aarch64) ARCH="arm64" ;;
  *) echo "Unsupported architecture: $ARCH"; exit 1 ;;
esac

if [ "$OS" != "darwin" ] && [ "$OS" != "linux" ]; then
  echo "Unsupported OS: $OS"
  exit 1
fi

# Resolve version
if [ -z "$VERSION" ]; then
  echo "Fetching latest release..."
  VERSION="$(curl -fsSL "https://api.github.com/repos/$REPO/releases/latest" \
    | grep '"tag_name"' | sed 's/.*"tag_name": *"\(.*\)".*/\1/')"
fi
echo "Installing $VERSION ($OS/$ARCH)..."

# Download and extract archive
BASE_URL="https://github.com/$REPO/releases/download/$VERSION"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

# GoReleaser strips the 'v' prefix from the archive name
SEMVER="${VERSION#v}"
ARCHIVE="sftp-sync_${SEMVER}_${OS}_${ARCH}.tar.gz"
CHECKSUMS="sftp-sync_${SEMVER}_checksums.txt"

echo "  Downloading $ARCHIVE..."
curl -fsSL "$BASE_URL/$ARCHIVE" -o "$TMP/$ARCHIVE"
echo "  Downloading $CHECKSUMS..."
curl -fsSL "$BASE_URL/$CHECKSUMS" -o "$TMP/$CHECKSUMS"
if ! sha256_verify "$TMP/$ARCHIVE" "$TMP/$CHECKSUMS"; then
  echo "Refusing to install unverified archive $ARCHIVE" >&2
  exit 1
fi

# Verify the macOS app bundle (when applicable) before installing anything.
GUI_AVAILABLE=0
if [ "$OS" = "darwin" ] && [ "$NO_GUI" = 0 ]; then
  GUI_ASSET="sftpsyncbar-darwin-${ARCH}.zip"
  GUI_SHA="${GUI_ASSET}.sha256"
  if GUI_STATUS="$(curl -sSL -o "$TMP/$GUI_ASSET" -w '%{http_code}' "$BASE_URL/$GUI_ASSET")"; then
    :
  else
    echo "Failed to download $GUI_ASSET" >&2
    exit 1
  fi
  if [ "$GUI_STATUS" = "404" ]; then
    rm -f "$TMP/$GUI_ASSET"
  elif [ "$GUI_STATUS" != "200" ]; then
    echo "Failed to download $GUI_ASSET (HTTP $GUI_STATUS)" >&2
    exit 1
  else
    if ! curl -fsSL "$BASE_URL/$GUI_SHA" -o "$TMP/$GUI_SHA"; then
      echo "Missing checksum file $GUI_SHA; refusing to install unverified app." >&2
      exit 1
    fi
    if ! sha256_verify "$TMP/$GUI_ASSET" "$TMP/$GUI_SHA"; then
      echo "Refusing to install unverified app $GUI_ASSET" >&2
      exit 1
    fi
    GUI_AVAILABLE=1
  fi
fi

tar -xzf "$TMP/$ARCHIVE" -C "$TMP"
chmod +x "$TMP/sftpsyncd" "$TMP/sftpsync"

# Install binaries
USE_SUDO=0
if target_not_writable "$INSTALL_DIR"; then
  USE_SUDO=1
fi
run_as_root() {
  if [ "$USE_SUDO" = 1 ]; then
    sudo "$@"
  else
    "$@"
  fi
}

if [ "$USE_SUDO" = 1 ]; then
  echo "Installing binaries to $INSTALL_DIR (may prompt for sudo)..."
else
  echo "Installing binaries to $INSTALL_DIR..."
fi
run_as_root mkdir -p "$INSTALL_DIR"
run_as_root install -m 755 "$TMP/sftpsyncd" "$INSTALL_DIR/sftpsyncd"
run_as_root install -m 755 "$TMP/sftpsync"  "$INSTALL_DIR/sftpsync"

if [ "$OS" = "darwin" ]; then
  # macOS: sftpsyncbar.app
  if [ "$NO_GUI" = 1 ]; then
    echo "Skipping sftpsyncbar.app (--no-gui)."
  elif [ "$GUI_AVAILABLE" = 1 ]; then
    mkdir -p "$TMP/gui"
    unzip -q "$TMP/$GUI_ASSET" -d "$TMP/gui"
    if [ -w /Applications ]; then
      echo "Installing sftpsyncbar.app to /Applications..."
      rm -rf /Applications/sftpsyncbar.app
      cp -r "$TMP/gui/sftpsyncbar.app" /Applications/sftpsyncbar.app
      xattr -dr com.apple.quarantine /Applications/sftpsyncbar.app 2>/dev/null || true
    else
      echo "Installing sftpsyncbar.app to /Applications (may prompt for sudo)..."
      sudo rm -rf /Applications/sftpsyncbar.app
      sudo cp -r "$TMP/gui/sftpsyncbar.app" /Applications/sftpsyncbar.app
      sudo xattr -dr com.apple.quarantine /Applications/sftpsyncbar.app 2>/dev/null || true
    fi
  else
    echo "  sftpsyncbar.app is not available for darwin/$ARCH; skipping app install."
  fi

  # macOS LaunchAgent
  if [ "$NO_SERVICE" = 1 ]; then
    echo "Skipping LaunchAgent (--no-service)."
    echo ""
    echo "Done. Start the daemon manually: $INSTALL_DIR/sftpsyncd"
  else
    echo "Installing LaunchAgent..."
    mkdir -p "$PLIST_DIR"
    LOG_DIR="$HOME/.local/share/sftpsync"
    LOG_FILE="$LOG_DIR/sftpsyncd.log"
    mkdir -p "$LOG_DIR"
    cat > "$PLIST_FILE" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN"
  "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>Label</key>
    <string>$LABEL</string>
    <key>ProgramArguments</key>
    <array>
        <string>$INSTALL_DIR/sftpsyncd</string>
    </array>
    <key>RunAtLoad</key>
    <true/>
    <key>KeepAlive</key>
    <true/>
    <key>StandardOutPath</key>
    <string>$LOG_FILE</string>
    <key>StandardErrorPath</key>
    <string>$LOG_FILE</string>
</dict>
</plist>
EOF
    launchctl bootout "gui/$(id -u)" "$PLIST_FILE" 2>/dev/null || true
    launchctl bootstrap "gui/$(id -u)" "$PLIST_FILE"
    echo ""
    echo "Done. sftpsyncd $VERSION is running and will start at login."
  fi
else
  # Linux systemd user unit
  if [ "$NO_SERVICE" = 1 ]; then
    echo "Skipping systemd user service (--no-service)."
    echo ""
    echo "Done. Start the daemon manually: $INSTALL_DIR/sftpsyncd"
  elif command -v systemctl >/dev/null 2>&1 && systemctl --user list-unit-files >/dev/null 2>&1; then
    UNIT_DIR="$HOME/.config/systemd/user"
    UNIT_FILE="$UNIT_DIR/sftpsyncd.service"
    echo "Installing systemd user service..."
    mkdir -p "$UNIT_DIR"
    cat > "$UNIT_FILE" <<EOF
[Unit]
Description=sftpsync daemon
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=$INSTALL_DIR/sftpsyncd
Restart=on-failure

[Install]
WantedBy=default.target
EOF
    if systemctl --user daemon-reload && systemctl --user enable --now sftpsyncd; then
      echo ""
      echo "Done. sftpsyncd $VERSION is running as a systemd user service."
      echo "  Logs: journalctl --user -u sftpsyncd -f"
    else
      echo "Warning: could not enable systemd user service; start it manually: $INSTALL_DIR/sftpsyncd" >&2
    fi
  else
    echo "systemd user session is not available; skipping service installation."
    echo ""
    echo "Done. Start the daemon manually: $INSTALL_DIR/sftpsyncd"
  fi
fi

echo "  Add a job:  sftpsync add /path/to/config.yaml"
echo "  List jobs:  sftpsync list"
