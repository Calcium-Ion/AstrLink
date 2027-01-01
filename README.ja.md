<!-- markdownlint-configure-file {
  "MD013": { "tables": false, "code_blocks": false },
  "MD033": {
    "allowed_elements": [
      "a",
      "br",
      "details",
      "em",
      "h1",
      "img",
      "p",
      "picture",
      "source",
      "strong",
      "summary"
    ]
  },
  "MD041": false
} -->

<p align="center">
  <img src="assets/branding/astrlink-logo.png" alt="AstrLink" width="84" />
</p>

<h1 align="center">AstrLink</h1>

<p align="center">
  <a href="README.md">English</a> ·
  <a href="README.zh-CN.md">简体中文</a> ·
  <strong>日本語</strong>
</p>

<p align="center">
  <a href="https://github.com/Calcium-Ion/AstrLink/releases"><img
    src="https://img.shields.io/github/v/release/Calcium-Ion/AstrLink?label=Release&color=0969da"
    alt="GitHub Release"
  /></a>
  <a href="https://hub.docker.com/r/calciumion/astrlink"><img
    src="https://img.shields.io/docker/v/calciumion/astrlink?sort=semver&label=Docker&color=2496ed"
    alt="Docker Image"
  /></a>
  <a href="LICENSING.md"><img
    src="https://img.shields.io/badge/License-Apache--2.0%20%2F%20AGPL--3.0-2da44e"
    alt="License: Apache-2.0 / AGPL-3.0"
  /></a>
  <a href="https://awesomensgo.dev/apps/astrlink"><img
    src="https://awesomensgo.dev/badge.svg"
    alt="Listed on Awesome NSGo"
    height="20"
  /></a>
</p>

<p align="center">
  <strong>AI Agent 向けのローカルプライバシーゲートウェイ。</strong><br />
  リクエストが端末を離れる前に機密内容をローカルで検出・マスキングし、必要に応じてレスポンスを復元します。サブスクリプション、API、ルーティング、クライアント設定、Agent
  連携もまとめて管理できます。
</p>

<p align="center">
  <a href="#インストール">インストール</a> ·
  <a href="#開始手順">開始手順</a> ·
  <a href="#機能">機能</a> ·
  <a href="#docker-サーバー版">Docker サーバー版</a> ·
  <a href="#ドキュメント">ドキュメント</a>
</p>

<picture>
  <source
    media="(prefers-color-scheme: dark)"
    srcset="assets/screenshots/requests-dark.en.jpg"
  />
  <source
    media="(prefers-color-scheme: light)"
    srcset="assets/screenshots/requests-light.en.jpg"
  />
  <img
    alt="AstrLink リアルタイムリクエスト画面（模擬データ）"
    src="assets/screenshots/requests-light.en.jpg"
  />
</picture>

<p align="center">
  <em>
    リアルタイムのリクエスト監視画面（英語 UI・模擬データ）。GitHub
    のライト／ダークテーマに合わせて自動で切り替わります。
  </em>
</p>

## 機能

### ローカルでのプライバシー保護とプライバシー入力

- アップストリームへ送る前に、組み込みルール、カスタム正規表現、またはローカルモデル（AstrLink
  Guard、Apple Silicon の Core
  ML と Windows の DirectML に対応）でシークレット・メールアドレス・電話番号などの機密内容を検出し、ポリシーに従って警告・ブロック・プレースホルダー置換を行います。
- レスポンス復元を有効にすると、モデルが返したプレースホルダーを端末上で元の値に戻し、Agent がツール実行をそのまま続けられます。
- コマンド実行（SSH、sudo）、フォーム入力、API 呼び出しでパスワードやキーが必要な場合は、「プライバシー入力」とローカル承認ウィンドウで送信先を確認してから入力でき、平文をモデルの会話に含めずに渡せます。
- リクエスト本文のキャプチャは既定でオフです。保存された原文の閲覧は画面ロックや macOS の Touch
  ID で保護できます。

### サブスクリプションと API をまとめて接続

- Codex、Claude、Grok のサブスクリプション（複数アカウント・パッケージ管理に対応）に加え、OpenAI、Anthropic、Gemini、Google
  Vertex AI、DeepSeek、Qwen、Kimi、GLM、MiniMax、Doubao、xAI、Coding Plan、New
  API などの互換ゲートウェイを接続できます。
- HTTP
  API の複数キープールに対応し、初回起動時にローカルの Agent 設定からプロバイダーを取り込めます。

### マルチプロトコルとルーティング

- OpenAI Responses（WebSocket 対応）、Chat Completions、Anthropic
  Messages、Gemini のエンドポイントを提供し、アップストリームの対応状況に合わせてプロトコルを変換します。
