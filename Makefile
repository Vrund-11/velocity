SERVICE ?= wallet
VALID_SERVICES := wallet auth transfer notification webhook
$(if $(filter $(SERVICE),$(VALID_SERVICES)),,$(error Invalid SERVICE=$(SERVICE); expected one of: $(VALID_SERVICES)))

PGPORT ?= 5433
MIGRATIONS_DIR := db/$(SERVICE)/migrations
DB_URL := postgres://payments:payments@localhost:$(PGPORT)/$(SERVICE)?sslmode=disable

.PHONY: compose-up compose-down app-up app-down chaos-up chaos-down devca migrate-up migrate-down migrate-version migrate-new sqlc generate proto keys test test-integration test-race fuzz loadtest

compose-up:
	docker compose up -d --wait

compose-down:
	docker compose down

app-up:
	docker compose --profile app up -d --build --wait

app-down:
	docker compose --profile app down

chaos-up:
	TRANSFER_URL=http://toxiproxy:18083 WALLET_GRPC_ADDR=toxiproxy:19081 docker compose --profile app --profile chaos up -d --build --wait

chaos-down:
	docker compose --profile app --profile chaos down

devca:
	go run ./cmd/devca -out certs

test:
	go test -short -count=1 ./...

test-integration:
	go test -count=1 ./...

test-race:
	go test -race -count=1 ./...

fuzz:
	go test -fuzz=FuzzDecodeCursor -fuzztime=15s -run=^$ ./internal/wallet

loadtest:
	k6 run loadtest/transfers.js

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
