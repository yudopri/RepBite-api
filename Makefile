APP      := gymrat-server
BIN_DIR  := bin
PKG      := ./cmd/server

.PHONY: help build run tidy vet test migrate-up clean

help: ## Tampilkan daftar command
	@grep -E '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN{FS=":.*?## "}{printf "  %-14s %s\n", $$1, $$2}'

build: ## Build binary production untuk VPS Linux (statis)
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o $(BIN_DIR)/$(APP) $(PKG)

run: ## Jalankan lokal (butuh .env + MySQL yang sudah dimigrate)
	go run $(PKG)

tidy: ## Rapikan go.mod/go.sum (jalankan setelah Bagian 2 ditulis)
	go mod tidy

vet: ## Static check
	go vet ./...

test: ## Jalankan unit test
	go test ./...

migrate-up: ## Terapkan schema awal ke MySQL via MYSQL_* di .env (password diminta interaktif)
	@echo "Menjalankan schema.sql ke MySQL..."
	@set -a; [ -f .env ] && . ./.env; mysql -h $${MYSQL_HOST:-127.0.0.1} -P $${MYSQL_PORT:-3306} -u $${MYSQL_USER:-gymrat} -p $${MYSQL_DB:-gymrat} < schema.sql

clean: ## Hapus hasil build
	rm -rf $(BIN_DIR)
