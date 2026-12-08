# Hermes 仕様書（SPEC）

Hermes の機能・通信・データ・デザインに関する仕様のSSOT。
対象リポジトリは `hermes-frontend` と `hermes-backend` の2つで、バックエンド側の
`docs/SPEC.md` に配置し、フロントエンドからは参照する。

---

## 1. プロジェクト概要と技術スタック

- **サービス名**: Hermes（AI窓口を備えたフリマアプリ・ハッカソン版）
- **リポジトリ構成（2リポジトリ分離・pushで自動デプロイ）**:
    - `hermes-frontend`: Vite + React + TypeScript（Vercel へ自動デプロイ）
    - `hermes-backend`: Go（Google Cloud Run へ自動デプロイ）
- **インフラ・外部サービス**:
    - DB: Cloud SQL（MySQL 8.0、`utf8mb4`、UTC統一）
    - 画像ストレージ: Google Cloud Storage（Backend経由アップロード）
    - AI: Gemini API
        - チャット・サイズ推定: `gemini-3.5-flash-lite`（環境変数 `GEMINI_MODEL` で変更可）
        - RAG用埋め込み: `gemini-embedding-001`（768次元・L2正規化）
- **ハッカソンの前提と実験装置**:
    - 実決済は実装しない。今回は `user_wallets` の仮想残高（`balance`）とポイント（`points`）による疑似決済で完結する。
    - ユーザーからAIへの窓口は1つに統合し、自然言語入力（＋画像添付）から検索・サイズ比較・出品下書き・交渉・エージェント登録を振り分ける。

## 2. 機能スコープ

| 領域 | 機能 | 主な使用テーブル |
| --- | --- | --- |
| 基盤 | カテゴリ、画像アップロード | `categories` |
| 認証 | サインアップ・ログイン・ログアウト、プロフィール、初期残高付与 | `users`, `user_auths`, `user_private_profiles`, `user_wallets` |
| 商品・取引 | 出品・一覧・詳細・編集、疑似購入・発送・受取・相互評価 | `items`, `item_images`, `orders`, `reviews` |
| 交流 | 公開コメント、二者間交渉（価格オファー）、いいね、ウィッシュリスト、通知 | `item_comments`, `negotiation_threads`, `negotiation_messages`, `likes`, `wishlists`, `notifications` |
| AI | AI単一窓口、出品時AIサイズ推定、実寸サイズ比較、AI設定 | `user_ai_settings`, `ai_sessions`, `ai_messages` |
| 検索・エージェント | BM25×ベクトル ハイブリッド検索、定期実行エージェント（自動検索/交渉/購入） | `item_search_documents`, `agent_tasks`, `agent_execution_logs` |
| ポイント・イベント | イベント割引・ポイント付与、招待報酬 | `events`, `invitations`, `wallet_transactions` |
| セール・サポート | 出品者セール、運営への問い合わせ | `support_tickets`, `support_messages`（および `items` のセール列） |

---

## 3. 通信プロトコル・インフラ規約

### 3.1 同一オリジン化（プロキシ）とCookie認証

Vercel（`*.vercel.app`）と Cloud Run（`*.run.app`）間のサードパーティCookie制限・CORS問題を回避するため、Frontend の `/api/*` はリバースプロキシで同一オリジン化される。

- **ローカル開発（`hermes-frontend/vite.config.ts`）**: `server.proxy` で `/api` を `http://localhost:8080` へ転送する。
- **本番環境（`hermes-frontend/vercel.json`）**: `rewrites` で `/api/:path*` を Cloud Run の `/api/:path*` へ転送し、それ以外は `/index.html`（SPA）へフォールバックする。
- **認証方式（ステートレスJWT in HttpOnly Cookie）**:
    - Cookie名: `hermes_session`
    - 属性: `HttpOnly; Path=/; SameSite=Lax`（本番HTTPS環境では `Secure` を付与）
    - ログアウト時は `Max-Age=-1` でCookieを破棄する。
    - FrontendのすべてのAPI通信は共通クライアント（`src/lib/apiClient.ts`）経由で `credentials: "include"` を付与する。
    - BackendのCORSは具体的な許可オリジン＋`AllowCredentials: true` を設定する（`*` は使用しない）。

### 3.2 命名・データ型・レスポンス規約

- **APIパス**: 正規プレフィックスは `/api/v1`。互換のため同一ハンドラが `/api` にもマウントされる。
- **命名規則**:
    - MySQL（テーブル名・列名）: `snake_case`
    - API JSON・TypeScript型: `camelCase`
    - Go構造体: `db:"display_name" json:"displayName"` のタグで相互変換する。
