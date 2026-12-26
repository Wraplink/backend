#!/usr/bin/env bash
# Offline preflight for the combined release, before migrate up.
set -euo pipefail
cd "$(dirname "$0")/.."
export LC_ALL=C
diff -u <(awk '{print $2}' scripts/edge-release.sha256 | sort) <(printf '%s\n' migrations/*.sql | sort)
sha256sum --quiet --check scripts/edge-release.sha256
echo 'Verified the reviewed migration set through 149'
