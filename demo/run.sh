#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
mkdir -p demo/.run/data
go build -tags=linux,libsqlite3,sqlite_fts5,gomailnotpl -o demo/.run/GoBlog
cd demo/.run
ln -sfn ../../templates templates
exec ./GoBlog --demo ..