- **基本フォーマット**:
    - ID: UUID v4 文字列（`CHAR(36)`）。例外として `categories.id` のみ符号なし整数。
    - 日時: ISO 8601 UTC文字列（例: `"2026-12-03T10:00:00Z"`）。DBもUTC統一。
    - 金額・ポイント: 整数（円 / pt）。
    - 寸法: ミリメートル単位の数値（`widthMm`, `depthMm`, `heightMm`）。
- **成功レスポンス**:
    - 単体リソース: オブジェクト本体を返却。
    - 一覧リソース: `{ "items": [...], "nextCursor": "string | null" }` 形式（カーソルページング、1ページ最大50件）。
- **統一エラーレスポンス**:

```json
{
  "error": {
    "code": "INSUFFICIENT\_BALANCE",
    "message": "残高が不足しています。",
    "details": {}
  }
}
```

- ステータスコード: `400`（入力不正。フィールド単位のエラーは `details` にフィールド名→メッセージで入る）、`401`（未認証）、`403`（権限なし）、`404`（未存在）、`409`（売却済み・重複競合）、`500`（サーバー内部エラー）、`502`（AI上流エラー）。

### 3.3 画像アップロード規約（Backend経由）

- エンドポイント: `POST /api/v1/uploads/images`（`multipart/form-data`、フィールド名 `file`）
- 許可MIMEタイプ: `image/jpeg`, `image/png`, `image/webp`
- サイズ上限: **1枚 3MB 以下**（Frontend側でアップロード前に長辺1600px程度へ軽量リサイズすることを推奨）。
- 保存処理: BackendがGCSバケットへアップロードし、`{ "imageUrl": "...", "widthPx": 1200, "heightPx": 900 }` を返却する。
- **公開商品は画像1枚以上が必須**。画像なしの公開出品は Frontend / Backend の双方で検証され、Backendは `400` を返す。

### 3.4 リアルタイム更新規約（差分ポーリング統一）

Cloud Runのステートレス・複数インスタンス構成で Redis なしに確実に動作させるため、WebSocketおよびメモリ内SSEは採用せず、**差分ポーリング＋送信時即時反映**に統一する。

- **二者間交渉チャット**: スレッド画面を開いている間のみ **3秒間隔** で `GET /api/v1/negotiations/:threadId/messages?after=<lastCreatedAt>` を取得。送信時はPOSTレスポンスを即座にUIへ反映する。
- **通知**: Root Layoutで **20秒間隔**（およびタブ復帰時）に `GET /api/v1/notifications?unreadOnly=true` を取得。
- **AI単一窓口**: `POST /api/v1/ai/chat` の通常JSONレスポンスで処理する。

---

## 4. AI単一窓口およびSPA連動プロトコル

### 4.1 Frontend SPA原則

1. **永続シェル原則**: AI窓口UIと `UiActionDispatcher` は最上位の Root Layout（`<BrowserRouter>` 直下の共通レイアウト）に配置され、画面遷移時にアンマウントされない。
2. **クライアントサイドルーティング**: 画面遷移はReact Routerの `navigate` を使用する（ハードリロードは行わない）。
3. **URLクエリ駆動**: 検索キーワード、価格上限、カテゴリ、ソート順、販売状態フィルタは**URLクエリパラメータを正**とする（例: `/items?q=高校数学&maxPrice=3000&saleStatus=on_sale`）。各ページはURLクエリの変化を監視してデータを再取得する。出品フォームの下書きなどURLに収まらない大きなデータのみ永続Store経由で受け渡す。

### 4.2 AI単一窓口入出力契約（`POST /api/v1/ai/chat`）

- Request:

```json
{
  "sessionId": "uuid-or-null",
  "message": "3000円以下で高校数学の参考書探して",
  "imageUrls": [],
  "currentPath": "/items/uuid"
}
```

- Response:

```json
{
  "sessionId": "uuid",
  "message": "条件に合う12件を表示しました。",
  "uiActions": [
    {
      "type": "NAVIGATE",
      "executionMode": "auto",
      "announcement": "検索結果「高校数学 参考書・¥3,000以下」を表示しています",
      "payload": {
        "path": "/items",
        "query": { "q": "高校数学 参考書", "maxPrice": "3000" }
      }
    }
  ]
}
```

- **`executionMode`&#32;の使い分け**:
    - `"auto"`: 副作用のない操作（検索結果遷移、商品詳細遷移、サイズ比較表示）。静かな1行通知バー（`announcement`＋「前の画面に戻る」リンク）を表示しつつ即座にSPA遷移・反映する。
    - `"confirm"`: 副作用のある操作（値下げ交渉オファー送信、出品フォームへの上書き流し込み、購入実行）。自動実行せずAI窓口内に確認カードを表示し、ユーザーの明示的なクリック後に実行する。
