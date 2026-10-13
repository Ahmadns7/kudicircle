.PHONY: build run demo test e2e format
build:
	cd web && npm ci && npm run build
	go build -trimpath -o circle-server ./cmd/server

run:
	./circle-server

demo:
	DEMO_MODE=true ./circle-server

test:
	go test -race ./...
	go vet ./...
	cd web && npm ci && npm run build

e2e:
	cd web && npx playwright install chromium && npm run test:e2e

format:
	gofmt -w cmd internal
	cd web && npx prettier --write src tests vite.config.ts playwright.config.ts
