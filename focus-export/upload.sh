#!/bin/sh
set -eu

rclone copy "$WORK_DIR" "$DEST" --verbose --ignore-times --exclude manifest.json
rclone copy "$WORK_DIR" "$DEST" --verbose --ignore-times --include manifest.json
