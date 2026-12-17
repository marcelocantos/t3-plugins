# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

.PHONY: ui build test install clean

ui:
	cd ui && bun install --frozen-lockfile 2>/dev/null || bun install
	cd ui && bun run typecheck && bun run build

build: ui
	GOWORK=off go build -o bin/t3-usage .
	@if [ "$$(uname)" = Darwin ]; then ../scripts/sign.sh com.marcelocantos.t3-usage bin/t3-usage; fi

test: ui
	cd ui && bun run check:pace && bun run test
	GOWORK=off go test -race -v ./...

install: build
	./launchd/install.sh

clean:
	rm -rf bin ui/dist
