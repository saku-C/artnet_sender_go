<p>
  <img src="assets/logo.svg" alt="DMX" width="64" height="64">
</p>

# artnet_sender_go

Go で実装した Art-Net DMX 送信アプリケーションです。  
[ssuzzukki/artnet_sender](https://github.com/ssuzzukki/artnet_sender) を元に、作者の許可を得てフォーク・移植しました。

## 起動

- 実行ファイルから起動: [GitHub Releases](https://github.com/saku-C/artnet_sender_go/releases) から OS / アーキテクチャに対応するバイナリをダウンロードして実行します。
- ソースから起動: `go run ./cmd/artnet_sender`

起動するとローカルサーバーが立ち上がり、自動でブラウザが開きます。  
開いているブラウザタブがすべて閉じられると、約 5 秒後にプロセスも自動で終了します。

## アップデート (Windows `.exe` 利用時)

上部の `Update` ボタンを押すと GitHub Releases の最新バージョンを確認します。  
新しいバージョンがある場合はダウンロード・置換して再起動します（ボタン押下時のみ通信します）。

## 使い方

### 接続・ブロードキャスト・ArtPoll
- `Target IP` 欄に送信先 IPv4 アドレスを入力し、Enter またはフォーカスアウトで適用されます。ポートは Art-Net 標準の UDP `6454`（40Hz）です。`IP:Port` 形式でポート番号を指定することもできます（`6454` 以外を指定した場合は警告表示のうえ適用されます）。
- `Target IP` 欄をクリックすると、接続中ネットワークごとのブロードキャストアドレス、`255.255.255.255`、`127.0.0.1`、および `ArtPoll` で検出されたノードがサジェスト表示されます。
- `ArtPoll` ボタンを押すと Art-Net の `ArtPoll` (`0x2000`) を送信し、対象から `ArtPollReply` (`0x2100`) が返った場合は `OK`、応答がなければ `Failed` をボタン横に表示します。応答したノードは `Target IP` のサジェストに追加されます。

### スマホ・他端末からの操作
- 上部の `QR` ボタンを押すと、同一 LAN 内の端末から開ける URL と QR コードが表示されます（ローカルで生成するためオフライン環境でも動作します）。
- 複数端末で同時に開くと、フェーダ値やページ構成が同期されます。

### DMX モニター (`DMX Monitor`)
- `QR` の隣の `DMX Monitor` ボタンを押すと、フェーダ領域の右側に 1 Universe 512ch（横 32 列 × 16 行）をリアルタイム表示します。境界線をドラッグして幅を調整できます。
- `Universe` の ▲▼ ボタンや入力欄で表示 Universe を切り替えられます。スマホでは横画面フル表示で開きます。

### 高度な設定 (`Advanced`)
- 上部の `Advanced` ボタンから以下を設定できます：
  - **出力先切替**: Art-Net (UDP) / Enttec DMX USB Pro（シリアル COM / TTY、出力 Universe 指定）
  - **Per-page Target IP**: 有効にすると、ページ単位で異なる送信先 IP（`IP:Port` 可）へ同時送信可能

### ページの追加 / 切替 / 管理
- タブをクリックしてページを切り替えます（切り替えても送信中の値は維持されます）。
- `+ Page` でページ追加、`Page` 入力欄の編集（Enter またはフォーカスアウト）で名前変更、`Delete Page` で現在ページを削除します（最後の 1 ページは削除できません。削除しても送信中の値は残ります）。
- フェーダが画面幅を超えた場合は、横スクロールバーまたはマウスホイールで横スクロールできます。

### フェーダの追加 / 設定 / 操作
- `+ Add Fader` で現在のページにフェーダを追加します。直前のフェーダ（現在ページが空なら前ページの末尾）の次の `Channel`（512 の次は次 `Universe` の 1）が自動で入ります。
- 上部の名前欄で表示名を変更できます（空欄確定時は `Fader`）。
- `Universe`（0〜32767）、`Channel`（1〜512）を直接入力または ▲▼ ボタンで設定します。変更すると変更前のチャンネル値は `0` に戻ります。
- スライダーのドラッグ（マウス / タッチ）、下部の数値入力欄、▲▼ ボタン、キーボード矢印キーで値（0〜255）を変更します。
- 下部の `×` ボタンでフェーダを削除します（送信中の値は残ります）。

### 状態のインポート / エクスポート (JSON)
- `Import JSON` で送信先 IP・全ページ・全フェーダを一括読み込みします（読み込みや検証に失敗した場合は現在の状態を維持します）。
- `Export JSON` で現在の状態を UTF-8 JSON として書き出します。
- JSON 形式は本家 [ssuzzukki/artnet_sender](https://github.com/ssuzzukki/artnet_sender) と双方向互換です。

## 本家 `artnet_sender` との主な違い

- Go 標準ライブラリのみで実装し、UI をブラウザベースに変更（スマホ・タブレットからの操作、複数端末同期に対応）
- `Apply` / `Rename` ボタンを省略し、Enter またはフォーカスアウトで確定
- ブロードキャスト送信および `Target IP` サジェスト（複数インターフェースのブロードキャスト、`ArtPoll` 検出ノード）に対応
- `ArtPoll` (`0x2000`) / `ArtPollReply` (`0x2100`) による生存確認・ノード探索に対応
- 横 32 列 × 16 行（512ch）のリサイズ可能な `DMX Monitor`（スマホでは横画面フル表示）を追加
- `Advanced` 設定（Enttec DMX USB Pro 出力・`Per-page Target IP`）および `IP:Port` 入力に対応
- ページ削除時、1 つ前のページへ選択が移動するように変更

## 設定ファイル (JSON) の記述規則

文字コードは UTF-8 の JSON オブジェクト形式で記述します。未知のキーはエラーとなり、`universe` / `channel` / `value` は整数のみ有効です。

### ルートオブジェクト
| キー | 型 | 必須 | デフォルト | 説明 / 制約 |
| :--- | :--- | :--- | :--- | :--- |
| `target_ip` | string | 任意 | `"127.0.0.1"` | 送信先の IPv4 アドレス（前後空白は自動除去） |
| `pages` | array | 条件付き必須 | - | ページ設定配列（1 ページ以上必須）。`faders` と同時指定不可 |
| `faders` | array | 条件付き必須 | - | 単一ページ互換形式。指定時は `"Page 1"` として読み込み |

### `pages` 配列の各要素
| キー | 型 | 必須 | デフォルト | 説明 / 制約 |
| :--- | :--- | :--- | :--- | :--- |
| `name` | string | 任意 | `"Page 1"`, `"Page 2"`... | タブ表示名 |
| `faders` | array | 必須 | - | フェーダ設定配列（`[]` 可） |

### `faders` 配列の各要素
| キー | 型 | 必須 | デフォルト | 説明 / 制約 |
| :--- | :--- | :--- | :--- | :--- |
| `name` | string | 任意 | `"Fader"` | フェーダ表示名 |
| `universe` | integer | 任意 | `0` | DMX Universe (`0`〜`32767`) |
| `channel` | integer | 必須 | - | DMX Channel (`1`〜`512`) |
| `value` | integer | 任意 | `0` | 初期フェーダ値 (`0`〜`255`) |

### 記述例
```json
{
  "target_ip": "192.168.1.50",
  "pages": [
    {
      "name": "Front",
      "faders": [
        { "name": "Front L", "universe": 0, "channel": 1, "value": 200 },
        { "name": "Front R", "universe": 0, "channel": 2, "value": 200 }
      ]
    }
  ]
}
```

## コマンドラインオプション

| フラグ | デフォルト | 説明 |
| :--- | :--- | :--- |
| `-addr` | `:8080` | 待ち受けアドレス（`:8080` 使用中は空きポートに自動フォールバック） |
| `-ip` | `127.0.0.1` | 起動時の送信先 IPv4 アドレス |
| `-state` | `""` | 起動時に読み込む JSON ファイルのパス |
| `-no-browser` | `false` | ブラウザを自動で開かない（明示しない限り `-auto-exit` も無効） |
| `-auto-exit` | `true` | 全ブラウザタブが閉じられたら自動終了する |
| `-exit-grace` | `5s` | 最後のタブが閉じてから終了するまでの猶予時間 |
| `-version` | `false` | バージョンを表示して終了 |

## テスト・ビルド

```bash
go test -v ./...
```

Windows 向けビルド（ターミナル非表示）:
```powershell
go build -ldflags "-s -w -H=windowsgui" -o dist/artnet_sender_go_windows_amd64.exe ./cmd/artnet_sender
```

### リリース
`internal/version/version.go` のバージョンを更新し、`v*` タグ（例: `v0.1.0`）をプッシュすると、GitHub Actions（`.github/workflows/release.yml`）がテスト実行後に Windows / macOS / Linux 向けバイナリをビルドして GitHub Release に公開します。