- **`uiActions[].type`&#32;カタログ**:
    - `NAVIGATE`: `payload: { path, query? }`
    - `SHOW_ITEM_CARDS`: `payload: { items: ItemSummary[] }`
    - `OPEN_SIZE_COMPARE`: `payload: { itemId, imageUrl, widthMm, depthMm, heightMm, referenceObject }`
    - `FILL_LISTING_FORM`: `payload: { title, description, categoryId, basePrice, widthMm, depthMm, heightMm, imageUrls }`
    - `CONFIRM_ACTION`: `payload: { actionType, title, description, apiEndpoint, apiMethod, apiBody }`
    - `SHOW_TOAST`: `payload: { message }`

### 4.3 Geminiツール設計

ツールは以下の7つに集約し、ルーティング精度を担保する。チャット1リクエストに対し、Backend内部でGeminiとのツール実行ループを最大4往復まで回す。

1. `search_items`: SQLフィルタ＋BM25×ベクトル ハイブリッド検索を実行し、`NAVIGATE`（`/items?...`）を返す。
2. `navigate_page`: 指定ページ（出品・交渉・ウィッシュリスト・エージェント・マイページ等）への遷移を返す。
3. `open_size_compare`: 対象商品の寸法・画像情報を引き、`OPEN_SIZE_COMPARE` を返す。
4. `prepare_listing_draft`: 添付画像と説明から寸法・出品情報を推定し、`FILL_LISTING_FORM`（`confirm`）を返す。
5. `manage_wishlist`: ウィッシュリストの追加・削除を行う。
6. `propose_negotiation`: 交渉オファー案を作成し、`CONFIRM_ACTION`（`confirm`）を返す。
7. `create_agent_task`: 定期実行エージェントの検索条件・実行モードを登録する。

### 4.4 AIの回答方針（ハルシネーション防止）

AI単一窓口のシステム指示には、アプリの機能に関する正確な情報を埋め込み、以下を保証する。

- **機能の真実表**: クーポン機能は存在しない。購入時の割引・特典は「開催中イベントの割引（自動適用）」「保有ポイントの利用」「出品者のセール価格」「価格交渉で合意した価格」のみ。存在しない機能は、存在する前提で案内せず「このアプリにはその機能はありません」と答える。
- **根拠の限定**: ポイント残高・残高・評価などツールで取得できない情報は推測で答えず、確認できる画面へ案内する。閲覧中商品については、コンテキストとして与えられた価格・寸法・状態だけを根拠にする。
- **検索の進め方**: 目的・用途の相談は具体的なキーワード・カテゴリ・価格帯に翻訳して検索する。結果が無い場合は見つかったふりをせず、条件を広げる提案をする。
- **販売状況の明示**: 売り切れ・取引中の商品は購入できないと伝える。
- **確認の原則**: 対象や予算が特定できない交渉・購入・エージェント登録は、実行前に確認質問をする。金銭・外部影響のある操作は必ず確認UI（`CONFIRM_ACTION`）経由にする。

### 4.5 サイズ推定（`POST /api/v1/ai/estimate-size`）

- 入力: 画像URL群＋タイトル・説明・カテゴリのヒント。出力: 寸法（幅・奥行・高さ mm）、重量、サイズラベル、信頼度（`high`/`medium`/`low`）、推定根拠、タイトル・説明文の提案。
- **軸の定義**: 商品を通常の使用・陳列の姿勢で置いたときを基準に、幅=左右、奥行=前後、高さ=上下。本・冊子は 幅=短辺、奥行=背の厚み、高さ=長辺。規格サイズがある商品（本の判型、ボールの号数等）は規格値を優先する。
- **推定範囲（object\_bbox）**: レスポンスには各画像内の商品本体の範囲 `objectBboxes`（0–1000正規化座標）が含まれる。出品時に画像と一緒に保存され（`item_images.object_bbox`）、実寸比較UIで写真の対象範囲を指し示すために使われる。座標が不正な場合、その範囲だけを破棄し推定全体は失敗させない。
- 推定で得た寸法で出品された商品は `items.size_source = 'ai_estimated'` となり、一覧・詳細に「AIサイズ推定済み」の表示が付く。

---

## 5. 検索仕様（BM25 × ベクトル ハイブリッド検索）

