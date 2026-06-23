-include .env
export

.PHONY: init build run

init:
	@go mod tidy
	@go mod download
	@cp -n .env.example .env

build:
	@go build -o .dist/spondex ./cmd/main/main.go

run:
	@go run ./cmd/main/main.go

test:
	@go test ./...

docker-build:
	@docker build -t spondex .
