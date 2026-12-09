# Hermes バックエンド

次世代フリマアプリ「Hermes」のサーバー側です。商品の出品・購入、ユーザー同士の交渉、
AI による相談や商品サイズの推定など、アプリの処理とデータをすべて担います。

- デモ: https://hermes-henna-rho.vercel.app/
- 画面側のリポジトリ: [hermes-frontend](https://github.com/stranger86952/hermes-frontend)
- 詳細な仕様: [docs/SPEC.md](docs/SPEC.md)（このリポジトリ内）

## 全体の構成

```mermaid
flowchart LR
  FE["フロントエンド<br/>(Vercel)"] -->|HTTPS| BE["このバックエンド<br/>(Cloud Run)"]
  BE --> DB[("Cloud SQL<br/>MySQL")]
  BE --> GCS["Cloud Storage<br/>(商品画像)"]
  BE --> AI["Gemini API<br/>(相談・サイズ推定・検索)"]
```

利用者の画面操作はすべてこのサーバーを通ります。データの保存先はデータベース、
画像はストレージ、AI が必要な処理は Gemini、と役割ごとに外部サービスへ分けています。

## 技術スタック

| 要素 | 使っているもの | 役割 |
|---|---|---|
| 言語 | Go | サーバー本体 |
| Web の枠組み | chi | リクエストの振り分け |
| データベース | MySQL（Cloud SQL） | 商品・注文・ユーザー等の保存 |
| AI | Gemini API | AI 相談、サイズ推定、検索用のベクトル生成 |
| 画像保存 | Cloud Storage | 商品画像の置き場所 |
| 実行環境 | Cloud Run | このサーバーの稼働場所 |

## 工夫した点

**商品の状態を3つの軸に分けた**
「下書き／公開中」といった表示状態、「販売中／売約済み」の販売状態、
「発送待ち／完了」の配送状態は別々のものとして管理しています。
混ぜて1つの状態にすると組み合わせが爆発するので分け、画面に出す状態は
この3つから機械的に決まるようにしました。

**検索は「キーワード一致」と「意味の近さ」の併用（ハイブリッド検索）**
キーワード検索（BM25）だけでは言い換えに対応できず、意味検索（ベクトル）だけでは
関係ない商品まで「近いもの」として拾ってしまいます。両方を組み合わせ、
スコアが基準に届かない候補は足切りする規則を入れて、無関係な商品が
大量に混ざる問題を抑えました。

**AI の操作は「提案」と「実行」を分けた**
AI 相談は、検索や画面移動などの軽い操作はその場で実行しますが、
購入のようにお金が動く操作は必ず確認画面を挟みます。
また、存在しない機能（クーポンなど）を AI が勝手に案内しないよう、
「実在する機能の一覧」を AI への指示に含めています。

**サイズ推定は「商品のどこを測ったか」まで保存する**
写真から商品サイズを推定するとき、商品本体の写っている範囲（座標）も
一緒に保存します。画面側はその範囲を手がかりに、実寸比較の表示の
ズレを小さくしています。

## ディレクトリ構成

| 場所 | 役割 |
|---|---|
| `main.go` | 起動処理と、URL と担当処理の対応付け |
| `internal/handler/` | HTTP の入口。リクエストを受けて結果を返す |
| `internal/service/` | 業務ルール（購入可否、ポイント計算など） |
| `internal/repository/` | データベースの読み書き |
| `internal/model/` | データの型と、エラーコードの定義 |
| `internal/search/` | ハイブリッド検索の実装 |
| `internal/ai/` | Gemini API との接続 |
| `internal/middleware/` | 認証、エラー応答の統一形式など |
| `migrations/` | データベースの表定義（SQL） |

## ローカルで動かす

前提: Go と MySQL が必要です。

```bash
# 1. データベースを用意し、表を作成
mysql -u root -e "CREATE DATABASE hackathon;"
for f in migrations/*.sql; do mysql -u root hackathon < "$f"; done

# 2. 環境変数を設定（.env ファイルでも可）
cp .env.example .env   # 無い場合は下の表を見て作成

# 3. 起動
go run .
```

主な環境変数:

| 名前 | 意味 |
|---|---|
| `PORT` | 待ち受けポート（省略時は 8080） |
| `MYSQL_USER` / `MYSQL_PWD` / `MYSQL_DATABASE` | データベース接続情報 |
| `MYSQL_HOST` / `MYSQL_PORT` | TCP 接続時（省略時は Cloud SQL のソケット接続） |
| `JWT_SECRET` | ログインセッションの署名鍵 |
| `GEMINI_API_KEY` | Gemini の API キー |
| `GEMINI_MODEL` | AI のモデル名（本番は gemini-3.5-flash-lite） |
| `GCS_BUCKET_NAME` | 画像保存先のバケット（未設定なら ./uploads に保存） |
| `SCHEDULER_SECRET` | 定期実行用の内部エンドポイントの合言葉 |
| `CORS_ALLOWED_ORIGINS` | アクセスを許可する画面側の URL |

## テスト

```bash
go test ./...
```

検索の足切りルールやポイント計算など、業務ルールの要所にテストがあります。
