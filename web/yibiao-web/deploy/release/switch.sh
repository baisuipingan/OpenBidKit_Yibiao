#!/usr/bin/env bash
set -euo pipefail
root=/opt/openbidkit-web-migration
release="$root/releases/0.1.52-web"
site=/opt/1panel/www/openbidkit-web-migration
api=openbidkit-migration-api
agent=openbidkit-migration-agent
render=openbidkit-migration-render
rollback_suffix=pre0520

case "${1:-}" in
  stage)
    active=$(docker exec openbidkit-migration-db sh -c 'psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -Atc "select count(*) from task_runs where status in ('\''running'\'','\''pending'\'','\''waiting'\'')"')
    test "$active" = 0
    umask 077
    docker exec openbidkit-migration-db sh -c 'pg_dump -Fc -U "$POSTGRES_USER" "$POSTGRES_DB"' > "$release/pre-release.pg"
    test -s "$release/pre-release.pg"
    tar -C "$root/data" -czf "$release/pre-release-assets.tar.gz" assets
    cp -p "$site/index.html" "$release/previous-index.html"
    tar -C "$root/data" -czf "$release/pre-release-agent.tar.gz" agent
    install -d -m 755 "$release/dist"
    chmod 755 "$release" "$release/dist" "$release/agent" "$release/agent/src" "$release/agent/desktop"
    chmod 644 "$release/agent/package.json" "$release/agent/package-lock.json" \
      "$release"/agent/src/*.mjs "$release"/agent/desktop/*.cjs
    test -f "$release/agent/node_modules/ajv/package.json"
    tar -xzf "$release/web-dist.tar.gz" --no-same-owner --warning=no-unknown-keyword -C "$release/dist"
    chmod 755 "$release/yibiao-api"
    chmod 644 "$release/source.tar.gz"
    rsync -rt --chmod=D755,F644 "$release/dist/assets/" "$site/assets/"
    ;;
  start)
    tar -tzf "$release/pre-release-assets.tar.gz" >/dev/null
    tar -tzf "$release/pre-release-agent.tar.gz" >/dev/null
    active=$(docker exec openbidkit-migration-db sh -c 'psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -Atc "select count(*) from task_runs where status in ('\''running'\'','\''pending'\'','\''waiting'\'')"')
    test "$active" = 0
    test -s "$release/render/src/word-layout.js"
    test -s "$release/render/src/index.mjs"
    test -s "$release/render/src/word-chrome.mjs"
    test -s "$release/render/src/chrome/index.mjs"
    test -x "$release/openxml/openxmlhelper"
    for service in "$api" "$agent" "$render"; do
      if docker container inspect "$service-$rollback_suffix" >/dev/null 2>&1; then
        echo "Rollback container already exists: $service-$rollback_suffix" >&2
        exit 1
      fi
    done
    rollback() { bash "$0" rollback; }
    trap rollback ERR
    docker rename "$api" "$api-$rollback_suffix"
    docker rename "$agent" "$agent-$rollback_suffix"
    docker rename "$render" "$render-$rollback_suffix"
    docker stop "$api-$rollback_suffix" "$agent-$rollback_suffix" "$render-$rollback_suffix" >/dev/null
    docker run -d --name "$render" --network openbidkit-migration --network-alias render \
      --restart unless-stopped --log-driver json-file --log-opt max-size=20m --log-opt max-file=4 --read-only --tmpfs /tmp:rw,nosuid,nodev,mode=1777 \
      --cap-drop ALL --security-opt no-new-privileges --user 1000:1000 --init \
      --memory 800m --cpus 1 --workdir /sidecar --env-file "$root/agent.env" \
      -e RENDER_HOST=0.0.0.0 -e PLAYWRIGHT_BROWSERS_PATH=/browsers -e MERMAID_SCRIPT=/mermaid/mermaid.min.js -e HOME=/tmp \
      -v /opt/yibiao-dev/workspace/.cache/ms-playwright:/browsers:ro \
      -v /opt/yibiao-dev/workspace/client/node_modules/mermaid/dist:/mermaid:ro \
      -v /opt/yibiao-dev/workspace/yibiao-web/sidecars/render/node_modules:/sidecar/node_modules:ro \
      -v "$release/render/src:/sidecar/src:ro" \
      --entrypoint /usr/local/bin/node openbidkit-migration-render:local src/index.mjs >/dev/null
    docker run -d --name "$agent" --network openbidkit-migration --network-alias agent \
      --restart unless-stopped --log-driver json-file --log-opt max-size=20m --log-opt max-file=4 --read-only --tmpfs /tmp:rw,nosuid,nodev,mode=1777 \
      --cap-drop ALL --security-opt no-new-privileges --user 1000:1000 --init \
      --memory 600m --cpus 1 --workdir /sidecar --env-file "$root/agent.env" -e AGENT_HOST=0.0.0.0 -e AGENT_WORKSPACE_ROOT=/data/agent \
      -v "$root/data/agent:/data/agent" \
      -v "$release/agent:/sidecar:ro" --entrypoint /usr/local/bin/node \
      yibiao-dev:latest src/index.mjs >/dev/null
    docker run -d --name "$api" --network openbidkit-migration --network-alias api \
      --restart unless-stopped --log-driver json-file --log-opt max-size=20m --log-opt max-file=4 --read-only --tmpfs /tmp:rw,nosuid,nodev,mode=1777 \
      --cap-drop ALL --security-opt no-new-privileges --user 1000:1000 --init \
      --memory 800m --cpus 1 --env-file "$root/api.env" --env-file "$root/agent.env" \
      -p 127.0.0.1:18453:8080 -v "$root/data:/data" \
      -e CORRESPONDING_SOURCE_FILE=/opt/openbidkit-source.tar.gz -v "$release/source.tar.gz:/opt/openbidkit-source.tar.gz:ro" \
      -v "$release/openxml:/engine:ro" -v "$release/yibiao-api:/yibiao-api:ro" \
      --entrypoint /yibiao-api openbidkit-migration-api-runtime:0.1.7 >/dev/null
    for attempt in $(seq 1 20); do
      if curl -fsS http://127.0.0.1:18453/health/ready >/dev/null \
        && docker exec "$api" curl -fsS --max-time 3 http://agent:7070/health >/dev/null \
        && docker exec "$api" curl -fsS --max-time 3 http://render:7071/health >/dev/null \
        && docker exec "$agent" test -w /data/agent; then exit 0; fi
      sleep 1
    done
    docker logs --tail 25 "$api"
    false
    ;;
  publish)
    curl -fsS http://127.0.0.1:18453/health/ready >/dev/null
    docker exec "$api" curl -fsS --max-time 3 http://agent:7070/health >/dev/null
    install -m 644 "$release/dist/index.html" "$site/.index-0520.html"
    mv "$site/.index-0520.html" "$site/index.html"
    ;;
  rollback)
    for service in "$render" "$agent" "$api"; do
      if docker container inspect "$service-$rollback_suffix" >/dev/null 2>&1; then
        if docker container inspect "$service" >/dev/null 2>&1; then
          docker rm -f "$service" >/dev/null
        fi
        docker rename "$service-$rollback_suffix" "$service"
        docker start "$service" >/dev/null
      fi
    done
    install -m 644 "$release/previous-index.html" "$site/.index-rollback.html"
    mv "$site/.index-rollback.html" "$site/index.html"
    ;;
  *)
    exit 64
    ;;
esac
