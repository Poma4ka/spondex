FROM golang:1.25-alpine AS builder

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/spondex ./cmd/main

FROM alpine:3.22

RUN apk add --no-cache ca-certificates tzdata \
    && adduser -D -u 10001 spondex \
    && mkdir /data && chown spondex /data

COPY --from=builder /out/spondex /usr/local/bin/spondex

USER spondex
ENV DB_PATH=/data \
    HTTP_ADDR=:8080
VOLUME /data
EXPOSE 8080

ENTRYPOINT ["spondex"]
