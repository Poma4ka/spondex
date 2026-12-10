-include .env
export

.PHONY: init build run test docker-build

init:
	@go mod tidy
	@go mod download
	@cp -n .env.example .env

build:
	@go build -o .dist/spondex ./cmd/main

run:
	@go run ./cmd/main

test:
	@go test ./...

docker-build:
	@docker build -t spondex .
