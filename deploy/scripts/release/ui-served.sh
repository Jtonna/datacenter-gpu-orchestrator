#!/bin/bash
# Proof that the web application SERVED by a scheduler loads and draws.
# It downloads the page code from the server itself (index.html, app.js and every module they import),
# then runs the screen check on exactly those files, with the same server's real API answers.
# usage: ui_served.sh <base url> [extra args for ui-exec, e.g. --tiles 8 --reserved]
# With NODE_DOCKER_NET set, node runs in a container on that Docker network (for an isolated throwaway).
BASE=${1%/}; shift
W=$(mktemp -d /tmp/uiserved.XXXXXX); mkdir -p $W/internal/api/ui $W/scripts
cp ${UI_EXEC:?} $W/scripts/
cat > $W/mirror.mjs <<'JS'
// Mirror /ui/ from a server: start at index.html and app.js, follow every static and dynamic import of a relative path.
import { mkdirSync, writeFileSync } from 'node:fs';
import path from 'node:path';
const base = process.argv[2], out = process.argv[3];
const seen = new Set(), queue = ['index.html', 'app.js'];
let n = 0, bytes = 0;
while (queue.length) {
  const rel = queue.shift();
  if (seen.has(rel)) continue;
  seen.add(rel);
  const r = await fetch(base + '/ui/' + rel);
  if (!r.ok) { console.log('MISSING', rel, r.status); process.exitCode = 2; continue; }
  const text = await r.text();
  const file = path.join(out, rel);
  mkdirSync(path.dirname(file), { recursive: true });
  writeFileSync(file, text);
  n++; bytes += text.length;
  if (rel.endsWith('.html')) {
    for (const m of text.matchAll(/(?:src|href)="([^"]+\.(?:js|mjs|css))"/g)) {
      const t = m[1].replace(/^\/ui\//, '').replace(/^\.\//, '');
      if (!/^https?:/.test(t)) queue.push(path.posix.normalize(t));
    }
  }
  if (rel.endsWith('.js') || rel.endsWith('.mjs')) {
    const dir = path.posix.dirname(rel);
    for (const m of text.matchAll(/(?:import|export)\s[^'"`;]*?from\s*['"](\.{1,2}\/[^'"]+)['"]|import\s*['"](\.{1,2}\/[^'"]+)['"]|import\(\s*['"](\.{1,2}\/[^'"]+)['"]\s*\)/g)) {
      queue.push(path.posix.normalize(path.posix.join(dir, m[1] || m[2] || m[3])));
    }
  }
}
console.log('mirrored', n, 'files,', bytes, 'bytes from', base + '/ui/');
JS
run() {
  if [ -n "$NODE_DOCKER_NET" ]; then docker run --rm --network "$NODE_DOCKER_NET" -v $W:/w -w /w node:22-slim node "$@"; else (cd $W && node "$@"); fi
}
run mirror.mjs "$BASE" internal/api/ui
echo "-- parse every served module as the browser does"
bad=0
for f in $(cd $W/internal/api/ui && find . -name '*.js' | sort); do
  cp $W/internal/api/ui/$f $W/check.mjs
  if ! (cd $W && node --check check.mjs) >/dev/null 2>$W/err.txt; then bad=$((bad+1)); echo "DOES NOT PARSE: $f: $(grep -m1 -E 'Error' $W/err.txt)"; fi
done
echo "modules that do not parse: $bad"
echo "-- load the start module and draw every screen with the served code and the server's real answers"
run scripts/ui-exec.mjs --base "$BASE" "$@" 2>&1 | cut -c1-260 | grep -v "^ok " | head -30
rc=${PIPESTATUS[0]}
echo "ui-exec exit=$rc"
rm -rf $W
[ $bad = 0 ] && [ $rc = 0 ] && echo "SERVED UI: PASS" || echo "SERVED UI: FAIL"
