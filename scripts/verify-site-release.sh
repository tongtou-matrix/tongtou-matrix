#!/usr/bin/env bash
# Split-repository static landing page verification gate for tongtoumatrix.com.
# Fails closed (exit 1) whenever the sibling site directory or any required
# release asset/metadata contract is missing, stale, or inconsistent.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
EXPECTED_VERSION="v1.1.1"
EXPECTED_SEMVER="1.1.1"

if [ "$#" -gt 1 ]; then
  echo "usage: $0 [site-dir]" >&2
  exit 1
fi

if [ "$#" -eq 1 ]; then
  if [ -z "$1" ]; then
    echo "ERROR: site directory argument must not be empty" >&2
    exit 1
  fi
  RAW_SITE_DIR="$1"
else
  RAW_SITE_DIR="$REPO_ROOT/../tongtou-matrix-site"
fi

if [ ! -d "$RAW_SITE_DIR" ]; then
  echo "ERROR: site directory does not exist: $RAW_SITE_DIR" >&2
  exit 1
fi
SITE_DIR="$(cd "$RAW_SITE_DIR" && pwd)"

REQUIRED_FILES=(
  "index.html"
  "styles.css"
  "app.js"
  "metal.js"
  "install.sh"
  "install-cn.sh"
  "install.ps1"
  "README.md"
)
for rel in "${REQUIRED_FILES[@]}"; do
  target="$SITE_DIR/$rel"
  if [ ! -f "$target" ] || [ ! -s "$target" ]; then
    echo "ERROR: required site file missing or empty: $target" >&2
    exit 1
  fi
done

if ! command -v node >/dev/null 2>&1; then
  echo "ERROR: node is required to validate site JS and JSON-LD" >&2
  exit 1
fi

node --check "$SITE_DIR/app.js"
node --check "$SITE_DIR/metal.js"

# 1. Version sync & active asset tags (v1.1.1 product markers required, stale v0.x forbidden;
#    static asset ?v= cache-busting tokens are decoupled from product semver).
node - "$SITE_DIR/index.html" "$EXPECTED_VERSION" <<'NODE'
const fs = require('fs');
const [htmlPath, expectedVersion] = process.argv.slice(2);
const raw = fs.readFileSync(htmlPath, 'utf8');
// Strip HTML comments so commented-out tags or markers cannot satisfy the gate.
const active = raw.replace(/<!--[\s\S]*?-->/g, '');

