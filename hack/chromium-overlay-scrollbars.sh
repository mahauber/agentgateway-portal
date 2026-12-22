#!/usr/bin/env bash
set -euo pipefail

exec "$CHROMIUM" "$@" -AppleShowScrollBars WhenScrolling
