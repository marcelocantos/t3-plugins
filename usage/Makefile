# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

.PHONY: ui build test install clean

ui:
	cd ui && bun install --frozen-lockfile 2>/dev/null || bun install
	cd ui && bun run typecheck && bun run build

# The binary is built and signed beside the live one, then renamed over it, so a
# running meter never has its file rewritten under it.
build: ui
	GOWORK=off go build -o bin/t3-usage.new .
	@if [ "$$(uname)" = Darwin ]; then ../scripts/sign.sh com.marcelocantos.t3-usage bin/t3-usage.new; fi
	mv bin/t3-usage.new bin/t3-usage

test: ui
	cd ui && bun run check:pace && bun run test
	GOWORK=off go test -race -v ./...

# install.sh restores bin/t3-usage.prev itself when the new meter does not answer.
install:
	@if [ -x bin/t3-usage ]; then cp -p bin/t3-usage bin/t3-usage.prev; fi
	$(MAKE) build
	./launchd/install.sh

clean:
	rm -rf bin ui/dist
