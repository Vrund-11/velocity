SERVICE ?= wallet
VALID_SERVICES := wallet auth transfer notification webhook
$(if $(filter $(SERVICE),$(VALID_SERVICES)),,$(error Invalid SERVICE=$(SERVICE); expected one of: $(VALID_SERVICES)))

PGPORT ?= 5433
MIGRATIONS_DIR := db/$(SERVICE)/migrations
DB_URL := postgres://payments:payments@localhost:$(PGPORT)/$(SERVICE)?sslmode=disable

.PHONY: compose-up compose-down migrate-up migrate-down migrate-version migrate-new sqlc generate proto keys

compose-up:
	docker compose up -d --wait

compose-down:
	docker compose down

migrate-up:
	migrate -path $(MIGRATIONS_DIR) -database "$(DB_URL)" up

migrate-down:
	migrate -path $(MIGRATIONS_DIR) -database "$(DB_URL)" down 1

migrate-version:
	migrate -path $(MIGRATIONS_DIR) -database "$(DB_URL)" version

migrate-new:
	@test -n "$(NAME)" || (echo "Usage: make migrate-new SERVICE=wallet NAME=add_table" && exit 1)
	migrate create -ext sql -dir $(MIGRATIONS_DIR) -seq $(NAME)

sqlc:
	sqlc generate

generate:
	sqlc generate

proto:
	buf lint
	buf generate

keys:
	go run ./cmd/auth -gen-keys
