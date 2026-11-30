#!/usr/bin/env bash
set -euo pipefail

repo=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)
scratch=$(mktemp -d)
trap 'rm -rf -- "$scratch"' EXIT
mkdir "$scratch/artifacts" "$scratch/consumer"

for package in document-ts workbook-ts agent-ts; do
  (
    cd "$repo/packages/$package"
    npm ci --no-audit --no-fund
    npm pack --pack-destination "$scratch/artifacts"
    npm test
  )
done

# Resolve the SDK imports from the installed tarballs in a separate project.
# Use the compiler and bundler versions from the document SDK's lockfile.
tools="$repo/packages/document-ts/node_modules/.bin"
cd "$scratch/consumer"
printf '%s\n' '{"private":true,"type":"module"}' > package.json
npm install --no-audit --no-fund "$scratch"/artifacts/*.tgz
cp "$repo/tools/ci/sdk-consumer.ts" .

"$tools/tsc" --strict --target es2022 --module nodenext sdk-consumer.ts
node sdk-consumer.js
"$tools/esbuild" sdk-consumer.ts --bundle --platform=browser --format=esm --outfile=browser.js