- 検索モードは `searchMode=hybrid`（Frontendの既定）と `sql`（完全一致系）の2種。
- 候補集合は `items` へのSQL絞り込み（公開状態、販売状態、価格帯、カテゴリ）で最大1000件に限定し、その内側でBM25スコアと埋め込みコサイン類似度を統合する。
- 検索テキストはタイトル・カテゴリ名・状態・サイズラベル・寸法・説明文から構築される。**カテゴリ名はBM25側のテキストからは除外**する（カテゴリ語でカテゴリ全品が一致してしまう汚染の防止）。埋め込み用テキストには含める。
- 採用条件（無関係な商品の混入防止）:
    - BM25のヒットは、最上位スコアの40%未満のものを採用しない。
    - ベクトルのみのヒットは、類似度0.62以上、かつ最上位との差0.03以内、上位10件までに限る。
    - BM25の裏付けがあるヒットは類似度0.45以上で採用する。
- 商品の出品・編集時に検索ドキュメント（テキストと埋め込み）は同期的に再生成される。

---

## 6. データベース設計（MySQL 8.0 / 全26テーブル）

### 6.1 重要設計ルール

- **セキュリティ分離**: 公開プロフィール（`users`）、認証（`user_auths`）、秘匿設定（`user_private_profiles`）、金銭（`user_wallets`）、AI権限（`user_ai_settings`）を1対1で分離する。公開APIに認証・住所・決済情報を含めない。
- **ステータス3軸分離**: 公開軸（`items.visibility`: `draft`/`public`/`private`/`deleted`）、販売軸（`items.sale_status`: `on_sale`/`reserved`/`sold`）、取引・発送軸（`orders.shipping_status`: `pending_shipment`/`shipped`/`delivered`/`completed`/`cancelled`）を混ぜない。
    - UI表示用には3軸から導出される単一の表示ステータス（販売中 / セール中 / 売り切れ / 取引中 / 下書き / 非公開）を Backend が計算して返し、画面側はバッジを1つだけ表示する。
- **取引スナップショット**: 決済時の商品価格・割引額・利用ポイント・手数料率・**運営の利益**（`platform_fee_amount`）・出品者売上・配送先住所は、取引確定時の値として `orders` に保持する。注文リクエストの配送先住所フィールドは `shippingAddress`（レスポンス側のスナップショット名 `shippingAddressSnapshot` とは別）。
- **二重購入防止**: キャンセル後の再購入を許容するため `orders.item_id` には `UNIQUE` を貼らず、購入トランザクション内で `items` 行を `SELECT ... FOR UPDATE` でロックし `sale_status = 'on_sale'` を検証して `sold` に更新する。
- **インデックスなしハイブリッド検索**: `item_search_documents` に `search_text` と `embedding`（JSON配列）を保持。検索時は `items` と `JOIN` して構造条件で絞り込んだ候補に対してGo側でBM25スコアとコサイン類似度を計算し統合する（詳細は「5. 検索仕様」）。
- **JSON列規約**: MySQL 8.0環境差によるマイグレーション失敗を防ぐため、`JSON` 列にはDDL上の `DEFAULT` 句を書かず `NULL` 許容またはアプリ側挿入とする。

### 6.2 テーブル一覧と主要カラム

