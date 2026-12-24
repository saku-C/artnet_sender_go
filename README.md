<p>
  <img src="assets/logo.svg" alt="DMX Logo" width="64" height="64">
</p>

# artnet_sender_go

Go 製の Art-Net DMX 送信アプリケーション（[ssuzzukki/artnet_sender](https://github.com/ssuzzukki/artnet_sender) の Go 版フォーク / 移植版）です。

- **外部依存ゼロ・単一バイナリ**（Go 標準ライブラリのみ、CGO 不要）
- **PC & スマートフォン / タブレット対応**（ブラウザ UI をバイナリに内蔵。同一 Wi-Fi / LAN 上のスマホから QR コードで即接続・マルチタッチ操作・SSE リアルタイム同期）
- **オフライン現場対応**（フォント・QR 生成を含めすべてローカル完結）
- **元の Python 版 `artnet_sender` と JSON 設定ファイルを完全互換**

> 本リポジトリは [ssuzzukki/artnet_sender](https://github.com/ssuzzukki/artnet_sender) の作者様の許可を得て作成した Go 移植版です。

---

## 起動方法

### ソースから起動
```bash
go run ./cmd/artnet_sender
```

### バイナリをビルドして起動
```bash
# Windows (コンソールウィンドウを表示せず起動)
go build -ldflags "-s -w -H=windowsgui" -o artnet_sender_go.exe ./cmd/artnet_sender
./artnet_sender_go.exe
```

起動すると自動でブラウザが開きます（開いているブラウザタブがすべて閉じられると、リロード猶予 5 秒後に自動でプロセスも終了します）。

```text
artnet_sender_go v0.1.0
Local UI : http://127.0.0.1:8080
Mobile UI: http://192.168.x.x:8080
Art-Net  : UDP port 6454 (40Hz)
Press Ctrl+C to stop.
```

### コマンドラインオプション
| フラグ | デフォルト | 説明 |
| :--- | :--- | :--- |
| `-addr` | `:8080` | Web UI の待ち受けアドレス（`127.0.0.1:8080` でローカル限定に可能。デフォルト `:8080` が使用中の場合は自動で空きポートにフォールバック） |
| `-ip` | `127.0.0.1` | 起動時の Art-Net 送信先 IPv4 アドレス |
| `-state` | `""` | 起動時に読み込む JSON 状態ファイルのパス |
| `-no-browser` | `false` | 起動時にブラウザを自動で開かない（明示しない限り `-auto-exit` も無効化） |
| `-auto-exit` | `true` | 接続中の全ブラウザタブが閉じられたら自動終了する |
| `-exit-grace` | `5s` | 最後のタブが閉じてから自動終了するまでの猶予時間（リロード対策） |
| `-version` | `false` | バージョンを表示して終了 |

---

## 主な機能

### 接続（Art-Net UDP 6454 / 40Hz・ブロードキャスト・ArtPoll）
- 上部の `Target IP` 欄をクリック / 入力すると、**各ネットワークインターフェースのブロードキャストアドレス**（複数 NIC 対応）、**`255.255.255.255`**、`127.0.0.1`、および **`ArtPoll` で検出された Art-Net ノード**がサジェスト表示されます。
- 選択または Enter / フォーカスアウトで即座に適用されます（UDP ソケットは `SO_BROADCAST` 有効）。
- `ArtPoll` ボタンを押すと Art-Net 規格の `ArtPoll` (`0x2000`) を送信し、対象から `ArtPollReply` (`0x2100`) が返った場合のみ `OK`（応答がなければ `Failed`）をボタン横に表示します。検出されたノードは自動的に `Target IP` のサジェストに追加されます。
- ポートは Art-Net 標準の UDP `6454`、送信レートは `40Hz`（25ms 間隔）です。

### スマートフォン / タブレット操作（LAN 同期）
- 上部の `QR` ボタンをクリックすると、同一 LAN 内のスマホから開ける URL とオフライン生成の QR コードが表示されます。
- 縦フェーダは Pointer Events で実装されており、スマホ・タブレットでの **複数本指マルチタッチ同時操作** に対応しています。
- 複数端末（PC + スマホなど）で同時に開くと、Server-Sent Events (SSE) によりフェーダ値・ページ構成がリアルタイムに同期されます。

### ページの追加 / 切替 / 管理
- タブをクリックしてページを切り替えられます（切り替えても送信中の DMX 値は維持されます）。
- `+ Page` でページ追加、`Page` 入力欄の編集（Enter またはフォーカスアウト）でページ名変更、`Delete Page` で現在ページ削除（最後の 1 ページは削除不可。削除しても送信中の値は残ります）。
- フェーダが多い場合は横スクロールバーまたはマウスホイールで横スクロールできます。

### フェーダの追加 / 設定 / 操作
- `+ Add Fader` で現在のページにフェーダを追加します。直前のフェーダ（現在ページが空なら前のページの末尾）の次の `Channel`（`512` の次は次の `Universe` の `1`）が自動設定されます。
- ヘッダの `Name` 欄で表示名を変更できます（空欄確定時は `Fader`）。
- `Universe`（`0`〜`32767`）、`Channel`（`1`〜`512`）を変更すると、変更前に出力していたチャンネルの値は自動で `0` に戻ります。
- フェーダ操作はドラッグ（マウス / タッチ）、キーボード矢印キー、下部の数値入力欄・`-`/`+` ボタンで行えます。
- 下部の `×` ボタンでフェーダを削除できます（送信中の値は残ります）。

### 状態のインポート / エクスポート (JSON)
- `Import JSON` / `Export JSON` で送信先 IP・全ページ・全フェーダを一括読み込み・書き出しできます。
- 元の Python 版 `artnet_sender` の JSON 形式と完全互換です（単一ページ互換の `faders` 形式・厳密な整数チェック・未知キーのエラー検出を含む）。

---

## 設定ファイル (JSON) の記述規則

文字コードは **UTF-8** の JSON オブジェクト形式で記述します。

### ルートオブジェクト
| キー | 型 | 必須 | デフォルト | 説明 / 制約 |
| :--- | :--- | :--- | :--- | :--- |
| `target_ip` | string | 任意 | `"127.0.0.1"` | 送信先の IPv4 アドレス（前後空白は自動除去） |
| `pages` | array | 条件付き必須 | - | ページ設定配列（1 ページ以上必須）。`faders` と同時指定不可 |
| `faders` | array | 条件付き必須 | - | 後方互換用の単一ページ形式（指定時は `"Page 1"` として読込） |

### `pages` 配列の各要素
| キー | 型 | 必須 | デフォルト | 説明 / 制約 |
| :--- | :--- | :--- | :--- | :--- |
| `name` | string | 任意 | `"Page 1"`, `"Page 2"`... | ページのタブ表示名 |
| `faders` | array | **必須** | - | フェーダ設定配列（`[]` 可） |

### `faders` 配列の各要素
| キー | 型 | 必須 | デフォルト | 説明 / 制約 |
| :--- | :--- | :--- | :--- | :--- |
| `name` | string | 任意 | `"Fader"` | フェーダ表示名 |
| `universe` | integer | 任意 | `0` | DMX Universe（`0`〜`32767` の整数） |
| `channel` | integer | **必須** | - | DMX Channel（`1`〜`512` の整数） |
| `value` | integer | 任意 | `0` | 初期フェーダ値（`0`〜`255` の整数） |

---

## テスト・ビルド

```bash
# ユニットテスト実行
go test -v ./...

# Windows 向け単一 .exe ビルド（ターミナル非表示）
go build -ldflags "-s -w -H=windowsgui" -o dist/artnet_sender_go_windows_amd64.exe ./cmd/artnet_sender
```

### GitHub Releases での自動ビルド・配布
`internal/version/version.go` のバージョンを更新したうえで `v*` タグ（例: `v0.1.0`）をプッシュすると、GitHub Actions（`.github/workflows/release.yml`）がテスト実行後に Windows / macOS / Linux 各アーキテクチャ向けバイナリをビルドして GitHub Release に公開します。
