#!/usr/bin/env bash
set -euo pipefail

# Verset ADR-004 Permissive Supply-Chain License Audit
# Allowed licenses ONLY:
#   Apache-2.0, MIT, BSD-2-Clause, BSD-3-Clause, ISC, Unlicense, 0BSD
# Forbidden licenses (fail immediately):
#   GPL, LGPL, AGPL, MPL, FSL, CDDL, EPL, or any unrecognized/missing license.
#
# Audited module set:
#   - Main module (github.com/verset-dev/verset)
#   - All modules listed in go.mod (direct + indirect)
#   - All modules actually compiled into packages or tests (`go list -deps` & `go list -test -deps`)

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

if ! command -v go >/dev/null 2>&1; then
    echo "ERROR: 'go' command not found in PATH" >&2
    exit 1
fi

if [[ ! -f "$ROOT_DIR/go.mod" ]]; then
    echo "ERROR: go.mod not found in $ROOT_DIR" >&2
    exit 1
fi

# 1. Static guard on go.mod against known copyleft / Fair Source / unstripped grammar modules.
FORBIDDEN_MOD_REGEX='^(github\.com/odvcencio/gotreesitter|github\.com/hashicorp/golang-lru(/v[0-9]+)?|github\.com/gitbutlerapp/.*)$'

GOMOD_REQUIRES="$(
    awk '
        BEGIN { in_req = 0 }
        {
            sub(/\/\/.*$/, "", $0)
            gsub(/^[ \t]+|[ \t]+$/, "", $0)
            if ($0 == "") next
            if ($0 ~ /^require[ \t]*\($/) { in_req = 1; next }
            if (in_req && $0 ~ /^\)$/) { in_req = 0; next }
            if (in_req) {
                if (NF >= 2) print $1
                next
            }
            if ($1 == "require" && NF >= 3 && $2 != "(") {
                print $2
            }
        }
    ' "$ROOT_DIR/go.mod"
)"

while IFS= read -r mod_path; do
    [[ -z "$mod_path" ]] && continue
    if [[ "$mod_path" =~ $FORBIDDEN_MOD_REGEX ]]; then
        echo "ERROR: forbidden module detected in go.mod: $mod_path" >&2
        exit 1
    fi
done <<< "$GOMOD_REQUIRES"

# 2. Resolve module metadata from `go list -m -json all` using pure awk (no jq/python dependency).
MODULES_PIPE="$(
    go list -m -json all | awk '
        function json_val(line,    idx, rest) {
            idx = index(line, ":")
            if (idx == 0) return ""
            rest = substr(line, idx + 1)
            gsub(/^[ \t]+|[ \t,]+$/, "", rest)
            if (rest ~ /^".*"$/) {
                rest = substr(rest, 2, length(rest) - 2)
            }
            return rest
        }
        function emit() {
            if (path == "") return
            eff_dir = dir
            if (eff_dir == "" && r_dir != "") eff_dir = r_dir
            eff_ver = ver
            if (eff_ver == "" && r_ver != "") eff_ver = r_ver
            if (eff_ver == "") eff_ver = "local"
            printf "%s|%s|%s|%s\n", is_main, path, eff_ver, eff_dir
        }
        BEGIN {
            depth = 0
            in_replace = 0
            path = ""; ver = ""; dir = ""; is_main = "false"
            r_ver = ""; r_dir = ""
        }
        /^[ \t]*\{/ {
            if (depth == 0) {
                path = ""; ver = ""; dir = ""; is_main = "false"
                r_ver = ""; r_dir = ""
                in_replace = 0
            }
            depth++
            next
        }
        /^[ \t]*\}/ {
            depth--
            if (depth == 1 && in_replace) {
                in_replace = 0
            } else if (depth == 0) {
                emit()
            }
            next
        }
        {
            if (depth == 1) {
                if ($0 ~ /^[ \t]*"Replace":[ \t]*\{/) {
                    in_replace = 1
                    depth++
                    next
                }
                if ($0 ~ /^[ \t]*"Path":/) path = json_val($0)
                else if ($0 ~ /^[ \t]*"Version":/) ver = json_val($0)
                else if ($0 ~ /^[ \t]*"Dir":/) dir = json_val($0)
                else if ($0 ~ /^[ \t]*"Main":/) is_main = json_val($0)
            } else if (depth == 2 && in_replace) {
                if ($0 ~ /^[ \t]*"Version":/) r_ver = json_val($0)
                else if ($0 ~ /^[ \t]*"Dir":/) r_dir = json_val($0)
            }
        }
    '
)"

