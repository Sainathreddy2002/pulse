# Pulse

Gin + Postgres + Redis feed/follow service with JWT auth, WebSockets, and email hooks.

## Requirements

- Go 1.27+
- PostgreSQL (default in `.env.example`: `localhost:5434/pulse`)
- Redis (default: `localhost:6379`)

## Setup

```bash
cp .env.example .env.dev
# edit .env.dev — set JWT_KEY to something only you know; the example value is a local placeholder
# apply migrations under migrations/
go run .
```

On a fresh clone, if `.env.dev` is missing the server falls back to `.env.example` so it still boots. Prefer `.env.dev` for real local secrets (`.env.*` is gitignored except `.env.example`).

`JWT_KEY` in `.env.example` is a documented placeholder (`dev-secret-change-me`). Do not reuse it outside local machine tests.

## Bench output

`benchout/results.txt` is kept. JSON dumps under `benchout/` (tokens, follower lists) are gitignored — regenerate locally; do not commit JWTs.

## Run

```bash
go run .
# PORT from env, default :8080
```
