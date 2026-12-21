#!/usr/bin/env bash
set -euo pipefail

repository=gosuda/gglint
work=""
staged=""

die() {
  printf 'gglint install: %s\n' "$*" >&2
  exit 1
}

cleanup() {
  [ -z "$staged" ] || rm -f -- "$staged"
  [ -z "$work" ] || rm -rf -- "$work"
}

require_secure_base() {
  local base="$1" scheme authority
  local host_pattern='^([A-Za-z0-9.-]+|\[[0-9A-Fa-f:.]+\])(:[0-9]+)?$'
  [[ "$base" == *://* ]] || die "GGLINT_BASE_URL must start with https://"
  scheme="$(printf '%s' "${base%%://*}" | tr '[:upper:]' '[:lower:]')"
  authority="${base#*://}"
  authority="${authority%%[/?#]*}"
  case "$authority" in
    *@*) die "GGLINT_BASE_URL must not contain credentials" ;;
  esac
  [[ "$authority" =~ $host_pattern ]] || die "GGLINT_BASE_URL must name a plain host with an optional port"
  case "$scheme" in
    https) ;;
    http)
      case "$authority" in
        localhost | localhost:* | 127.0.0.1 | 127.0.0.1:* | "[::1]" | "[::1]":*) ;;
        *) die "GGLINT_BASE_URL must use https unless the host is loopback" ;;
      esac
      ;;
    *) die "GGLINT_BASE_URL must start with https://" ;;
  esac
}

detect_platform() {
  local os arch
  case "$(uname -s)" in
    Linux) os=linux ;;
    Darwin) os=darwin ;;
    *) die "unsupported OS $(uname -s); on Windows run install.ps1" ;;
  esac
  case "$(uname -m)" in
    x86_64 | amd64) arch=amd64 ;;
    aarch64 | arm64) arch=arm64 ;;
    *) die "unsupported architecture $(uname -m)" ;;
  esac
  printf '%s-%s\n' "$os" "$arch"
}

resolve_tag() {
  local base="$1" tag location
  if [ -n "${GGLINT_VERSION:-}" ]; then
    tag="v${GGLINT_VERSION#v}"
  else
    location="$(curl --fail --silent --show-error --retry 3 --output /dev/null \
      --write-out '%{redirect_url}' "$base/releases/latest")" || die "cannot reach $base"
    tag="${location##*/}"
  fi
  [[ "$tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "cannot resolve a release version from '$tag'"
  printf '%s\n' "$tag"
}

fetch() {
  curl --fail --silent --show-error --location --proto-redir '=https' --retry 3 \
    --output "$2" "$1" || die "download failed: $1"
}

sha256_of() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum -- "$1"
  else
    shasum -a 256 -- "$1"
  fi | cut -d ' ' -f 1
}

verify_checksum() {
  local archive="$1" expected actual
  { read -r expected _ || true; } <"$archive.sha256"
  actual="$(sha256_of "$archive")"
  [ "$expected" = "$actual" ] \
    || die "checksum mismatch for ${archive##*/}: expected '$expected', got '$actual'"
}

install_binary() {
  local source="$1" dir="$2" tag="$3" reported dest="$2/gglint"
  [ ! -d "$dest" ] || die "$dest is a directory"
  staged="$(mktemp "$dir/.gglint.XXXXXXXX")"
  install -m 0755 -- "$source" "$staged"
  reported="$("$staged" version)" || die "the downloaded binary does not run on this system"
  reported="${reported%$'\r'}"
  case "$reported" in
    *$'\n'*) die "unexpected output from gglint version" ;;
    "gglint $tag "?*) printf '%s\n' "$reported" ;;
    *) die "binary reports '$reported', want gglint $tag" ;;
  esac
  [ ! -d "$dest" ] || die "$dest is a directory"
  mv -f -- "$staged" "$dest" || die "cannot install $dest"
  staged=""
  [ -f "$dest" ] && [ -x "$dest" ] || die "no executable at $dest"
}

main() {
  local base="${GGLINT_BASE_URL:-https://github.com/$repository}"
  local install_dir="${GGLINT_INSTALL_DIR:-$HOME/.local/bin}"
  local platform tag name archive
  require_secure_base "$base"

  platform="$(detect_platform)"
  tag="$(resolve_tag "$base")"
  name="gglint-$tag-$platform"
  archive="$name.tar.gz"

  work="$(mktemp -d)"
  trap cleanup EXIT
  trap 'exit 130' INT
  trap 'exit 143' TERM

  printf 'Downloading gglint %s for %s\n' "$tag" "$platform"
  fetch "$base/releases/download/$tag/$archive" "$work/$archive"
  fetch "$base/releases/download/$tag/$archive.sha256" "$work/$archive.sha256"
  verify_checksum "$work/$archive"
  tar -xzf "$work/$archive" -C "$work" "$name/gglint"
  mkdir -p -- "$install_dir"
  install_dir="$(CDPATH= cd -- "$install_dir" && pwd)" || die "cannot use the install directory $install_dir"
  install_binary "$work/$name/gglint" "$install_dir" "$tag"

  printf 'Installed gglint to %s\n' "$install_dir/gglint"

  case ":$PATH:" in
    *":$install_dir:"*) ;;
    *) printf "Add it to your PATH: export PATH=\"%s:\$PATH\"\n" "$install_dir" ;;
  esac
  command -v go >/dev/null 2>&1 \
    || printf 'gglint loads packages through the go tool: install Go and put it on your PATH.\n'
}

main "$@"
