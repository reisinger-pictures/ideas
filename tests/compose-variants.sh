#!/usr/bin/env bash
# Compose variants of the optional object storage.
#
#   1. The default stack resolves without an enabled object storage: local
#      operation is unchanged. Region and prefix defaults alone do not enable
#      it (config.ObjectStorage.Enabled); .env.example sets exactly those.
#   2. The object-storage overlay resolves with the settings and the test
#      profile still parses.
#
# Only `docker compose config` runs by default (no containers). Set
# COMPOSE_VARIANTS_UP=1 to also start the test profile without object storage
# and the overlay variant, wait for /healthz and shut both down again.
set -euo pipefail
cd "$(dirname "$0")/.."

if ! command -v docker >/dev/null 2>&1; then
  echo "SKIP: docker not on PATH"
  exit 0
fi

# Object storage is enabled by a target or credential, not by the region and
# prefix defaults. Keep this in sync with config.ObjectStorage.Enabled.
object_storage_configured() {
  local config=$1 field value
  for field in ENDPOINT BUCKET ACCESS_KEY SECRET_KEY; do
    value=$(awk -v key="IDEAS_OBJECT_STORAGE_$field:" '$1 == key {
      sub(/^[^:]*:[[:space:]]*/, ""); gsub(/"/, ""); print; exit
    }' <<<"$config")
    if [ -n "$value" ]; then
      return 0
    fi
  done
  return 1
}

default_config=$(docker compose --profile test config)
if object_storage_configured "$default_config"; then
  echo "FAIL: the default stack must not configure object storage"
  exit 1
fi

variant="docker compose -f compose.yaml -f tests/compose/object-storage.yaml --profile test"
variant_config=$($variant config)
for field in ENDPOINT BUCKET REGION PREFIX ACCESS_KEY SECRET_KEY; do
  if ! grep -q "IDEAS_OBJECT_STORAGE_$field" <<<"$variant_config"; then
    echo "FAIL: the object-storage variant misses IDEAS_OBJECT_STORAGE_$field"
    exit 1
  fi
done

if [ "${COMPOSE_VARIANTS_UP:-0}" = "1" ]; then
  # The plain stack proves that no object storage is needed to start; the
  # variant proves that a configured store is accepted without being reached.
  docker compose --profile test up -d --build test
  cleanup_local() { docker compose --profile test down -v; }
  trap cleanup_local EXIT
  curl -fsS --retry 30 --retry-connrefused --retry-delay 2 http://127.0.0.1:8081/healthz >/dev/null
  cleanup_local
  trap - EXIT

  $variant up -d --build test
  cleanup_variant() { $variant down -v; }
  trap cleanup_variant EXIT
  curl -fsS --retry 30 --retry-connrefused --retry-delay 2 http://127.0.0.1:8081/healthz >/dev/null
  cleanup_variant
  trap - EXIT
fi

echo "compose variants OK"
