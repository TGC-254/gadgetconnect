SHELL := /bin/bash

.PHONY: server sync

server:
	@set -a; source .env.local; go run ./cmd/server

sync:
	@set -a; source .env.local; go run ./cmd/sync