MAIN_MODULE="$(printf '%s\n' "$MODULES_PIPE" | awk -F'|' '$1 == "true" { print $2; exit }')"
COMPILED_MODS="$(go list -deps -f '{{if .Module}}{{.Module.Path}}{{end}}' ./... | grep -v '^$' || true)"
TEST_COMPILED_MODS="$(go list -test -deps -f '{{if .Module}}{{.Module.Path}}{{end}}' ./... | grep -v '^$' || true)"

TARGET_MODULES="$(
    {
        printf '%s\n' "$MAIN_MODULE"
        printf '%s\n' "$GOMOD_REQUIRES"
        printf '%s\n' "$COMPILED_MODS"
        printf '%s\n' "$TEST_COMPILED_MODS"
    } | awk 'NF > 0 && !seen[$0]++' | sort
)"

classify_license_file() {
    local file="$1"
    local text
    text="$(tr '\r\n\t' '   ' < "$file" | tr -s ' ')"

    # Forbidden checks FIRST so dual/FSL-*-MIT or copyleft notices never pass as permissive.
    if printf '%s' "$text" | grep -qiE 'GNU (Affero |Lesser |Library )?General Public License|(^|[^a-z0-9])(A|L)?GPL(-?[0-9]+(\.[0-9]+)?|v[0-9]+)?([^a-z0-9]|$)|Mozilla Public License|(^|[^a-z0-9])MPL-?[0-9]+(\.[0-9]+)?([^a-z0-9]|$)|Functional Source License|(^|[^a-z0-9])FSL-[0-9]+\.[0-9]+|Common Development and Distribution License|(^|[^a-z0-9])CDDL(-[0-9.]+)?([^a-z0-9]|$)|Eclipse Public License|(^|[^a-z0-9])EPL-[0-9.]+([^a-z0-9]|$)'; then
        echo "FORBIDDEN"
        return 0
    fi

    # Permissive checks (exact deterministic text matching).
    if printf '%s' "$text" | grep -qi 'Apache License' && printf '%s' "$text" | grep -qi 'Version 2\.0'; then
        echo "Apache-2.0"
        return 0
    fi

    if printf '%s' "$text" | grep -qi 'Zero-Clause BSD'; then
        echo "0BSD"
        return 0
    fi

    if printf '%s' "$text" | grep -qi 'Permission to use, copy, modify, and/or distribute this software for any purpose with or without fee is hereby granted'; then
        if printf '%s' "$text" | grep -qi 'provided that the above copyright notice and this permission notice appear in all copies'; then
            echo "ISC"
        else
            echo "0BSD"
        fi
        return 0
    fi

    if printf '%s' "$text" | grep -qi 'Permission is hereby granted, free of charge, to any person obtaining a copy' && printf '%s' "$text" | grep -qi 'THE SOFTWARE IS PROVIDED "AS IS"'; then
        echo "MIT"
        return 0
    fi

    if printf '%s' "$text" | grep -qi 'Redistribution and use in source and binary forms, with or without modification' && printf '%s' "$text" | grep -qi 'Redistributions of source code must retain'; then
        if printf '%s' "$text" | grep -qiE 'Neither the names? of'; then
            echo "BSD-3-Clause"
        else
            echo "BSD-2-Clause"
        fi
        return 0
    fi

    if printf '%s' "$text" | grep -qiE 'This is free and unencumbered software released into the public domain|SQLite Is Public Domain'; then
        echo "Unlicense"
        return 0
    fi

    echo "UNKNOWN"
}