| テーブル名 | 責務 | 主なカラム（PK / FK / 主要属性） |
| --- | --- | --- |
| `users` | 公開プロフィール | `id`(PK), `display_name`, `avatar_url`, `bio`, `invite_code`(UQ), `rating_avg`, `rating_count` |
| `user_auths` | 認証情報 | `user_id`(PK,FK), `email`(UQ), `password_hash`, `role`, `last_login_at` |
| `user_private_profiles` | 秘匿個人情報・設定 | `user_id`(PK,FK), `postal_code`, `address`, `notification_settings`(JSON), `payment_method_info`(JSON) |
| `user_wallets` | 残高・ポイント | `user_id`(PK,FK), `balance`, `points` |
| `user_ai_settings` | AI設定・自動実行権限 | `user_id`(PK,FK), `custom_instructions`, `default_compare_object`, `allow_auto_wishlist`, `allow_auto_negotiation`, `allow_auto_purchase`, `max_auto_purchase_price` |
| `categories` | カテゴリマスター | `id`(PK,INT), `parent_id`(FK), `name`, `slug`(UQ), `display_order` |
| `items` | 商品本体・寸法・セール | `id`(PK), `seller_id`(FK), `category_id`(FK), `title`, `description`, `item_condition`, `base_price`, `cost_price`, `sale_price`, `sale_starts_at`, `sale_ends_at`, `visibility`, `sale_status`, `width_mm`, `depth_mm`, `height_mm`, `weight_g`, `size_label`, `size_source`, `like_count` |
| `item_images` | 複数商品画像 | `id`(PK), `item_id`(FK), `image_url`, `display_order`, `width_px`, `height_px`, `object_bbox`(JSON) |
| `item_search_documents` | 検索データ | `item_id`(PK,FK), `search_text`, `embedding`(JSON), `embedding_model` |
| `events` | イベントマスター | `id`(PK), `title`, `event_type`, `description`, `discount_rate`, `bonus_points`, `point_multiplier`, `conditions`(JSON), `starts_at`, `ends_at`, `is_active` |
| `negotiation_threads` | 二者間交渉スレッド | `id`(PK), `item_id`(FK), `buyer_id`(FK), `seller_id`(FK), `agreed_price`, `status` (`UQ(item_id, buyer_id)`) |
| `negotiation_messages` | 交渉・取引メッセージ | `id`(PK), `thread_id`(FK), `sender_id`(FK), `sender_type`(`user`/`agent`), `body`, `proposed_price`, `offer_status` |
| `orders` | 決済・発送・利益確定値 | `id`(PK), `item_id`(FK), `buyer_id`(FK), `seller_id`(FK), `negotiation_thread_id`(FK), `applied_event_id`(FK), `payment_method`, `item_price`, `discount_amount`, `points_used`, `total_paid_amount`, `platform_fee_rate`, `platform_fee_amount`, `seller_payout_amount`, `shipping_status`, `shipping_address_snapshot`(JSON), `purchased_by`, `shipped_at`, `completed_at` |
| `reviews` | 取引後相互評価 | `id`(PK), `order_id`(FK), `reviewer_id`(FK), `reviewee_id`(FK), `rating`, `comment` (`UQ(order_id, reviewer_id)`) |
| `item_comments` | 商品公開コメント | `id`(PK), `item_id`(FK), `user_id`(FK), `body`, `is_deleted` |
| `likes` | いいね | `user_id`(PK,FK), `item_id`(PK,FK) |
| `wishlists` | ウィッシュリスト | `id`(PK), `user_id`(FK), `item_id`(FK), `added_by`, `agent_task_id`(FK), `note` (`UQ(user_id, item_id)`) |
| `notifications` | 通知 | `id`(PK), `user_id`(FK), `notification_type`, `title`, `body`, `link_url`, `is_read` |
| `ai_sessions` | AIチャットセッション | `id`(PK), `user_id`(FK), `title` |
| `ai_messages` | AI会話・UIアクション | `id`(PK), `session_id`(FK), `role`, `content`, `attached_image_urls`(JSON), `tool_calls`(JSON), `ui_action`(JSON) |
| `agent_tasks` | 定期実行エージェント | `id`(PK), `user_id`(FK), `name`, `search_query`, `filter_conditions`(JSON), `action_mode`, `target_negotiation_price`, `interval_minutes`, `is_active`, `last_run_at`, `next_run_at` |
| `agent_execution_logs` | エージェント実行履歴 | `id`(PK), `agent_task_id`(FK), `status`, `matched_item_ids`(JSON), `actions_taken`(JSON), `summary`, `executed_at` |
| `invitations` | 招待追跡 | `id`(PK), `inviter_id`(FK), `invitee_id`(FK,UQ), `event_id`(FK), `reward_granted` |
| `wallet_transactions` | 残高・ポイント履歴 | `id`(PK), `user_id`(FK), `currency_type`, `amount_delta`, `reason`, `order_id`(FK), `event_id`(FK) |
| `support_tickets` | 運営問い合わせ | `id`(PK), `user_id`(FK), `subject`, `status`, `related_item_id`(FK), `related_order_id`(FK) |
| `support_messages` | 運営返信履歴 | `id`(PK), `ticket_id`(FK), `sender_id`(FK), `sender_role`, `body` |

---

## 7. APIエンドポイント一覧（`/api/v1`）

### 認証・ユーザー

| Method | Path | Auth | 役割 |
| --- | --- | --- | --- |
| `POST` | `/api/v1/auth/signup` | 不要 | 新規登録（`inviteCode` 任意、初期残高付与＋Cookie発行） |
| `POST` | `/api/v1/auth/login` | 不要 | ログイン（Cookie発行） |
| `POST` | `/api/v1/auth/logout` | 要 | ログアウト（Cookie破棄） |
| `GET` | `/api/v1/me` | 要 | 自身のプロフィール・秘匿設定・ウォレット残高取得 |
| `PATCH` | `/api/v1/me/profile` | 要 | プロフィール・住所・通知設定・決済モック情報更新 |
| `GET` | `/api/v1/users/:userId` | 不要 | 他ユーザーの公開プロフィール・評価・出品一覧取得 |

