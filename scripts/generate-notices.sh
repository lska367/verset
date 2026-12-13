#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
OUTPUT_FILE="${1:-$ROOT_DIR/THIRD_PARTY_NOTICES}"

if ! command -v go >/dev/null 2>&1; then
  echo "error: go is required to collect Go module notices" >&2
  exit 1
fi

if ! command -v python3 >/dev/null 2>&1; then
  echo "error: python3 is required to generate THIRD_PARTY_NOTICES" >&2
  exit 1
fi

cd "$ROOT_DIR"

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

GO_MODULES_JSON="$TMP_DIR/go-modules.json"
GO_MOD_EDIT_JSON="$TMP_DIR/go-mod-edit.json"
GO_DEPS_TXT="$TMP_DIR/go-deps.txt"
OUT_TMP="$TMP_DIR/THIRD_PARTY_NOTICES.tmp"

GOWORK=off go list -mod=readonly -m -json all > "$GO_MODULES_JSON"
go mod edit -json "$ROOT_DIR/go.mod" > "$GO_MOD_EDIT_JSON"
GOWORK=off go list -mod=readonly -deps -f '{{if .Module}}{{.Module.Path}}{{end}}' ./... > "$GO_DEPS_TXT"
GOWORK=off go list -mod=readonly -test -deps -f '{{if .Module}}{{.Module.Path}}{{end}}' ./... >> "$GO_DEPS_TXT"

python3 - "$ROOT_DIR" "$GO_MODULES_JSON" "$GO_MOD_EDIT_JSON" "$GO_DEPS_TXT" "$OUT_TMP" <<'PYEOF'
import json
import os
import re
import sys
from pathlib import Path

root_dir = Path(sys.argv[1])
go_modules_path = Path(sys.argv[2])
go_mod_edit_path = Path(sys.argv[3])
go_deps_path = Path(sys.argv[4])
out_path = Path(sys.argv[5])

ALLOWED_SPDX = {
    "Apache-2.0",
    "MIT",
    "BSD-2-Clause",
    "BSD-3-Clause",
    "ISC",
    "Unlicense",
    "0BSD",
}

LICENSE_FILE_RE = re.compile(r"^(license|licence|copying|unlicense|notice)($|\.|-)", re.IGNORECASE)


def decode_json_stream(raw: str):
    decoder = json.JSONDecoder()
    idx = 0
    length = len(raw)
    items = []
    while idx < length:
        while idx < length and raw[idx].isspace():
            idx += 1
        if idx >= length:
            break
        obj, end = decoder.raw_decode(raw, idx)
        items.append(obj)
        idx = end
    return items


def classify_license_text(text: str) -> str:
    lower = text.lower()
    if (
        "gnu general public license" in lower
        or "gnu lesser general public license" in lower
        or "gnu affero general public license" in lower
        or "mozilla public license" in lower
        or "functional source license" in lower
    ):
        return "FORBIDDEN"
    if (
        "apache license" in lower
        and ("version 2.0" in lower or "version 2," in lower)
    ):
        return "Apache-2.0"
    if (
        "permission is hereby granted, free of charge" in lower
        and "the software is provided \"as is\"" in lower
    ):
        return "MIT"
    if "redistribution and use in source and binary forms" in lower:
        if (
            "neither the name of" in lower
            or "names of its contributors" in lower
            or "nor the names of" in lower
        ):
            return "BSD-3-Clause"
        return "BSD-2-Clause"
    if (
        "permission to use, copy, modify, and/or distribute this software" in lower
        or "permission to use, copy, modify, and distribute this software" in lower
    ):
        if "provided that the above copyright notice" in lower:
            return "ISC"
        return "0BSD"
    if "this is free and unencumbered software released into the public domain" in lower:
        return "Unlicense"
    return "UNKNOWN"


def find_notice_files(directory: Path):
    if not directory.is_dir():
        return []
    candidates = []
    for entry in sorted(directory.iterdir(), key=lambda p: p.name):
        if entry.is_file() and LICENSE_FILE_RE.match(entry.name):
            candidates.append(entry)
    primary = [
        p for p in candidates
        if p.name.lower() not in {"license-3rd-party.md", "license-logo"}
    ]
    if primary:
        return primary
    return candidates


def read_normalized_text(path: Path) -> str:
    raw = path.read_bytes().decode("utf-8", errors="replace")
    lines = [line.rstrip() for line in raw.replace("\r\n", "\n").replace("\r", "\n").split("\n")]
    while lines and lines[-1] == "":
        lines.pop()
    return "\n".join(lines)


