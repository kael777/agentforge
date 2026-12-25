#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"

(
  cd "${ROOT_DIR}/backend/api"
  go test ./...
)

(
  cd "${ROOT_DIR}/backend/ws"
  go test ./...
)

(
  cd "${ROOT_DIR}/backend/investigator"
  go test ./...
)

(
  cd "${ROOT_DIR}/frontend/web"
  npm run test
)
