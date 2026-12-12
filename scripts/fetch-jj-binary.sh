#!/usr/bin/env bash
set -euo pipefail

# Fetch and verify the static musl Jujutsu (jj) CLI binary for Verset.
# Environment overrides:
#   JJ_VERSION   - release version without leading 'v' (default: 0.48.0)
#   INSTALL_DIR  - target bin directory (default: $HOME/.local/bin)
#   JJ_SHA256    - optional SHA-256 override for custom versions

JJ_VERSION="${JJ_VERSION:-0.48.0}"
INSTALL_DIR="${INSTALL_DIR:-$HOME/.local/bin}"
JJ_SHA256="${JJ_SHA256:-}"

# Pinned official SHA-256 digests verified from:
#   https://github.com/jj-vcs/jj/releases/expanded_assets/v0.48.0
readonly JJ_0_48_0_X86_64_SHA256="8b9f6a597d9c06a6e12cc4462438ce0b19c8bf493344423f8d66a099601ffd2e"
readonly JJ_0_48_0_AARCH64_SHA256="70e76772b37f5ef6bab8f896958b9bff9c9ace880b7219f7ca22a31887603dd9"

for cmd in uname curl tar sha256sum install; do
    if ! command -v "$cmd" >/dev/null 2>&1; then
        echo "ERROR: required command '$cmd' not found" >&2
        exit 1
    fi
done

host_arch="$(uname -m)"
case "$host_arch" in
    x86_64|amd64)
        target_triple="x86_64-unknown-linux-musl"
        if [[ -z "$JJ_SHA256" && "$JJ_VERSION" == "0.48.0" ]]; then
            JJ_SHA256="$JJ_0_48_0_X86_64_SHA256"
        fi
        ;;
    aarch64|arm64)
        target_triple="aarch64-unknown-linux-musl"
        if [[ -z "$JJ_SHA256" && "$JJ_VERSION" == "0.48.0" ]]; then
            JJ_SHA256="$JJ_0_48_0_AARCH64_SHA256"
        fi
        ;;
    *)
        echo "ERROR: unsupported architecture '$host_arch' (supported: x86_64, aarch64)" >&2
        exit 1
        ;;
esac

asset_name="jj-v${JJ_VERSION}-${target_triple}.tar.gz"
download_url="https://github.com/jj-vcs/jj/releases/download/v${JJ_VERSION}/${asset_name}"

if [[ -z "$JJ_SHA256" ]]; then
    expanded_url="https://github.com/jj-vcs/jj/releases/expanded_assets/v${JJ_VERSION}"
    JJ_SHA256="$(
        curl -fsSL "$expanded_url" \
            | grep -F -A 10 "$asset_name" \
            | grep -oE 'sha256:[0-9a-f]{64}' \
            | head -n 1 \
            | cut -d: -f2 || true
    )"
fi

if [[ -z "$JJ_SHA256" ]]; then
    echo "ERROR: could not determine official SHA-256 for ${asset_name}; set JJ_SHA256 explicitly" >&2
    exit 1
fi

tmp_dir="$(mktemp -d)"
cleanup() {
    rm -rf "$tmp_dir"
}
trap cleanup EXIT

archive_path="${tmp_dir}/${asset_name}"
echo "Downloading ${download_url}..."
curl -fsSL --retry 3 --retry-delay 2 -o "$archive_path" "$download_url"

echo "Verifying SHA-256 (${JJ_SHA256})..."
printf '%s  %s\n' "$JJ_SHA256" "$archive_path" | sha256sum -c -

mkdir -p "${tmp_dir}/extract"
tar -xzf "$archive_path" -C "${tmp_dir}/extract"

jj_bin_src="$(find "${tmp_dir}/extract" -type f -name 'jj' | head -n 1)"
if [[ -z "$jj_bin_src" || ! -f "$jj_bin_src" ]]; then
    echo "ERROR: extracted archive did not contain 'jj' binary" >&2
    exit 1
fi

mkdir -p "$INSTALL_DIR"
tmp_target="${INSTALL_DIR}/.jj.tmp.$$"
install -m 0755 "$jj_bin_src" "$tmp_target"
mv -f "$tmp_target" "${INSTALL_DIR}/jj"

actual_sha256="$(sha256sum "$archive_path" | awk '{print $1}')"
echo "Installed: ${INSTALL_DIR}/jj"
echo "Archive SHA-256: ${actual_sha256}"
"${INSTALL_DIR}/jj" --version
