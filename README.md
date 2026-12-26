# Mod of Us

[English](README.md) | [日本語](README_JA.md)

Mod of Us is a mod manager for the game "Among Us". It allows players to easily install, manage, and switch between different mods to enhance their gaming experience.

## Install

### Latest Release

You can download the latest version of Mod of Us from the [releases page](https://github.com/ikafly144/au_mod_installer/releases/latest).
Windows releases are distributed as an MSI installer.

### Build from Source

To build Mod of Us from source, ensure you have [Go](https://golang.org/dl/) installed. Then, clone the repository and run the following commands:

```bash
git clone https://github.com/ikafly144/au_mod_installer.git
cd au_mod_installer
```

The Discord SDK DLL is required at build time. Obtain `discord_partner_sdk.dll` from the private `ikafly144/mus-libs` repository and place it in `lib/`.

```bash
go build ./client
```

## Server Deployment & Reverse Proxy

Copy `.env.example` to `.env` and configure the environment variables before running the API server with Docker Compose.

- Create the external `cloudflared` Docker network before the first `docker compose up` (`docker network create cloudflared`). If you are not using Cloudflare Tunnel, remove the `cloudflared` network entries from `docker-compose.yml`.
- When running behind a reverse proxy such as `nginx` or `cloudflared`, set `TRUSTED_PROXIES` to the comma-separated IP/CIDR list of your proxy servers (for example, `172.16.0.0/12`). If left empty, forwarded IP headers (`X-Forwarded-For`, `X-Real-IP`, `CF-Connecting-IP`) are ignored and clients share the proxy IP for rate limiting and room-share limits.
- API schema routing is configured with `API_SCHEMAS` (comma-separated `<mount>:<target>` entries under `PATH_PREFIX`, default `v1,v2,v3`; supported targets are `v1`, `v2`, `v3`, `latest`, and `deprecated`, where `latest` resolves to `v3`). `v1` and `v2` use isolated legacy room pools (`share_game` / `join_game`), `v3` / `latest` serves server-authoritative rooms (`/rooms/*`), Bot-mediated Discord auth (`/auth/discord/*`), and native friends/profile/presence (`/friends/*`, `/me/*`, `/blocks/*`), and mod metadata endpoints are shared. The instance-wide health check is available at `<PATH_PREFIX>/health` (e.g. `/api/health`).
  - Staging / rolling alias example: `API_SCHEMAS=v2,v3,staging:latest`
  - Retiring `v1`/`v2` later: `API_SCHEMAS=v1:deprecated,v2:deprecated,v3` (returns `410 Gone` with `code: "api_version_deprecated"` and `Deprecation: true`, while keeping `GET /v1/version_info` at `200 OK` so legacy launchers and `updater.exe` can auto-update).
  - The legacy `BASE_PATH` / `-base-path` setting is deprecated and ignored with a startup warning.
- Real-time event streaming uses Server-Sent Events (SSE). The server emits `X-Accel-Buffering: no` and keepalive pings every 25 seconds for v3 streams (`GET /rooms/:room_id/events`, `GET /me/events`) and every 15 seconds for legacy `GET /room_voice/events`; if using a custom reverse proxy, disable response buffering (`proxy_buffering off`) and allow a read timeout longer than 25 seconds (see `nginx.conf`, which uses 120 seconds).
- Optional Phase 2 integrations are configured via `DISCORD_APP_ID`, `DISCORD_BOT_TOKEN`, `DISCORD_CLIENT_SECRET`, `DISCORD_REDIRECT_URI` (desktop Social SDK default: `http://127.0.0.1/callback`), and `GITHUB_OIDC_ISSUER` / `GITHUB_OIDC_AUDIENCE` (Publisher API on `/api/v2|v3/publisher/mods/:mod_id/versions`).

## Localization

Mod of Us supports multiple languages. To add or modify translations, edit the files in the `client/locales` directory. Each language has its own JSON file where you can add key-value pairs for translations.

## Contributing

Contributions are welcome! If you would like to contribute to Mod of Us, please fork the repository and create a pull request with your changes. Make sure to follow the existing code style and include tests for any new functionality.

## License

Mod of Us is licensed under the GNU General Public License v3.0. See the [LICENSE](LICENSE) file for more details.
