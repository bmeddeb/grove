#!/usr/bin/env bash
set -euo pipefail

demo=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
repo=$(cd -- "$demo/../.." && pwd)
mkdir -p "$demo/build"
work=$(mktemp -d "$demo/build/.work.XXXXXX")
trap 'rm -rf -- "$work"' EXIT
mkdir "$work/artifacts" "$work/consumer" "$work/public"

for package in document-ts workbook-ts agent-ts; do
  (
    cd "$repo/packages/$package"
    npm ci --no-audit --no-fund
    npm pack --pack-destination "$work/artifacts"
  )
done

cd "$work/consumer"
printf '%s\n' '{"private":true,"type":"module"}' > package.json
npm install --no-audit --no-fund "$work"/artifacts/*.tgz
cp "$demo"/src/*.ts .
tools="$repo/packages/document-ts/node_modules/.bin"
"$tools/tsc" --noEmit --strict --target es2022 --module nodenext \
  --typeRoots "$repo/packages/agent-ts/node_modules/@types" --types node app.ts agent.ts
"$tools/esbuild" app.ts --bundle --platform=browser --format=esm --outfile="$work/public/app.js"
"$tools/esbuild" agent.ts --bundle --platform=node --format=esm --outfile="$work/agent.mjs"
cp "$demo/src/index.html" "$demo/src/app.css" "$work/public/"

mkdir -p "$demo/build/public"
mv "$work/public/"* "$demo/build/public/"
mv "$work/agent.mjs" "$demo/build/"