function parseAttrs(tag) {
  const attrs = Object.create(null);
  const body = tag.replace(/^<[A-Za-z0-9-]+\b/, '').replace(/\/?>$/, '');
  for (const m of body.matchAll(/(?:^|\s)([A-Za-z_:][A-Za-z0-9:._-]*)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>`]+)))?/g)) {
    const name = m[1].toLowerCase();
    const val = m[2] ?? m[3] ?? m[4] ?? '';
    if (!(name in attrs)) attrs[name] = val;
  }
  return attrs;
}

const activeLinks = [...active.matchAll(/<link\b[^>]*>/gi)].map(m => parseAttrs(m[0]));
const activeScripts = [...active.matchAll(/<script\b[^>]*>/gi)].map(m => parseAttrs(m[0]));
const activeAnchors = [...active.matchAll(/<a\b[^>]*>/gi)].map(m => parseAttrs(m[0]));

const expectedReleaseSuffix = `/releases/tag/${expectedVersion}`;
const hasActiveReleaseAnchor = activeAnchors.some(a => {
  const href = a.href || '';
  return href.endsWith(expectedReleaseSuffix) &&
    /^https:\/\/github\.com\/tongtou-matrix\/tongtou-matrix\/releases\/tag\/[^/?#]+$/.test(href);
});
if (!hasActiveReleaseAnchor) {
  console.error(`ERROR: active index.html missing active <a href="...${expectedReleaseSuffix}"> release link`);
  process.exit(1);
}

const hasActiveVerSpan = [...active.matchAll(/<span\b[^>]*>([^<]*)<\/span>/gi)].some(m => {
  const attrs = parseAttrs(m[0].slice(0, m[0].indexOf('>') + 1));
  return (attrs.class || '').split(/\s+/).includes('ver') && m[1].trim() === expectedVersion;
});
if (!hasActiveVerSpan) {
  console.error(`ERROR: active index.html missing active <span class="ver">${expectedVersion}</span>`);
  process.exit(1);
}

const hasActiveStylesheet = activeLinks.some(a =>
  (a.rel || '').toLowerCase().split(/\s+/).includes('stylesheet') &&
  /^(?:\.\/|\/)?styles\.css\?v=[A-Za-z0-9._-]+$/.test(a.href || '')
);
if (!hasActiveStylesheet) {
  console.error('ERROR: active index.html missing active <link rel="stylesheet" href="styles.css?v=...">');
  process.exit(1);
}

for (const jsAsset of ['app.js', 'metal.js']) {
  const escaped = jsAsset.replace('.', '\\.');
  const re = new RegExp(`^(?:\\.\\/|\\/)?${escaped}\\?v=[A-Za-z0-9._-]+$`);
  if (!activeScripts.some(a => re.test(a.src || ''))) {
    console.error(`ERROR: active index.html missing active <script src="${jsAsset}?v=...">`);
    process.exit(1);
  }
}
NODE

for check_file in "$SITE_DIR/index.html" "$SITE_DIR/styles.css" "$SITE_DIR/app.js" "$SITE_DIR/metal.js"; do
  if grep -Eq '(^|[^A-Za-z0-9_])v0\.[0-9]+(\.[0-9]+)?|\?v=0\.' "$check_file"; then
    echo "ERROR: stale v0.x reference found in $check_file" >&2
    exit 1
  fi
done

# 2. Static bilingual brand identity, canonical link, JSON-LD, license & anti-AdTech disambiguation
for required_html in \
  "通透矩阵" \
  "Tongtou Matrix" \
  '<link rel="canonical" href="https://tongtoumatrix.com/">' \
  "FSL-1.1-Apache-2.0" \
  "纯本地软件研发协同工具" \
  "通投矩阵" \
  "sha256_16" \
  "Deep Research"; do
  if ! grep -Fq "$required_html" "$SITE_DIR/index.html"; then
    echo "ERROR: index.html missing required static brand/disambiguation/bridge marker: $required_html" >&2
    exit 1
  fi
done

# Parse and validate JSON-LD SoftwareApplication + SoftwareSourceCode in index.html
node - "$SITE_DIR/index.html" "$EXPECTED_SEMVER" <<'NODE'
const fs = require('fs');
const [htmlPath, expectedSemver] = process.argv.slice(2);
const html = fs.readFileSync(htmlPath, 'utf8');
const matches = [...html.matchAll(/<script\s+type=["']application\/ld\+json["'][^>]*>([\s\S]*?)<\/script>/gi)];
if (matches.length === 0) {
  console.error('ERROR: missing <script type="application/ld+json"> in index.html');
  process.exit(1);
}
const nodes = [];
for (const m of matches) {
  let parsed;
  try {
    parsed = JSON.parse(m[1]);
  } catch (err) {
    console.error('ERROR: invalid JSON-LD syntax:', err.message);
    process.exit(1);
  }
  if (Array.isArray(parsed['@graph'])) {
    nodes.push(...parsed['@graph']);
  } else if (Array.isArray(parsed)) {
    nodes.push(...parsed);
  } else {
    nodes.push(parsed);
  }
}
const app = nodes.find(n => n && n['@type'] === 'SoftwareApplication');
const src = nodes.find(n => n && n['@type'] === 'SoftwareSourceCode');
if (!app) {
  console.error('ERROR: JSON-LD missing @type SoftwareApplication');
  process.exit(1);
}
if (!src) {
  console.error('ERROR: JSON-LD missing @type SoftwareSourceCode');
  process.exit(1);
}
if (app.name !== '通透矩阵 Tongtou Matrix') {
  console.error('ERROR: SoftwareApplication.name must be "通透矩阵 Tongtou Matrix", got:', app.name);
  process.exit(1);
}
if (app.url !== 'https://tongtoumatrix.com/') {
  console.error('ERROR: SoftwareApplication.url must be "https://tongtoumatrix.com/", got:', app.url);
  process.exit(1);
}
const expectedLicense = 'https://github.com/tongtou-matrix/tongtou-matrix/blob/main/LICENSE';
if (app.license !== expectedLicense) {
  console.error('ERROR: SoftwareApplication.license mismatch:', app.license);
  process.exit(1);
}
const sameAs = Array.isArray(app.sameAs) ? app.sameAs : [];
for (const url of [
  'https://github.com/tongtou-matrix/tongtou-matrix',
  'https://gitee.com/tongtou-matrix/tongtou-matrix',
  'https://www.npmjs.com/package/tongtou-matrix'
]) {
  if (!sameAs.includes(url)) {
    console.error('ERROR: SoftwareApplication.sameAs missing:', url);
    process.exit(1);
  }
}
const appText = `${app.description || ''} ${app.disambiguatingDescription || ''}`;
if (!appText.includes('FSL-1.1-Apache-2.0') || !appText.includes('通投矩阵')) {
  console.error('ERROR: SoftwareApplication description must state FSL-1.1-Apache-2.0 and anti-AdTech disambiguation');
  process.exit(1);
}
if (app.softwareVersion && app.softwareVersion !== expectedSemver) {
  console.error('ERROR: SoftwareApplication.softwareVersion mismatch:', app.softwareVersion);
  process.exit(1);
}
if (src.codeRepository !== 'https://github.com/tongtou-matrix/tongtou-matrix') {
  console.error('ERROR: SoftwareSourceCode.codeRepository mismatch:', src.codeRepository);
  process.exit(1);
}
NODE

# 3. Honest copy & Windows command alignment
for check_file in "$SITE_DIR/index.html" "$SITE_DIR/app.js"; do
  if grep -Eq '根治幻觉|根治幻覺|1000\s*(个|篇)?\s*网页|1,?000\s+web\s*pages' "$check_file"; then
    echo "ERROR: prohibited absolute hallucination or unverified webpage-count claim in $check_file" >&2
    exit 1
  fi
done
if ! grep -Fq "交叉核验关键结论" "$SITE_DIR/app.js"; then
  echo "ERROR: app.js missing calibrated '交叉核验关键结论' phrasing" >&2
  exit 1
fi

if grep -Fq "web --open" "$SITE_DIR/install.ps1"; then
  echo "ERROR: site install.ps1 must not recommend 'web --open' on Windows CLI" >&2
  exit 1
fi
for installer in install.sh install-cn.sh; do
  bash -n "$SITE_DIR/$installer"
  cmp "$SITE_DIR/$installer" "$(dirname "$0")/$installer" || {
    echo "ERROR: installer copy differs from source: $installer" >&2
    exit 1
  }
done

for ps_marker in '.\tongtou.exe --version' '.\tongtou.exe --help' "${EXPECTED_VERSION}" '.\tongtou.exe web' 'WSL2'; do
  if ! grep -Fq "$ps_marker" "$SITE_DIR/install.ps1"; then
    echo "ERROR: site install.ps1 missing required Windows CLI marker: $ps_marker" >&2
    exit 1
  fi
done

# Verify UTF-8 BOM on PowerShell 5.1 script and parity with repo scripts/install.ps1
BOM_HEX="$(LC_ALL=C head -c 3 "$SITE_DIR/install.ps1" | od -An -tx1 | tr -d ' \n')"
if [ "$BOM_HEX" != "efbbbf" ]; then
  echo "ERROR: site install.ps1 is missing required UTF-8 BOM (efbbbf, got $BOM_HEX)" >&2
  exit 1
fi
if [ -f "$REPO_ROOT/scripts/install.ps1" ] && ! cmp -s "$REPO_ROOT/scripts/install.ps1" "$SITE_DIR/install.ps1"; then
  echo "ERROR: site install.ps1 drifted from $REPO_ROOT/scripts/install.ps1" >&2
  exit 1
fi

# 4. Emit deterministic SHA-256 manifest of site files
sha256_file() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  else
    shasum -a 256 "$1" | awk '{print $1}'
  fi
}

echo "Verified site release ($EXPECTED_VERSION) at: $SITE_DIR"
echo "=== SHA-256 Manifest ==="
(
  cd "$SITE_DIR"
  find . -type f \
    ! -path './.git/*' \
    ! -name '.DS_Store' \
    | sed 's|^\./||' \
    | LC_ALL=C sort \
    | while IFS= read -r rel; do
        digest="$(sha256_file "$rel")"
        printf '%s  %s\n' "$digest" "$rel"
      done
)
