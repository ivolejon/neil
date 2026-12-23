#!/bin/sh
set -eu

repo="${NEIL_REPO:-ivolejon/neil}"
version="${NEIL_VERSION:-latest}"
os="$(uname -s | tr '[:upper:]' '[:lower:]')"
case "$os" in
  darwin|linux) ;;
  *) echo "neil: unsupported operating system: $os (supported: macOS, Linux)" >&2; exit 1 ;;
esac
arch="$(uname -m)"
case "$arch" in
  x86_64|amd64) arch="amd64" ;;
  arm64|aarch64) arch="arm64" ;;
  *) echo "neil: unsupported architecture: $arch" >&2; exit 1 ;;
esac

asset="neil-${os}-${arch}.tar.gz"
requested_version="$version"
if [ "$version" = "latest" ]; then
  base="https://github.com/${repo}/releases/latest/download"
else
  case "$version" in v*) ;; *) version="v$version" ;; esac
  base="https://github.com/${repo}/releases/download/${version}"
fi

command -v curl >/dev/null 2>&1 || { echo "neil: curl is required" >&2; exit 1; }
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
download() {
  target="$1"
  if curl -fsSL "$base/$target" -o "$tmp/$target" 2>/dev/null; then
    return 0
  fi
  if command -v gh >/dev/null 2>&1; then
    tag="$version"
    if [ "$requested_version" = "latest" ]; then
      tag="$(gh release view --repo "$repo" --json tagName --jq .tagName 2>/dev/null || true)"
    fi
    if [ -n "$tag" ] && gh release download "$tag" --repo "$repo" --pattern "$target" --dir "$tmp" --clobber >/dev/null 2>&1; then
      return 0
    fi
  fi
  return 1
}
download "$asset" || { echo "neil: could not download $asset; if the repository is private, authenticate GitHub CLI (gh auth login) or make it public" >&2; exit 1; }
if download SHA256SUMS; then
  expected="$(awk -v name="$asset" '$2 == name { print $1; exit }' "$tmp/SHA256SUMS")"
  if [ -n "$expected" ]; then
    if command -v shasum >/dev/null 2>&1; then
      actual="$(shasum -a 256 "$tmp/$asset" | awk '{ print $1 }')"
    elif command -v sha256sum >/dev/null 2>&1; then
      actual="$(sha256sum "$tmp/$asset" | awk '{ print $1 }')"
    else
      actual=""
    fi
    if [ -n "$actual" ] && [ "$actual" != "$expected" ]; then
      echo "neil: checksum mismatch for $asset" >&2
      exit 1
    fi
  fi
fi
tar -xzf "$tmp/$asset" -C "$tmp"
[ -f "$tmp/neil" ] || { echo "neil: release archive is missing the neil binary" >&2; exit 1; }

bindir="${NEIL_INSTALL_DIR:-$HOME/.local/bin}"
mkdir -p "$bindir"
if command -v install >/dev/null 2>&1; then
  install -m 0755 "$tmp/neil" "$bindir/neil"
else
  cp "$tmp/neil" "$bindir/neil"
  chmod 0755 "$bindir/neil"
fi
echo "Installed neil to $bindir/neil"
case ":${PATH}:" in
  *":${bindir}:"*) ;;
  *) echo "Add this directory to PATH, then restart your shell:"; echo "  export PATH=\"${bindir}:\$PATH\"" ;;
esac
