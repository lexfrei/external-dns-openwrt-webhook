#!/usr/bin/env bash
# Regenerates the HTTP handlers from the OpenAPI specs. The generator is the
# tool pinned in go.mod, built with the toolchain go.mod names, so the output
# is reproducible: CI runs this script and fails on any difference.
set -euo pipefail

cd "$(dirname "$0")/.."

for api in health webhook; do
	go tool oapi-codegen --config "api/${api}/.oapi-codegen.yaml" "api/${api}/openapi.yaml"
done
