# 9FlowGo in Docker

The image is `ghcr.io/keyzerra/9flowgo`, for `linux/amd64` and `linux/arm64`. Every version has its own tag, such as `0.2.0`, and `latest` is the newest one.

## Start

```bash
docker run -d --name 9flow-go --restart unless-stopped \
  -p 127.0.0.1:20128:20128 \
  -v 9flow-go-data:/app/data \
  -e INITIAL_PASSWORD=choose-your-own \
  ghcr.io/keyzerra/9flowgo:latest
```

Open <http://127.0.0.1:20128> and sign in with the password you chose.

`INITIAL_PASSWORD` is needed. The built-in password `123456` is accepted only from the computer 9FlowGo runs on, and to a container every browser is another computer. Once you change the password in **Settings**, that one counts.

For the same reason, requests to `/v1` always need an API key. Create one in **Endpoint & Key**.

### With Docker Compose

Put [docker-compose.yml](docker-compose.yml) in a folder of its own, with a file named `.env` beside it:

```
INITIAL_PASSWORD=choose-your-own
```

```bash
docker compose up -d
```

## On a server

`127.0.0.1:20128:20128` lets in only the computer that runs Docker. With `20128:20128`, others can reach it too. Docker opens that port past firewalls such as `ufw`, so choose a strong password first.

On the internet, put a reverse proxy with HTTPS in front, such as Caddy, nginx or Traefik, and set `PUBLIC_URL=https://your-address`.

## Update

```bash
docker compose pull
docker compose up -d
```

Without Compose: `docker pull ghcr.io/keyzerra/9flowgo:latest`, then `docker rm -f 9flow-go`, and the command under **Start** again. Your data stays in the volume.

The dashboard tells you about a new version, but cannot install it: the program belongs to the image.

## Data

Everything is in `/app/data`: the database, the secrets and the accounts, in plain text. Keep it private. A folder of yours works in place of the volume: `-v "$HOME/9flow-go:/app/data"`. 9FlowGo gives that folder to user 1000, which is what it runs as.

To bring your data from 9Router, mount its folder once while 9FlowGo is stopped:

```bash
docker stop 9flow-go
docker run --rm -v 9flow-go-data:/app/data -v "$HOME/.9router:/old" \
  ghcr.io/keyzerra/9flowgo:latest import-9router --from /old/db/data.sqlite
docker start 9flow-go
```

A backup file made on the dashboard's **Settings** page can be restored as well.

## Commands

```bash
docker logs -f 9flow-go                       # the log
docker exec 9flow-go 9flow-go reset-password  # back to INITIAL_PASSWORD
docker exec -it 9flow-go 9flow-go menu        # the menus in the terminal
```

## What is different in a container

- **CLI Tools** changes the settings of programs inside the container, not of yours. On your own computer, install 9FlowGo and run `9flow-go connect http://127.0.0.1:20128`.
- **Terminal** opens a shell inside the container.
- **MITM** and **tunnels** can only be turned on from the computer 9FlowGo runs on, so they do not work here. For access from outside, use a reverse proxy, or run `cloudflared` or Tailscale beside it.
- **Signing in to a provider** may end on a page that does not load. Copy its address into the dashboard, where it asks for it.
- **Programs on your computer**, such as Ollama, are at `http://host.docker.internal:11434`. Without Compose, add `--add-host=host.docker.internal:host-gateway` on Linux.

## Settings

| Variable | In the image | Purpose |
|---|---|---|
| `INITIAL_PASSWORD` | | Dashboard password until you change it |
| `PUBLIC_URL` | | The address people open, when it is behind a reverse proxy |
| `HEADROOM_URL` | | Address of a Headroom proxy for Token Saver |
| `TZ` | UTC | Time zone, such as `Asia/Jakarta` |
| `DATA_DIR` | `/app/data` | Where the data is kept |
| `HOSTNAME`, `PORT` | `0.0.0.0`, `20128` | Address to listen on inside the container |

The [README](README.md#configuration) lists the others.

**Headroom** is not in the image. `docker compose --profile headroom up -d` runs it beside 9FlowGo, at the address already set in docker-compose.yml. Then turn it on in **Token Saver**.

## Build it yourself

```bash
docker build -t 9flow-go .
.github/scripts/check-image.sh 9flow-go   # uses it like a new user would; needs curl and jq
```

A release publishes the image by itself (`.github/workflows/docker.yml`), after both processors have passed that check.