def check_npm_license_expr(expr: str):
    if not expr:
        return False
    cleaned = expr.replace("(", " ").replace(")", " ")
    tokens = [tok.strip() for tok in re.split(r"\s+(?:OR|AND)\s+", cleaned) if tok.strip()]
    if not tokens:
        return False
    return all(tok in ALLOWED_SPDX for tok in tokens)


# 1. Collect Go module notices aligned with scripts/license-audit.sh
go_modules_raw = go_modules_path.read_text(encoding="utf-8")
all_modules = decode_json_stream(go_modules_raw)
mod_edit = json.loads(go_mod_edit_path.read_text(encoding="utf-8"))

main_module = None
module_map = {}
for m in all_modules:
    if m.get("Main"):
        main_module = m.get("Path")
    module_map[m["Path"]] = m

active_paths = set()
for req in mod_edit.get("Require") or []:
    path = req.get("Path")
    if path:
        active_paths.add(path)
for line in go_deps_path.read_text(encoding="utf-8").splitlines():
    p = line.strip()
    if p:
        active_paths.add(p)

if main_module:
    active_paths.discard(main_module)

go_notices = []
for mod_path in sorted(active_paths):
    m = module_map.get(mod_path)
    if not m:
        print(f"error: Go module {mod_path} missing from go list -m -json all", file=sys.stderr)
        sys.exit(1)

    replace = m.get("Replace") or {}
    mod_dir = replace.get("Dir") or m.get("Dir")
    version = replace.get("Version") or m.get("Version") or "(local)"
    if not mod_dir:
        print(f"error: Go module {mod_path} has no local directory (run go mod download)", file=sys.stderr)
        sys.exit(1)

    files = find_notice_files(Path(mod_dir))
    if not files:
        print(f"error: Go module {mod_path}@{version} has no LICENSE/NOTICE file in {mod_dir}", file=sys.stderr)
        sys.exit(1)

    detected_licenses = []
    file_blocks = []
    for f in files:
        text = read_normalized_text(f)
        detected_licenses.append(classify_license_text(text))
        file_blocks.append((f.name, text))

    if "FORBIDDEN" in detected_licenses:
        print(f"error: Go module {mod_path}@{version} uses a forbidden license", file=sys.stderr)
        sys.exit(1)

    recognized = [lic for lic in detected_licenses if lic in ALLOWED_SPDX]
    if not recognized:
        print(f"error: Go module {mod_path}@{version} has unrecognized license(s): {detected_licenses}", file=sys.stderr)
        sys.exit(1)

    spdx_summary = ", ".join(dict.fromkeys(recognized))
    go_notices.append({
        "path": mod_path,
        "version": version,
        "license": spdx_summary,
        "files": file_blocks,
    })

# 2. Collect NPM notices from web/package-lock.json
lock_path = root_dir / "web" / "package-lock.json"
if not lock_path.is_file():
    print(f"error: missing {lock_path}", file=sys.stderr)
    sys.exit(1)

lock_data = json.loads(lock_path.read_text(encoding="utf-8"))
packages = lock_data.get("packages") or {}

npm_notices = []
for lock_key in sorted(packages.keys()):
    if lock_key == "":
        continue
    meta = packages[lock_key]
    pkg_name = meta.get("name")
    if not pkg_name:
        if "node_modules/" in lock_key:
            pkg_name = lock_key.rsplit("node_modules/", 1)[-1]
        else:
            pkg_name = lock_key

    version = meta.get("version") or "unknown"
    raw_lic = meta.get("license")
    if not raw_lic and isinstance(meta.get("licenses"), list):
        parts = []
        for item in meta["licenses"]:
            if isinstance(item, dict) and item.get("type"):
                parts.append(item["type"])
            elif isinstance(item, str):
                parts.append(item)
        raw_lic = " OR ".join(parts)
    if not isinstance(raw_lic, str) or not check_npm_license_expr(raw_lic):
        print(
            f"error: NPM package {pkg_name}@{version} ({lock_key}) has disallowed or missing license {raw_lic!r}",
            file=sys.stderr,
        )
        sys.exit(1)

    is_platform_optional = bool(meta.get("optional")) and bool(meta.get("os") or meta.get("cpu"))
    pkg_dir = root_dir / "web" / lock_key
    files = [] if is_platform_optional else (find_notice_files(pkg_dir) if pkg_dir.is_dir() else [])
    file_blocks = [(f.name, read_normalized_text(f)) for f in files]

    npm_notices.append({
        "name": pkg_name,
        "version": version,
        "lock_key": lock_key,
        "license": raw_lic,
        "optional": bool(meta.get("optional")),
        "platform_optional": is_platform_optional,
        "installed": pkg_dir.is_dir(),
        "files": file_blocks,
    })

