.PHONY: build run

build:
	go build -o .dist/spondex ./cmd/main/main.go

run:
	go run ./cmd/main/main.go

docker-build:
	docker build -t spondex .
