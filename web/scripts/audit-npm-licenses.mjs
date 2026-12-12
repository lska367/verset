#!/usr/bin/env node
/**
 * Verset ADR-004 NPM Permissive Supply-Chain License Audit.
 *
 * Scans every package entry (direct, transitive, dev, and optional) in web/package-lock.json
 * and enforces the strict permissive-only allowlist:
 *   MIT, Apache-2.0, BSD-2-Clause, BSD-3-Clause, ISC, 0BSD, Unlicense, CC0-1.0, BlueOak-1.0.0, Python-2.0
 *
 * Fails immediately with non-zero exit code if any package carries GPL, LGPL, AGPL, MPL,
 * FSL, CDDL, EPL, or any missing/unrecognized license.
 */

import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const ALLOWED_LICENSES = new Set([
  'MIT',
  'Apache-2.0',
  'BSD-2-Clause',
  'BSD-3-Clause',
  'ISC',
  '0BSD',
  'Unlicense',
  'CC0-1.0',
  'BlueOak-1.0.0',
  'Python-2.0',
]);

// Forbidden copyleft / Fair Source / weak-copyleft families (checked FIRST).
const FORBIDDEN_LICENSE_RE =
  /(^|[^A-Za-z0-9])(A?GPL|LGPL|MPL|FSL|CDDL|EPL)([-_.\s/]*[0-9]|[^A-Za-z0-9]|$)/i;

function resolveLockfilePath() {
  const customFlag = process.argv.find((arg) => arg.startsWith('--lockfile='));
  if (customFlag) {
    return path.resolve(customFlag.slice('--lockfile='.length));
  }
  const scriptDir = path.dirname(fileURLToPath(import.meta.url));
  return path.resolve(scriptDir, '..', 'package-lock.json');
}

function extractRawLicense(entry) {
  if (typeof entry.license === 'string' && entry.license.trim() !== '') {
    return entry.license.trim();
  }
  if (Array.isArray(entry.licenses) && entry.licenses.length > 0) {
    const types = entry.licenses
      .map((item) => (item && typeof item.type === 'string' ? item.type.trim() : ''))
      .filter(Boolean);
    if (types.length > 0) {
      return types.join(' OR ');
    }
  }
  return '';
}

function evaluateLicenseExpression(rawLicense) {
  if (!rawLicense) {
    return { ok: false, reason: 'MISSING_LICENSE' };
  }
  if (FORBIDDEN_LICENSE_RE.test(rawLicense)) {
    return { ok: false, reason: `FORBIDDEN_LICENSE (${rawLicense})` };
  }

  // Normalize simple SPDX expressions like "(MIT OR Apache-2.0)" or "MIT AND BSD-3-Clause".
  const stripped = rawLicense.replace(/[()]/g, ' ').trim();
  const tokens = stripped
    .split(/\s+(?:OR|AND)\s+/i)
    .map((t) => t.trim())
    .filter(Boolean);

  if (tokens.length === 0) {
    return { ok: false, reason: `UNRECOGNIZED_LICENSE (${rawLicense})` };
  }

  for (const token of tokens) {
    if (FORBIDDEN_LICENSE_RE.test(token)) {
      return { ok: false, reason: `FORBIDDEN_LICENSE (${rawLicense})` };
    }
    if (!ALLOWED_LICENSES.has(token)) {
      return { ok: false, reason: `UNRECOGNIZED_OR_NON_PERMISSIVE (${rawLicense})` };
    }
  }

  return { ok: true, licenses: tokens };
}

function main() {
  const lockfilePath = resolveLockfilePath();
  if (!fs.existsSync(lockfilePath)) {
    console.error(`ERROR: package-lock.json not found at ${lockfilePath}`);
    process.exit(1);
  }

  let lockData;
  try {
    lockData = JSON.parse(fs.readFileSync(lockfilePath, 'utf8'));
  } catch (err) {
    console.error(`ERROR: failed to parse ${lockfilePath}: ${err.message}`);
    process.exit(1);
  }

  const packages = lockData.packages;
  if (!packages || typeof packages !== 'object') {
    console.error('ERROR: package-lock.json missing top-level "packages" map (expected lockfileVersion >= 2)');
    process.exit(1);
  }

  const entries = Object.entries(packages);
  let auditedCount = 0;
  const licenseCounts = new Map();
  const violations = [];

  for (const [pkgPath, pkgMeta] of entries) {
    if (pkgPath === '') {
      // Check root manifest license if declared, without failing if private workspace omits it.
      if (pkgMeta && typeof pkgMeta.license === 'string' && pkgMeta.license.trim() !== '') {
        const rootCheck = evaluateLicenseExpression(pkgMeta.license.trim());
        if (!rootCheck.ok) {
          violations.push({ pkg: '(root)', version: pkgMeta.version || '0.0.0', reason: rootCheck.reason });
        }
      }
      continue;
    }

    if (!pkgMeta || typeof pkgMeta !== 'object') {
      continue;
    }
    if (pkgMeta.link === true) {
      continue;
    }

    auditedCount += 1;
    const rawLicense = extractRawLicense(pkgMeta);
    const verdict = evaluateLicenseExpression(rawLicense);
    const version = pkgMeta.version || 'unknown';

    if (!verdict.ok) {
      violations.push({
        pkg: pkgPath,
        version,
        reason: verdict.reason,
      });
    } else {
      for (const lic of verdict.licenses) {
        licenseCounts.set(lic, (licenseCounts.get(lic) || 0) + 1);
      }
    }
  }

  if (auditedCount === 0) {
    console.error('ERROR: no dependency packages found in package-lock.json');
    process.exit(1);
  }

  console.log(`Audited ${auditedCount} npm package(s) from ${lockfilePath}`);
  const summaryParts = [...licenseCounts.entries()]
    .sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]))
    .map(([lic, count]) => `${lic}: ${count}`);
  console.log(`License breakdown: ${summaryParts.join(', ')}`);

  if (violations.length > 0) {
    console.error(`\nERROR: found ${violations.length} license violation(s):`);
    for (const v of violations) {
      console.error(`  - ${v.pkg}@${v.version}: ${v.reason}`);
    }
    process.exit(1);
  }

  console.log('NPM license audit PASSED: 100% permissive dependencies.');
}

main();
