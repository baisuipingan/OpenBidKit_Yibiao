#!/usr/bin/env bash
set -euo pipefail
root=/opt/milobid-web
release="$root/releases/0.1.78-web"
source="$release/source"
previous="$root/releases/0.1.77-web"
version=0.1.78-web
test -s "$release/source.tar.gz"
test -s "$release/web-dist.tar.gz"
install -d -m 755 "$source" "$release/openxml" "$release/agent/desktop"
tar -xzf "$release/source.tar.gz" --no-same-owner --warning=no-unknown-keyword -C "$source"
docker build --target render --tag "milobid-migration-render:$version" \
  --file "$source/milobid-web/deploy/Dockerfile.web" "$source" \
  > "$release/render-build.log" 2>&1 || {
    tail -40 "$release/render-build.log"
    exit 1
  }
cp -al "$previous/agent/node_modules" "$release/agent/"
cp -a "$source/milobid-web/sidecars/agent/src" "$source/milobid-web/sidecars/agent/package.json" "$source/milobid-web/sidecars/agent/package-lock.json" "$release/agent/"
cp -a "$source/milobid-web/sidecars/agent/desktop/"*.cjs "$release/agent/desktop/"
for file in "$release"/agent/src/*.mjs; do
  docker run --rm --network none --cpus 0.8 --memory 256m -v "$release/agent:/sidecar:ro" --entrypoint /usr/local/bin/node milobid-dev:latest --check "/sidecar/src/${file##*/}"
done

docker run --rm --cpus 1.5 --memory 1g -w /release/source/milobid-web \
  -v "$release:/release" -v milobid-dev_go_mod:/go/pkg/mod:ro \
  -v milobid-migration-go-cache:/root/.cache/go-build \
  -e GOCACHE=/root/.cache/go-build -e GOMAXPROCS=2 -e CGO_ENABLED=0 \
  -e MILOBID_RELEASE_VERSION="$version" --entrypoint bash milobid-dev:latest \
  -lc 'go test -mod=readonly -p 2 ./... && go build -mod=readonly -trimpath -ldflags "-X main.version=$MILOBID_RELEASE_VERSION" -o /release/milobid-api ./cmd/server' \
  > "$release/go-build.log" 2>&1 &
go_build=$!

docker run --rm --cpus 1.5 --memory 1g -w /release/source/openxmlhelper \
  -v "$release:/release" -v milobid-migration-nuget:/root/.nuget/packages \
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
sha256sum "$release/source.tar.gz" "$release/web-dist.tar.gz" "$release/milobid-api"