audit_module_dir() {
    local mod_dir="$1"
    local has_primary=0
    local candidate_files=()
    local f base

    shopt -s nullglob
    for f in "$mod_dir"/*; do
        [[ -f "$f" ]] || continue
        base="$(basename "$f")"
        if [[ "$base" =~ ^([Ll][Ii][Cc][Ee][Nn][CcSs][Ee]|[Cc][Oo][Pp][Yy][Ii][Nn][Gg]|[Uu][Nn][Ll][Ii][Cc][Ee][Nn][CcSs][Ee])($|\.|-) ]]; then
            if [[ "$base" == "LICENSE" || "$base" == "LICENSE.txt" || "$base" == "LICENSE.md" || "$base" == "LICENCE" || "$base" == "LICENCE.txt" || "$base" == "COPYING" || "$base" == "COPYING.txt" || "$base" == "UNLICENSE" || "$base" == "UNLICENSE.txt" ]]; then
                has_primary=1
            fi
            candidate_files+=("$f")
        fi
    done
    shopt -u nullglob

    if [[ ${#candidate_files[@]} -eq 0 ]]; then
        echo "MISSING_LICENSE"
        return 1
    fi

    local detected=()
    local cls
    for f in "${candidate_files[@]}"; do
        base="$(basename "$f")"
        # Skip third-party attribution inventory markdown and logo URL files when a primary LICENSE exists.
        if [[ "$has_primary" -eq 1 && ( "$base" == "LICENSE-3RD-PARTY.md" || "$base" == "LICENSE-LOGO" ) ]]; then
            continue
        fi
        cls="$(classify_license_file "$f")"
        if [[ "$cls" == "FORBIDDEN" ]]; then
            echo "FORBIDDEN ($base)"
            return 1
        fi
        if [[ "$cls" == "UNKNOWN" ]]; then
            echo "UNKNOWN ($base)"
            return 1
        fi
        local already=0 existing
        for existing in "${detected[@]:-}"; do
            if [[ "$existing" == "$cls" ]]; then
                already=1
                break
            fi
        done
        if [[ "$already" -eq 0 ]]; then
            detected+=("$cls")
        fi
    done

    if [[ ${#detected[@]} -eq 0 ]]; then
        echo "MISSING_LICENSE"
        return 1
    fi

    local IFS=","
    echo "${detected[*]}"
    return 0
}

failures=0
audited_count=0

printf "%-44s %-36s %-26s %s\n" "MODULE" "VERSION" "LICENSE" "STATUS"
printf "%-44s %-36s %-26s %s\n" "------" "-------" "-------" "------"

while IFS= read -r target_mod; do
    [[ -z "$target_mod" ]] && continue

    if [[ "$target_mod" =~ $FORBIDDEN_MOD_REGEX ]]; then
        printf "%-44s %-36s %-26s %s\n" "$target_mod" "unknown" "FORBIDDEN_MODULE" "FAIL"
        failures=$((failures + 1))
        audited_count=$((audited_count + 1))
        continue
    fi

    matched_line="$(printf '%s\n' "$MODULES_PIPE" | awk -F'|' -v m="$target_mod" '$2 == m { print $0; exit }')"
    if [[ -z "$matched_line" ]]; then
        printf "%-44s %-36s %-26s %s\n" "$target_mod" "missing" "NOT_IN_MODULE_LIST" "FAIL"
        failures=$((failures + 1))
        audited_count=$((audited_count + 1))
        continue
    fi

    mod_ver="$(printf '%s' "$matched_line" | awk -F'|' '{ print $3 }')"
    mod_dir="$(printf '%s' "$matched_line" | awk -F'|' '{ print $4 }')"

    if [[ -z "$mod_dir" || ! -d "$mod_dir" ]]; then
        printf "%-44s %-36s %-26s %s\n" "$target_mod" "$mod_ver" "NOT_DOWNLOADED" "FAIL"
        failures=$((failures + 1))
        audited_count=$((audited_count + 1))
        continue
    fi

    if lic_summary="$(audit_module_dir "$mod_dir")"; then
        status="PASS"
    else
        status="FAIL"
        failures=$((failures + 1))
    fi

    printf "%-44s %-36s %-26s %s\n" "$target_mod" "$mod_ver" "$lic_summary" "$status"
    audited_count=$((audited_count + 1))
done <<< "$TARGET_MODULES"

echo ""
echo "Audited $audited_count module(s) (allowed: Apache-2.0, MIT, BSD-2-Clause, BSD-3-Clause, ISC, Unlicense, 0BSD)."

if [[ "$audited_count" -lt 2 ]]; then
    echo "ERROR: expected main module plus dependencies to be audited, got $audited_count" >&2
    exit 1
fi

if [[ "$failures" -gt 0 ]]; then
    echo "ERROR: license audit failed with $failures violation(s)." >&2
    exit 1
fi

echo "License audit PASSED: 0 forbidden or unrecognized licenses."

if [[ -f "$ROOT_DIR/web/package-lock.json" ]]; then
    if command -v node >/dev/null 2>&1; then
        echo ""
        node "$ROOT_DIR/web/scripts/audit-npm-licenses.mjs"
    else
        echo "Skipping NPM license audit ('node' not found in PATH)."
    fi
fi
