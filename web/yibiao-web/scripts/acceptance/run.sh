#!/bin/sh
set -eu
umask 077

if [ "$#" -lt 3 ]; then
  printf '%s\n' 'Usage: run.sh WEB_SOURCE_ROOT APPROVED_ENV_TEST OUTPUT_DIR [technical|business|full|all] [--parse-only]' >&2
  exit 2
fi
source_root=$(cd "$1" && pwd)
env_test=$2
output=$3
case_name=${4:-all}
parse_only=${5:-}
script_dir=$(CDPATH='' cd "$(dirname "$0")" && pwd)

# Guard against hitting a provider, deployment, or directory by accident.
if [ "$parse_only" != "--parse-only" ]; then
  python3 - "$script_dir" "$env_test" <<'PY'
import sys
from pathlib import Path
sys.path.insert(0, sys.argv[1])
from acceptance import Failed, load_model
try:
    load_model(Path(sys.argv[2]))
except Failed as error:
    raise SystemExit(str(error)) from None
PY
fi

run_root=$(mktemp -d "${TMPDIR:-/tmp}/openbidkit-model-run.XXXXXXXX")
project=openbidkit-bid-qa-$(openssl rand -hex 6)
export YIBIAO_SECRET_DIR="$run_root/secret"
export YIBIAO_WEB_PORT=$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1])')
export YIBIAO_PUBLIC_URL="http://127.0.0.1:$YIBIAO_WEB_PORT"
export YIBIAO_WEB_VERSION=0.1.0-web-acceptance
compose=$source_root/yibiao-web/deploy/compose.web.yml
override=$run_root/loopback.yml
cat > "$override" <<'YAML'
services:
  api:
    environment:
      APP_ENV: dev
YAML
compose_qa() {
  docker compose -p "$project" -f "$compose" -f "$override" "$@"
}
cleanup() {
  compose_qa down --volumes --remove-orphans >/dev/null 2>&1 || true
  rm -rf "$run_root"
}
trap cleanup EXIT HUP INT TERM
mkdir -m 700 "$YIBIAO_SECRET_DIR"
for name in postgres_password jwt_secret secrets_key bootstrap_admin_password agent_internal_token; do
  openssl rand -hex 32 > "$YIBIAO_SECRET_DIR/$name"
  chmod 0444 "$YIBIAO_SECRET_DIR/$name"
done

compose_qa config --quiet
if ! compose_qa up --build --wait --wait-timeout 180 -d; then
  compose_qa logs --no-color --tail 35 api agent render db >&2
  exit 1
fi

set -- --base "$YIBIAO_PUBLIC_URL" --password-file "$YIBIAO_SECRET_DIR/bootstrap_admin_password" \
  --env-test "$env_test" --output "$output" --case "${case_name:-all}"
if [ "$parse_only" = "--parse-only" ]; then
  set -- "$@" --parse-only
fi
python3 "$script_dir/acceptance.py" "$@"
