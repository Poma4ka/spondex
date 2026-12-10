# Spondex

Two-way playlist sync between Yandex Music and Spotify with a small web UI.

## Setup

1. Copy `.env.example` to `.env` (all values are optional).
2. Start the app and open `BASE_URL`.
3. Connect Spotify: create an app at https://developer.spotify.com/dashboard, add the redirect URI shown
   in the dialog, then enter Client ID / Client Secret.
4. Connect Yandex Music with an OAuth token (the dialog links to the token page).

Credentials and tokens are stored in `DB_PATH/state.json`.

## Usage

```bash
make run
```

### Docker

```bash
docker run -p 8080:8080 -v spondex-data:/data --env-file .env ghcr.io/<owner>/spondex:latest
```
