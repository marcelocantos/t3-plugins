# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

.PHONY: build test

build:
	GOWORK=off go build -o t3-open-with .
	@if [ "$$(uname)" = Darwin ]; then ../scripts/sign.sh com.marcelocantos.t3-open-with t3-open-with; fi

test:
	GOWORK=off go test ./...
