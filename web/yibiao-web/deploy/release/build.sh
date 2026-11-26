#!/usr/bin/env bash
set -euo pipefail
root=/opt/openbidkit-web-migration
release="$root/releases/0.1.40-web"
source="$release/source"
previous="$root/releases/0.1.39-web"
version=0.1.40-web
test -s "$release/source.tar.gz"
test -s "$release/web-dist.tar.gz"
install -d -m 755 "$source" "$release/openxml" "$release/agent/desktop"
tar -xzf "$release/source.tar.gz" --no-same-owner --warning=no-unknown-keyword -C "$source"
install -d -m 755 "$release/render/src/chrome"
install -m 644 "$previous/render/src/word-layout.js" "$release/render/src/word-layout.js"
install -m 644 "$source/yibiao-web/sidecars/render/src/index.mjs" "$source/yibiao-web/sidecars/render/src/word-chrome.mjs" "$release/render/src/"
install -m 644 "$source"/client/electron/shared/chrome/*.mjs "$release/render/src/chrome/"
cp -al "$previous/agent/node_modules" "$release/agent/"
cp -a "$source/yibiao-web/sidecars/agent/src" "$source/yibiao-web/sidecars/agent/package.json" "$source/yibiao-web/sidecars/agent/package-lock.json" "$release/agent/"
cp -a "$source/client/electron/services/"blindCheck{PresetExtraction,Presets,Review,ReviewWorkflow}.cjs "$release/agent/desktop/"
for file in "$release"/agent/src/*.mjs; do
  docker run --rm --network none --cpus 0.8 --memory 256m -v "$release/agent:/sidecar:ro" --entrypoint /usr/local/bin/node yibiao-dev:latest --check "/sidecar/src/${file##*/}"
done

docker run --rm --cpus 1.5 --memory 1g -w /release/source/yibiao-web \
  -v "$release:/release" -v yibiao-dev_go_mod:/go/pkg/mod:ro \
  -v openbidkit-migration-go-cache:/root/.cache/go-build \
  -e GOCACHE=/root/.cache/go-build -e GOMAXPROCS=2 -e CGO_ENABLED=0 \
  -e OPENBIDKIT_RELEASE_VERSION="$version" --entrypoint bash yibiao-dev:latest \
  -lc 'go test -mod=readonly -p 2 ./... && go build -mod=readonly -trimpath -ldflags "-X main.version=$OPENBIDKIT_RELEASE_VERSION" -o /release/yibiao-api ./cmd/server' \
  > "$release/go-build.log" 2>&1 &
go_build=$!

docker run --rm --cpus 1.5 --memory 1g -w /release/source/openxmlhelper \
  -v "$release:/release" -v openbidkit-migration-nuget:/root/.nuget/packages \
  mcr.microsoft.com/dotnet/sdk:10.0-noble dotnet publish src/OpenXmlHelper/OpenXmlHelper.csproj -c Release -o /release/openxml \
  > "$release/helper-build.log" 2>&1 &
helper_build=$!

go_status=0
helper_status=0
wait "$go_build" || go_status=$?
wait "$helper_build" || helper_status=$?
tail -5 "$release/go-build.log"
tail -5 "$release/helper-build.log"
test "$go_status" = 0
test "$helper_status" = 0
sha256sum "$release/source.tar.gz" "$release/web-dist.tar.gz" "$release/yibiao-api"
