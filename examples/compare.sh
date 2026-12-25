#!/bin/sh
# Compares the two dumps next to this script. No MySQL server needed.
cd "$(dirname "$0")/.." || exit 2
exec go run ./cmd/schema-diff --from examples/shop_dev.sql --to examples/shop_staging.sql "$@"
