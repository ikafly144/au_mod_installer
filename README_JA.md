# Mod of Us

[English](README.md) | [日本語](README_JA.md)

Mod of Us は、ゲーム「Among Us」のための Mod マネージャーです。プレイヤーが簡単に多様な Mod をインストール、管理、切り替えできるようにし、ゲーム体験を向上させます。

## インストール

### 最新リリース

Mod of Us の最新バージョンは [リリースページ](https://github.com/ikafly144/au_mod_installer/releases/latest) からダウンロードできます。
Windows 版リリースは MSI インストーラーとして配布されています。

### ソースからのビルド

Mod of Us をソースからビルドするには、[Go](https://golang.org/dl/) がインストールされていることを確認してください。その後、リポジトリをクローンして以下のコマンドを実行します:

```bash
git clone https://github.com/ikafly144/au_mod_installer.git
cd au_mod_installer
```

ビルド時には Discord SDK の DLL が必要です。プライベートリポジトリ `ikafly144/mus-libs` から `discord_partner_sdk.dll` を取得し、`lib/` に配置してください。

```bash
go build ./client
```

## サーバー運用・リバースプロキシ設定

Docker Compose で API サーバーを起動する前に、`.env.example` を `.env` にコピーして環境変数を設定してください。

- 初回の `docker compose up` 前に外部ネットワーク `cloudflared` を作成してください（`docker network create cloudflared`）。Cloudflare Tunnel を利用しない場合は、`docker-compose.yml` から `cloudflared` ネットワークの参照を削除してください。
- `nginx` や `cloudflared` などのリバースプロキシ配下で運用する場合は、`TRUSTED_PROXIES` に信頼するプロキシの IP/CIDR をカンマ区切りで設定してください（例: `172.16.0.0/12`）。未設定の場合、`X-Forwarded-For` / `X-Real-IP` / `CF-Connecting-IP` は無視され、すべてのクライアントがプロキシの IP としてレート制限・招待リンク制限の対象になります。
- API スキーマの公開構成は `API_SCHEMAS` で設定します（`PATH_PREFIX` 配下の `<mount>:<target>` をカンマ区切りで指定、既定値 `v1,v2,v3`。ターゲットは `v1` / `v2` / `v3` / `latest` / `deprecated` で、`latest` は `v3` を指します）。`v1` と `v2` はレガシー部屋プール（`share_game` / `join_game`）を分離し、`v3` / `latest` はサーバー主導ルーム（`/rooms/*`）、Bot 仲介 Discord 認証（`/auth/discord/*`）、独自フレンド・プロフィール・プレゼンス（`/friends/*` / `/me/*` / `/blocks/*`）を提供します。Mod メタデータ系 API は共通です。バージョン非依存のヘルスチェックは `<PATH_PREFIX>/health`（例: `/api/health`）で提供されます。
  - staging サーバー等の別名運用例: `API_SCHEMAS=v2,v3,staging:latest`
  - 将来の v1/v2 廃止例: `API_SCHEMAS=v1:deprecated,v2:deprecated,v3`（`GET /v1/version_info` 等のみ旧ランチャー自動更新用に `200 OK` を維持し、その他は `410 Gone` / `code: "api_version_deprecated"` / `Deprecation: true` を返却）。
  - 旧 `BASE_PATH` / `-base-path` は非推奨となり、起動時に警告ログを出して無視されます。
- リアルタイムイベント配信には Server-Sent Events（SSE）を使用します。サーバーは `X-Accel-Buffering: no` に加え、v3 ストリーム（`GET /rooms/:room_id/events`、`GET /me/events`）では 25 秒間隔、レガシーの `GET /room_voice/events` では 15 秒間隔の keepalive を送信するため、独自のリバースプロキシを利用する場合はレスポンスバッファリングを無効化（`proxy_buffering off`）し、読み取りタイムアウトを 25 秒より長く設定してください（付属の `nginx.conf` では 120 秒）。
- Phase 2 のオプション連携は `DISCORD_APP_ID` / `DISCORD_BOT_TOKEN` / `DISCORD_CLIENT_SECRET` / `DISCORD_REDIRECT_URI`（デスクトップ版 Social SDK の標準は `http://127.0.0.1/callback`）および `GITHUB_OIDC_ISSUER` / `GITHUB_OIDC_AUDIENCE`（`/api/v2|v3/publisher/mods/:mod_id/versions` の Publisher API）で設定します。

## 多言語対応

Mod of Us は複数言語をサポートしています。翻訳の追加や修正を行うには、`client/locales` ディレクトリ内のファイルを編集してください。言語ごとに固有の JSON ファイルがあり、翻訳用のキーと値のペアを追加できます。

## 貢献

貢献を歓迎します！Mod of Us に貢献したい場合は、リポジトリをフォークし、変更を含めたプルリクエストを作成してください。既存のコードスタイルに従い、新機能に対するテストを含めるようにしてください。

## ライセンス

Mod of Us は GNU General Public License v3.0 のもとでライセンスされています。詳細については [LICENSE](LICENSE) ファイルを参照してください。