### カテゴリ・画像・商品

| Method | Path | Auth | 役割 |
| --- | --- | --- | --- |
| `GET` | `/api/v1/categories` | 不要 | カテゴリ一覧取得 |
| `POST` | `/api/v1/uploads/images` | 要 | 画像アップロード（Backend→GCS、URLとpxサイズ返却） |

| `GET` | `/api/v1/items` | 不要 | 商品一覧・検索（`q`, `categoryId`, `minPrice`, `maxPrice`, `saleStatus`, \`searchMode=sql\\ | hybrid`,&#32;`sort`,&#32;`cursor`）。ログイン時は各商品に&#32;`isLiked`&#32;/&#32;`isWishlisted\` が付く |

| `POST` | `/api/v1/items` | 要 | 商品出品（複数画像・寸法含む、検索ドキュメント生成）。公開時は画像1枚以上が必須 |
| `GET` | `/api/v1/items/:itemId` | 不要 | 商品詳細取得 |
| `PATCH` | `/api/v1/items/:itemId` | 要 | 商品編集・公開切替・セール価格設定（出品者のみ） |
| `DELETE` | `/api/v1/items/:itemId` | 要 | 商品論理削除（`visibility='deleted'`） |

### 取引・評価

| Method | Path | Auth | 役割 |
| --- | --- | --- | --- |
| `POST` | `/api/v1/orders` | 要 | 疑似購入確定（`itemId`, `paymentMethod`, `pointsToUse`, `shippingAddress`, `negotiationThreadId?`, `eventId?`） |

