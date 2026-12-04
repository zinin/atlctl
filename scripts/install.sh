#!/bin/sh
set -eu

VERSION=""
ADD_TO_PATH=0

while [ $# -gt 0 ]; do
  case "$1" in
    --version)
      shift
      [ $# -gt 0 ] || { echo "error: --version requires a value" >&2; exit 2; }
      VERSION="$1"
      ;;
    --version=*)
      VERSION="${1#--version=}"
      ;;
    --add-to-path)
      ADD_TO_PATH=1
      ;;
    -h|--help)
      echo "Usage: install.sh [--version X.Y.Z] [--add-to-path]"
      exit 0
      ;;
    *)
      echo "error: unknown option: $1" >&2
      exit 2
      ;;
  esac
  shift
done

download_file() {
  url="$1"
  dest="$2"
  if command -v curl >/dev/null 2>&1; then
    curl -fsSL "$url" -o "$dest"
  elif command -v wget >/dev/null 2>&1; then
    wget -qO "$dest" "$url"
  else
    echo "error: neither curl nor wget is installed" >&2
    exit 1
  fi
}

fetch_stdout() {
  url="$1"
  if command -v curl >/dev/null 2>&1; then
    curl -fsSL "$url"
  elif command -v wget >/dev/null 2>&1; then
    wget -qO- "$url"
  else
    echo "error: neither curl nor wget is installed" >&2
    exit 1
  fi
}

SCRIPT_DIR="$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)"
MANIFEST="$SCRIPT_DIR/../.claude-plugin/plugin.json"
PKG_MANIFEST="$SCRIPT_DIR/../package.json"

if [ -z "$VERSION" ] && [ -f "$MANIFEST" ]; then
  VERSION="$(sed -n 's/.*"version"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$MANIFEST" | head -n 1)"
fi

if [ -z "$VERSION" ] && [ -f "$PKG_MANIFEST" ]; then
  VERSION="$(sed -n 's/.*"version"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$PKG_MANIFEST" | head -n 1)"
fi

if [ -z "$VERSION" ]; then
  VERSION="$(fetch_stdout "https://api.github.com/repos/zinin/atlctl/releases/latest" | sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1)"
fi

VERSION="${VERSION#v}"
if [ -z "$VERSION" ]; then
  echo "error: could not determine atlctl version to install" >&2
  exit 1
fi

OS_RAW="$(uname -s)"
case "$OS_RAW" in
  Linux)  OS="linux" ;;
  Darwin) OS="darwin" ;;
  *)
    echo "error: unsupported OS: $OS_RAW" >&2
    exit 1
    ;;
esac

ARCH_RAW="$(uname -m)"
case "$ARCH_RAW" in
  x86_64|amd64)  ARCH="amd64" ;;
  aarch64|arm64) ARCH="arm64" ;;
  *)
    echo "error: unsupported architecture: $ARCH_RAW" >&2
    exit 1
    ;;
esac

BASE_URL="${ATLCTL_INSTALL_BASE_URL:-https://github.com/zinin/atlctl/releases/download}"
BASE_URL="${BASE_URL%/}"
ARCHIVE="atlctl_${VERSION}_${OS}_${ARCH}.tar.gz"
ARCHIVE_URL="${BASE_URL}/v${VERSION}/${ARCHIVE}"
CHECKSUMS_URL="${BASE_URL}/v${VERSION}/checksums.txt"

WORK_DIR="$(mktemp -d)"
TMP_BIN=""
trap 'rm -rf "$WORK_DIR"; if [ -n "$TMP_BIN" ]; then rm -f "$TMP_BIN"; fi' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

download_file "$ARCHIVE_URL" "$WORK_DIR/$ARCHIVE"
download_file "$CHECKSUMS_URL" "$WORK_DIR/checksums.txt"

EXPECTED="$(awk -v f="$ARCHIVE" '$2 == f || $2 == ("*" f) { print $1; exit }' "$WORK_DIR/checksums.txt")"
if [ -z "$EXPECTED" ]; then
  echo "error: checksum entry for $ARCHIVE not found in checksums.txt" >&2
  exit 1
fi

if command -v sha256sum >/dev/null 2>&1; then
  ACTUAL="$(sha256sum "$WORK_DIR/$ARCHIVE" | awk '{print $1}')"
elif command -v shasum >/dev/null 2>&1; then
  ACTUAL="$(shasum -a 256 "$WORK_DIR/$ARCHIVE" | awk '{print $1}')"
else
  echo "error: neither sha256sum nor shasum is installed" >&2
  exit 1
fi

if [ "$ACTUAL" != "$EXPECTED" ]; then
  echo "error: SHA-256 checksum mismatch for $ARCHIVE (expected $EXPECTED, got $ACTUAL)" >&2
  exit 1
fi

tar -xzf "$WORK_DIR/$ARCHIVE" -C "$WORK_DIR"
if [ ! -f "$WORK_DIR/atlctl" ]; then
  echo "error: atlctl binary not found in archive $ARCHIVE" >&2
  exit 1
fi

INSTALL_DIR="$HOME/.local/bin"
mkdir -p "$INSTALL_DIR"
TMP_BIN="$INSTALL_DIR/.atlctl.tmp.$$"
cp "$WORK_DIR/atlctl" "$TMP_BIN"
chmod 0755 "$TMP_BIN"
mv -f "$TMP_BIN" "$INSTALL_DIR/atlctl"
TMP_BIN=""

echo "installed atlctl ${VERSION} to ${INSTALL_DIR}/atlctl"

case ":${PATH:-}:" in
  *":$INSTALL_DIR:"*) ;;
  *)
    LINE='export PATH="$HOME/.local/bin:$PATH"'
    SHELL_NAME="$(basename "${SHELL:-sh}")"
    if [ "$SHELL_NAME" = "zsh" ]; then
      RC_FILE="$HOME/.zshrc"
    elif [ "$OS" = "darwin" ] && [ "$SHELL_NAME" = "bash" ]; then
      RC_FILE="$HOME/.bash_profile"
    else
      RC_FILE="$HOME/.bashrc"
    fi
    if [ "$ADD_TO_PATH" -eq 1 ]; then
      if [ ! -f "$RC_FILE" ] || ! grep -Fq "$LINE" "$RC_FILE"; then
        printf '\n%s\n' "$LINE" >> "$RC_FILE"
        echo "added ~/.local/bin to $RC_FILE"
      fi
    else
      echo "note: ~/.local/bin is not in PATH; add this line to $RC_FILE:"
      echo "  $LINE"
    fi
    ;;
esac
