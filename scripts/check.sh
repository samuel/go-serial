#!/usr/bin/env bash
#
# check.sh — format, fix, vet, lint, test, and cross-build for every supported target.
#
# Rewrites files in place (goimports, go fix), so commit or stash first if you want
# to review those edits separately. Exits non-zero on the first failure.
#
# Usage:
#   scripts/check.sh          # everything
#   SKIP_LINT=1 scripts/check.sh

set -euo pipefail

cd "$(dirname "$0")/.."

export CGO_ENABLED=0

# Targets: GOOS/GOARCH pairs. Lint runs once per GOOS.
targets=(
	linux/amd64 linux/386 linux/arm linux/arm64 linux/riscv64 linux/loong64
	linux/ppc64 linux/ppc64le linux/s390x linux/mips linux/mipsle linux/mips64 linux/mips64le
	darwin/amd64 darwin/arm64
	windows/amd64 windows/386 windows/arm64
	freebsd/amd64 freebsd/386 freebsd/arm freebsd/arm64
	openbsd/amd64 openbsd/386 openbsd/arm openbsd/arm64
)
lint_goos=(linux darwin windows freebsd openbsd)

echo "== goimports"
goimports -w .

echo "== go fix"
go fix ./...

echo "== go test"
go test ./...

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

for t in "${targets[@]}"; do
	goos=${t%/*}
	goarch=${t#*/}
	echo "== build $goos/$goarch"
	GOOS=$goos GOARCH=$goarch go build ./...
	GOOS=$goos GOARCH=$goarch go vet ./...
	GOOS=$goos GOARCH=$goarch go vet -tags serialhw ./...
	GOOS=$goos GOARCH=$goarch go vet -tags qemu ./internal/qemutest
	# Building the test binaries catches tests that only compile on some targets.
	GOOS=$goos GOARCH=$goarch go test -c -o "$tmp/$goos-$goarch/" ./... >/dev/null
done

if [[ -z "${SKIP_LINT:-}" ]]; then
	for goos in "${lint_goos[@]}"; do
		echo "== golangci-lint $goos"
		GOOS=$goos golangci-lint run --build-tags serialhw,qemu ./...
	done
fi

echo "OK"
