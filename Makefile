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

migrate-up: ## Terapkan schema dan migrasi yang belum tercatat ke MySQL via .env
	@set -e; if [ -f .env ]; then set -a; . ./.env; set +a; fi; \
	mysql -h $${MYSQL_HOST:-127.0.0.1} -P $${MYSQL_PORT:-3306} -u $${MYSQL_USER:-gymrat} -p $${MYSQL_DB:-gymrat} < schema.sql; \
	if ! mysql -N -B -h $${MYSQL_HOST:-127.0.0.1} -P $${MYSQL_PORT:-3306} -u $${MYSQL_USER:-gymrat} -p $${MYSQL_DB:-gymrat} -e "SELECT COUNT(*) FROM schema_migrations WHERE version = '002_user_data_ownership'" | grep -qx 1; then \
		mysql -h $${MYSQL_HOST:-127.0.0.1} -P $${MYSQL_PORT:-3306} -u $${MYSQL_USER:-gymrat} -p $${MYSQL_DB:-gymrat} < migrations/002_user_data_ownership.sql; \
	fi

clean: ## Hapus hasil build
	rm -rf $(BIN_DIR)