- `astrlink/auto`
  によるローカル分類の自動ルーティング、モデルリダイレクト、優先度とフェイルオーバー、セッション単位のプロバイダー再利用に対応します。
- Exa や Keenable などの検索・画像サービスもプロバイダーとは別に設定できます。

### Agent 連携とプラグイン

- Claude Code、Claude Desktop、Codex、Gemini
  CLI、OpenCode、Pi、DimAgent、Paseo など 20 種以上のクライアント設定をワンクリックで反映し、診断用 MCP とスキルをインストールできます。
- ACP
  Link（`acpl`）と MCP を通じて、ロール単位でローカルまたはリモートの Agent にタスクを委任でき、並列グループ実行にも対応します。
- New
  API 互換フォーマットと AstrLink 独自拡張の両方に対応するプラグイン基盤を備え、マーケットやローカルフォルダーから導入できます。

### 可観測性と実行形態

- 並行実行中のセッション、サブ Agent の分岐、ツール呼び出し手順、再試行の原因、トークン使用量、費用見積もりを確認できます。
- 「マイデバイス」では、AstrLink
  Connect で複数のデバイス間の設定を同期し、アプリをリモートで更新できます。[astrlink-relay](https://github.com/Calcium-Ion/astrlink-relay)
  のセルフホストも可能です。
- macOS・Windows・Linux 向けデスクトップアプリ（トレイパネル、macOS クォータウィジェット、ペット機能）を提供します。
- サーバー常駐向けに、Web コンソール内蔵の Docker イメージも利用できます。

## インストール

[GitHub Releases](https://github.com/Calcium-Ion/AstrLink/releases)
から各プラットフォームのインストーラーをダウンロードできます。

| プラットフォーム | パッケージと要件                                                |
| ---------------- | --------------------------------------------------------------- |
| macOS            | Apple Silicon / Intel `.dmg`（macOS 13.4 以降、署名・公証済み） |
| Windows          | x64 `.exe` インストーラー                                       |
| Linux            | x64 `.deb`（Debian 12 以降互換）、`AppImage`、`.tar.gz`         |

コマンドラインから最新の安定版をインストールすることもできます（SHA-256 を自動検証します）。

```sh
# macOS / Linux (x64)
curl -fsSL https://github.com/Calcium-Ion/AstrLink/releases/latest/download/install.sh | sh
```

```powershell
# Windows (x64 PowerShell)
irm https://github.com/Calcium-Ion/AstrLink/releases/latest/download/install.ps1 | iex
```

### Docker サーバー版

サーバー常駐や LAN 共有には、マルチアーキテクチャ対応イメージ
`calciumion/astrlink:latest`（`linux/amd64`、`linux/arm64`）を使えます。ポート
`8317` で推論 API と Web コンソールの両方を提供します。

```sh
docker compose up -d
```

起動後、`http://127.0.0.1:8317`
を開いて管理パスワードを設定します。リモート ACP ワーカーと連携する場合は
[docker-compose.acp.yml](docker-compose.acp.yml) を参照してください。

> ローカルのプライバシーモデルと分類モデルの重みはインストーラーやイメージに含まれません。必要に応じてアプリ内でダウンロードまたはインポートしてください。ソースからのビルド手順は
> [CONTRIBUTING.md](CONTRIBUTING.md)（中国語）を参照してください。

## 開始手順

1. **プロバイダーを接続する**：起動後のオンボーディングでローカルの Agent 設定を取り込むか、**プロバイダー**
   でサブスクリプションや API を追加してモデルを取得します。モデル一覧が空のプロバイダーは推論リクエストを処理しません。
2. **Agent を接続する**：**トークン** または **Agent ツール**
   から、対応クライアントをワンクリックで設定できます。その他のクライアントは、アプリに表示されているポートを使って手動設定します。
3. **安全性とルーティングを設定する**：**安全性**
   でルールまたはローカルモデルを選び、ドライランで結果を確認します。**ルーティング**
   で自動ルーティングやフェイルオーバーを設定し、テスト送信して **リクエスト**
   で結果を確認します。

<details>
<summary>手動接続の設定例とエンドポイントパス</summary>

既定のアドレスは `http://127.0.0.1:8317`
です（使用中の場合は空きポートへ自動で切り替わります）。OpenAI 互換クライアントの設定例は次のとおりです。

- **Base URL**：`http://127.0.0.1:8317/v1`
- **API Key**：**トークン** で作成した AstrLink のアクセストークン
- **Model**：プロバイダーのモデル一覧にあるモデル ID、または有効なリダイレクトルール名

| API プロトコル          | リクエストパス                           |
| ----------------------- | ---------------------------------------- |
| OpenAI Responses        | `/v1/responses`                          |
| OpenAI Chat Completions | `/v1/chat/completions`                   |
| Anthropic Messages      | `/v1/messages`                           |
| Gemini                  | `/v1beta/models/{model}:generateContent` |

</details>

## その他のスクリーンショット

画像をクリックすると原寸で表示されます。アカウント、利用量、費用、会話内容はすべて模擬データです（英語表示）。[幅の狭いウィンドウ表示](assets/screenshots/requests-compact.en.jpg)も確認できます。

| 概要                                                                                                              | プロバイダー                                                                                                                                  |
| ----------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------- |
| [![概要：模擬の利用量](assets/screenshots/overview.en.jpg)](assets/screenshots/overview.en.jpg)                   | [![プロバイダー：模擬のアカウント、クォータ、費用、性能](assets/screenshots/providers.en.jpg)](assets/screenshots/providers.en.jpg)           |
| **ローカルでのプライバシー保護**                                                                                  | **リクエストの詳細**                                                                                                                          |
| [![ローカルでの検出とレスポンス復元の設定](assets/screenshots/privacy.en.jpg)](assets/screenshots/privacy.en.jpg) | [![ツール呼び出し、Agent の回答、性能統計を表示した会話](assets/screenshots/request-detail.en.jpg)](assets/screenshots/request-detail.en.jpg) |

## ドキュメント

| ドキュメント                                                                          | 内容                                                                                    |
| ------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------- |
| [利用ガイド（中国語）](docs/guides/README.md)                                         | 従量課金・Coding Plan の接続、モデルテスト、Responses WebSocket、セッション再利用、課金 |
| [デスクトップ設定（中国語）](apps/desktop/README.md)                                  | ゲートウェイポート、システムプロキシ、トレイパネル、プライバシーモデル導入、診断機能    |
| [セルフホストリレー（astrlink-relay）](https://github.com/Calcium-Ion/astrlink-relay) | AstrLink Connect 向けのオープンソース暗号化リレー（Docker Compose / systemd 対応）      |
| [プラグイン API（中国語）](docs/plugins/plugin-api.md)                                | New API 互換プラグインおよび AstrLink 拡張プラグインの作成・公開                        |
| [Core ガイド（中国語）](core/README.md)                                               | `astrlink-core`・`astrlink-mcp` の単体起動とコマンドライン引数                          |
| [convo モジュール](convo/README.md)                                                   | ステートレス LLM 通信からセッションとユーザーターンを識別する Go ライブラリ             |
| [開発への参加（中国語）](CONTRIBUTING.md)                                             | 開発環境、ソースからの実行、テスト、各プラットフォームのパッケージング                  |

## よくある質問

<details>
<summary>よくある質問を表示</summary>

- **クライアントが認証エラーを返す場合は？**有効な AstrLink アクセストークンを指定しているか確認します。**リクエスト**
  にアップストリームの 401／403 が出る場合は、プロバイダーの API キーやサブスクリプションのログイン状態を確認してください。
- **モデルが見つからない、または使えるプロバイダーがない場合は？**プロバイダーが有効か、モデル一覧に対象モデルが含まれているか、入口プロトコルが一致するかを確認します。リダイレクト使用時はルールと変換先モデルも確認してください。
- **プライバシーモデルを有効にしたあとリクエストが拒否される場合は？**モデルのダウンロードまたはインポートが完了しているか確認し、**リクエスト**
  のエラー内容を見てください。モデルが利用できない間、ゲートウェイは検出を省略せずリクエストを拒否します。
- **ウィンドウを閉じたあともクライアントは使えますか？**ウィンドウを閉じる動作がトレイ格納になっていればゲートウェイは動作し続けます。アプリを終了すると停止します。詳細は[デスクトップ設定（中国語）](apps/desktop/README.md)を参照してください。

</details>

## フィードバックとライセンス

不具合の報告は [Issues](https://github.com/Calcium-Ion/AstrLink/issues)
へお寄せください。OS、アプリバージョン、再現手順、マスキング済みのエラー内容を記載し、API キー・アクセストークン・プライベートなリクエスト本文は含めないでください。

AstrLink 自身のソースコードは [Apache-2.0](LICENSE)
ライセンスで公開されており、サードパーティコンポーネントは各々のライセンスと表記を保持します。Core は AGPL-3.0 の
[RelayKit](https://github.com/QuantumNous/new-api/tree/main/relaykit)
をリンクしているため、これを含むビルドの配布やネットワーク経由での提供には結合ライセンス条項の遵守が必要です。詳細は
[LICENSING.md](LICENSING.md) を参照してください。
