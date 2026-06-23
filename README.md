# Music Sync Tool

Application for synchronizing liked tracks between Yandex Music and Spotify.

## Setup

1. Copy `.env.example` to `.env`.
2. Populate `.env` with `YANDEX_TOKEN` and `SPOTIFY_TOKEN`.

## Usage

### Run locally

```bash
make run
```

### Build Docker image

```bash
make docker-build
docker run -v $(pwd)/data.json:/root/data.json --env-file .env music-sync
```
