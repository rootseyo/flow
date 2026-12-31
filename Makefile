.PHONY: web build agent-packages lint test integration image
web:
	cd web && npm ci && npm run build
build: web agent-packages
	mkdir -p bin
	go build -mod=readonly -trimpath -o bin/brightflow ./cmd/brightflow
agent-packages:
	sh scripts/build-agents.sh
lint:
	go vet ./...
	cd web && npm run lint
test:
	go test -race ./...
	sh scripts/backup-and-alert_test.sh
	cd web && npm test
integration:
	@test -n "$(PG_BIN)" || { echo "Set PG_BIN to the directory containing initdb and pg_ctl"; exit 1; }
	go test -race -count=1 -v ./tests -args -pg-bin="$(PG_BIN)" -browser -browser-channel="$(BROWSER_CHANNEL)"
image:
	docker compose build brightflow

.PHONY: compose-test
compose-test:
	python3 tests/compose_smoke.py