# 3. Render THIRD_PARTY_NOTICES deterministically
lines = []
lines.append("VERSET THIRD-PARTY SOFTWARE NOTICES AND INFORMATION")
lines.append("=" * 78)
lines.append("")
lines.append("Verset (https://github.com/lska367/verset) is licensed under the Apache")
lines.append("License, Version 2.0 (see LICENSE in the repository root).")
lines.append("")
lines.append("This file is deterministically generated by scripts/generate-notices.sh and")
lines.append("summarizes third-party software components used by Verset across:")
lines.append(f"  1. Go Modules (direct + transitive build/test dependencies): {len(go_notices)}")
lines.append(f"  2. Frontend NPM Packages (web/package-lock.json):             {len(npm_notices)}")
lines.append("  3. External Runtime CLI Tools (subprocess isolation):         2")
lines.append("")
lines.append("==============================================================================")
lines.append("SECTION 1: GO MODULE DEPENDENCIES")
lines.append("==============================================================================")
lines.append("")

for item in go_notices:
    lines.append("-" * 78)
    lines.append(f"Component : {item['path']}")
    lines.append(f"Version   : {item['version']}")
    lines.append(f"License   : {item['license']}")
    lines.append("-" * 78)
    for fname, text in item["files"]:
        lines.append(f"[File: {fname}]")
        lines.append("")
        lines.append(text)
        lines.append("")

lines.append("==============================================================================")
lines.append("SECTION 2: FRONTEND NPM PACKAGES (web/package-lock.json)")
lines.append("==============================================================================")
lines.append("")

for item in npm_notices:
    lines.append("-" * 78)
    lines.append(f"Package   : {item['name']}@{item['version']}")
    lines.append(f"Lock Path : web/{item['lock_key']}")
    lines.append(f"License   : {item['license']}")
    lines.append("-" * 78)
    if item["platform_optional"]:
        lines.append(f"[Notice: platform-specific optional dependency; SPDX license from web/package-lock.json: {item['license']}]")
        lines.append("")
    elif item["files"]:
        for fname, text in item["files"]:
            lines.append(f"[File: {fname}]")
            lines.append("")
            lines.append(text)
            lines.append("")
    elif not item["installed"]:
        note = "optional dependency not installed on current host" if item["optional"] else "package directory not present in web/node_modules"
        lines.append(f"[Notice: {note}; SPDX license from web/package-lock.json: {item['license']}]")
        lines.append("")
    else:
        lines.append(f"[Notice: no LICENSE/NOTICE file in web/{item['lock_key']}; SPDX license from web/package-lock.json: {item['license']}]")
        lines.append("")

lines.append("==============================================================================")
lines.append("SECTION 3: EXTERNAL RUNTIME CLI TOOLS")
lines.append("==============================================================================")
lines.append("")
lines.append("-" * 78)
lines.append("Component : Jujutsu (jj)")
lines.append("Version   : v0.48.0 (pinned in scripts/fetch-jj-binary.sh)")
lines.append("License   : Apache-2.0")
lines.append("Delivery  : Bundled standalone static binary (/usr/local/bin/jj in runtime image)")
lines.append("-" * 78)
lines.append("Jujutsu (jj) is licensed under the Apache License, Version 2.0.")
lines.append("Project: https://github.com/jj-vcs/jj")
lines.append("See LICENSE in the repository root for the standard Apache-2.0 terms.")
lines.append("")
lines.append("-" * 78)
lines.append("Component : Git (git)")
lines.append("Version   : >= 2.42 (provided by Debian Trixie base image or host OS)")
lines.append("License   : GPL-2.0-only")
lines.append("Boundary  : Invoked strictly as an external OS subprocess via os/exec in")
lines.append("            internal/vcs; never statically or dynamically linked into the")
lines.append("            Apache-2.0 Verset Go binary (ADR-004 isolation boundary).")
lines.append("-" * 78)
lines.append("Git is distributed separately by the underlying OS/distribution package")
lines.append("repository under the GNU General Public License v2.0 only.")
lines.append("")

out_path.write_text("\n".join(lines).rstrip("\n") + "\n", encoding="utf-8", newline="\n")
print(f"Generated {out_path} ({len(go_notices)} Go modules, {len(npm_notices)} NPM packages, 2 external CLIs)")
PYEOF

mv "$OUT_TMP" "$OUTPUT_FILE"