| `GET` | `/api/v1/orders` | 要 | 自身の取引一覧（\`role=buyer\\ | seller\`） |

| `GET` | `/api/v1/orders/:orderId` | 要 | 取引詳細（当事者のみ） |
| `PATCH` | `/api/v1/orders/:orderId/status` | 要 | 発送通知・受取完了・キャンセル |
| `POST` | `/api/v1/orders/:orderId/reviews` | 要 | 取引後相互評価の投稿 |

### コメント・交渉・アクティビティ

| Method | Path | Auth | 役割 |
| --- | --- | --- | --- |
| `GET` | `/api/v1/items/:itemId/comments` | 不要 | 公開コメント一覧（各コメントに投稿者 `author: {id, displayName, avatarUrl}` を含む） |
| `POST` | `/api/v1/items/:itemId/comments` | 要 | 公開コメント投稿 |
| `GET` | `/api/v1/negotiations` | 要 | 二者間交渉スレッド一覧 |
| `POST` | `/api/v1/items/:itemId/negotiations` | 要 | 交渉スレッド開始（既存あれば返却） |
| `GET` | `/api/v1/negotiations/:threadId/messages` | 要 | メッセージ取得（ポーリング用 `?after=` 対応） |
| `POST` | `/api/v1/negotiations/:threadId/messages` | 要 | メッセージ送信（任意で `proposedPrice` 付与） |
| `POST` | `/api/v1/negotiations/:threadId/offers/:messageId/respond` | 要 | 価格オファーの承認・拒否 |
| `POST` | `/api/v1/items/:itemId/like` | 要 | いいね追加 |
| `DELETE` | `/api/v1/items/:itemId/like` | 要 | いいね解除 |
| `GET` | `/api/v1/likes` | 要 | 自分がいいねした商品一覧（新しい順、削除済みを除く） |
| `GET` | `/api/v1/wishlists` | 要 | ウィッシュリスト一覧 |
| `POST` | `/api/v1/wishlists` | 要 | ウィッシュリスト追加 |
| `DELETE` | `/api/v1/wishlists/:itemId` | 要 | ウィッシュリスト削除 |
| `GET` | `/api/v1/notifications` | 要 | 通知一覧（`?unreadOnly=true`） |
| `PATCH` | `/api/v1/notifications/:notificationId/read` | 要 | 通知既読化 |

### AI単一窓口・サイズ推定・エージェント

| Method | Path | Auth | 役割 |
| --- | --- | --- | --- |
| `GET` | `/api/v1/ai/settings` | 要 | AIカスタマイズ・エージェント権限設定取得 |
| `PATCH` | `/api/v1/ai/settings` | 要 | AIカスタマイズ・エージェント権限設定更新 |
| `GET` | `/api/v1/ai/sessions` | 要 | AIチャットセッション一覧 |
| `GET` | `/api/v1/ai/sessions/:sessionId/messages` | 要 | AIセッション履歴取得 |
| `POST` | `/api/v1/ai/chat` | 要 | AI単一窓口チャット送信（ツール実行＋`uiActions` 返却） |
| `POST` | `/api/v1/ai/estimate-size` | 要 | 出品画面用：画像＋テキストからの寸法推定（`objectBboxes` を含む） |
| `GET` | `/api/v1/agents/tasks` | 要 | 定期実行エージェント一覧 |
| `POST` | `/api/v1/agents/tasks` | 要 | エージェントルール登録 |
| `PATCH` | `/api/v1/agents/tasks/:taskId` | 要 | エージェントルール編集・有効/停止切替 |
| `DELETE` | `/api/v1/agents/tasks/:taskId` | 要 | エージェントルール削除 |
| `GET` | `/api/v1/agents/tasks/:taskId/logs` | 要 | エージェント実行履歴取得 |
| `POST` | `/api/v1/agents/tasks/:taskId/run` | 要 | デモ・検証用：タスク即時実行 |
| `POST` | `/api/v1/internal/agents/tick` | 内部トークン | Cloud Schedulerからの定期実行トリガー（`X-Scheduler-Secret` 検証） |

### イベント・ポイント・運営連絡

| Method | Path | Auth | 役割 |
| --- | --- | --- | --- |
| `GET` | `/api/v1/events` | 不要 | 開催中イベント一覧 |
| `GET` | `/api/v1/wallet/transactions` | 要 | 残高・ポイント増減履歴 |
| `GET` | `/api/v1/support/tickets` | 要 | 運営問い合わせ一覧 |
| `POST` | `/api/v1/support/tickets` | 要 | 運営問い合わせ作成 |
| `GET` | `/api/v1/support/tickets/:ticketId/messages` | 要 | 運営スレッドメッセージ取得 |
| `POST` | `/api/v1/support/tickets/:ticketId/messages` | 要 | 運営スレッドへ返信 |

---

## 8. デザインシステム（Photo-First Neutral ベース）

色彩・余白・タイポグラフィ・写真調和・低認知負荷の規律を全画面・全コンポーネントで統一する。

### 8.1 デザイントークン（`src/styles/tokens.css` が正本）

生のカラーコード（HEX / RGB）を個別コンポーネントへ直書きせず、以下のCSS変数を使用する。

```css
:root {
  /\* Surface & Canvas (90%以上を無彩色で維持) \*/
  --bg: #FFFFFF;
  --surface-subtle: #F7F7F7;
  --surface-hover: #F1F1F1;

  /\* Hairline Borders \*/
  --border: rgba(0, 0, 0, 0.08);
  --border-strong: rgba(0, 0, 0, 0.14);

  /\* Text Hierarchy \*/
  --text-primary: #222222;
  --text-secondary: #666666;
  --text-muted: #8A8A8A;

  /\* Accents (抑制的に使用) \*/
  --accent: #D93848;
  --accent-hover: #C22D3C;
  --ink: #1A1A1A;

  /\* Semantic (状態通知のテキストや最小バッジのみに使用) \*/
  --semantic-danger: #C81E1E;
  --semantic-success: #15803D;

  /\* Radius \*/
  --radius-sm: 8px;
  --radius-md: 12px;
  --radius-lg: 16px;
  --radius-pill: 999px;

  /\* Elevation (多層・極薄シャドウ) \*/
  --shadow-sm: 0 1px 2px rgba(0, 0, 0, 0.04), 0 2px 8px rgba(0, 0, 0, 0.04);
  --shadow-sheet: 0 4px 12px rgba(0, 0, 0, 0.06), 0 16px 40px rgba(0, 0, 0, 0.10);

  /\* Spacing Scale (4px / 8px ベース) \*/
  --space-1: 4px;
  --space-2: 8px;
  --space-3: 12px;
  --space-4: 16px;
  --space-5: 20px;
  --space-6: 24px;
  --space-8: 32px;
  --space-12: 48px;

  /\* Typography \*/
  --font-sans: "Inter", -apple-system, BlinkMacSystemFont, "Hiragino Sans", "Hiragino Kaku Gothic ProN", "Yu Gothic UI", sans-serif;
}
```

### 8.2 視覚規律・写真調和

- **写真調和（Photo-First）**:
    - ユーザーが撮影する雑多な色温度・背景の写真と干渉しないよう、キャンバスは純白（`--bg`）と極淡グレー（`--surface-subtle`）の無彩色で統一する。
    - 商品カードは過度な外枠線（ボーダー）で囲わず、写真の丸み（`--radius-md`）と極薄インセット境界（`inset 0 0 0 1px rgba(0, 0, 0, 0.05)`）および十分な余白（グリッド間隔 `20px〜28px`）で構造を作る。
    - 写真の上に載せる要素は最小限に抑える（状態タグ、いいね/ブックマークの状態マーク、AI推定タグ程度）。
- **色の規律**:
    - ブランドアクセント（`--accent: #D93848`）は出品ボタンやブランド記号など最重要の1〜2点のみに使用する。
    - 選択中フィルタ・送信ボタン・確認アクション等の一般的な強調には墨黒（`--ink: #1A1A1A`）を使用する。
    - AI機能にも紫・青のグラデーション、発光シャドウ、ネオン配色を使わない。AI窓口もアプリ全体と同じ白・グレー・墨黒のトーンに馴染ませる。
