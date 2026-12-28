#!/bin/bash
# The real-app check of ki (.ki/app.json). Runs the dashboard with the fake controller of the e2e tests; no real Atlas.
set -euo pipefail
cd "$(dirname "$0")/.."
main=$(git worktree list --porcelain | sed -n '1s/^worktree //p')
# Dependencies for a ticket folder: a quick copy from the main checkout, only when the lock file is the same.
copy() {   # folder, lock file
  [[ -d $1 ]] && return
  [[ -d $main/$1 ]] && cmp -s "$2" "$main/$2" || { echo "$1 is missing: run devsetup in this folder first" >&2; exit 1; }
  cp -Rc "$main/$1" "$1"
}

# Test-only values, the same as in dashboard/tests/e2e/env.ts
export ATLAS_API_TOKEN=e2e-test-token-0123456789abcdef0123456789abcdef
case ${1:-} in
  setup) copy dashboard/node_modules dashboard/package-lock.json; cd dashboard; npm run build -- --webpack ;;   # Turbopack cannot build in the sandbox
  start)
    cd dashboard
    FAKE_CONTROLLER_PORT=19100 node tests/e2e/fake-controller.mjs &
    ATLAS_DASHBOARD_ADDR='[::1]:13100' ATLAS_CONTROLLER_URL=http://127.0.0.1:19100 \
    ATLAS_DASHBOARD_PASSWORD_HASH='scrypt$N=16384,r=8,p=1$VK5Mvf9CwCYYsKu8u+EQHw==$RY0INkoI8S9Uk6taUgxBn9PxP8rSvAUs0kWda11tKqA=' exec node scripts/start.mjs ;;
esac