- **低認知負荷（Progressive Disclosure）**:
    - 1画面の同時表示要素を最小化する。ヘッダーに残高・ポイント・イベント告知・エージェント稼働数などを詰め込まず、マイページや専用メニューへ段階開示する。
    - 商品一覧カードに表示する情報は「写真」「商品名（最大2行省略）」「補足1行（状態・サイズなど）」「価格」を基本とする。
    - ユーザー向けUIに内部技術用語（`Hybrid RAG`、`BM25`、類似度スコア、ツール名生ログ等）を露出させない。
- **タイポグラフィとアイコン**:
    - 装飾目的の絵文字やキラキラ記号（`✦` 等）をUIラベルに使用しない。
    - アイコンは均一な `1.5px〜1.6px` ストロークのモノクロ線画SVG（Lucide相当）に統一する。
    - 価格・件数・寸法などの数値には本文サンセリフ＋`font-variant-numeric: tabular-nums` を適用し、桁揃えと自然な可読性を両立する。
    - 本文の行間は `1.5〜1.6` を基本とする。
- **AI自動遷移のフィードバック**:
    - `executionMode: "auto"` で画面遷移が発生した場合は、強い警告バナーではなく `--surface-subtle` 背景の静かな1行通知バーに遷移内容と「前の画面に戻る」リンクを表示する。
- **実寸サイズ比較**:
    - 比較図は商品の寸法そのものを描くもので、商品写真を寸法の枠に引き伸ばして表示しない。描く面は3面（幅×高さ / 幅×奥行 / 奥行×高さ）のうち最大面積の面とし、「商品の正面の大きさ」のように面の意味を明示する。写真は実寸と誤認されない位置にサムネイルとして添える。
    - シート状の参照物（A4用紙、クリアファイル、定規、カード）は商品の面の向きに合わせて回転させる。

---

## 9. リポジトリ構成

- **`hermes-backend`（Go）**:
    - **Go module**: `github.com/stranger86952/hermes-backend`（`internal/...` の import はすべてこのプレフィックスを使用）
    - **使用ライブラリ**: HTTPルーターは `github.com/go-chi/chi/v5`（パスパラメータは `chi.URLParam`）、DBアクセスは標準 `database/sql` + `github.com/go-sql-driver/mysql`（ORM不使用、`ParseTime=true`・UTC統一）
    - `docs/`: 本仕様書（`SPEC.md`）
    - `migrations/`: `001_init.sql`（全テーブルDDL）、`002_seed_categories.sql`
    - `main.go`: エントリポイント・DB接続・DI・ルーティング
    - `internal/handler/`: HTTP入出力・バリデーション・Cookie操作
    - `internal/service/`: ビジネスロジック・トランザクション・Gemini連携
    - `internal/search/`: ハイブリッド検索（BM25・ベクトル統合）
    - `internal/ai/`: Geminiクライアント・埋め込みクライアント
    - `internal/repository/`: MySQLクエリ・画像ストレージ（`ImageStorage`）
    - `internal/middleware/`: JWT Cookie認証（`RequireAuth`）・CORS・統一レスポンス/エラーハンドリング
    - `internal/model/`: DBモデルおよびAPI DTO（`db` / `json` タグ定義・`AppError`・`Optional[T]`）
- **`hermes-frontend`（Vite + React + TS）**:
    - `src/styles/tokens.css`: デザイントークン定義（正本）
    - `src/types/api.ts`: API共通型および `UiAction` 型定義
    - `src/lib/apiClient.ts`: `credentials: "include"`・統一エラー処理内蔵のHTTPクライアント
    - `src/components/ui/`: 共通UIプリミティブ（`Button`, `Input`, `Modal`, `Toast`, `ItemCard` 等）
    - `src/components/layout/RootLayout.tsx`: 永続ヘッダー・AI単一窓口・`UiActionDispatcher`・通知ポーリング
    - `src/pages/`: 機能別ページ（URLクエリ駆動）