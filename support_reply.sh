#!/usr/bin/env bash
# Hermes お問い合わせ（support tickets）確認・返信スクリプト
#
# 運営側の返信経路が未実装のため、スクショ用に DB へ直接
# sender_role='admin' のメッセージを 1 件入れるためのもの。
# アプリ側は admin のメッセージを「運営」バッジ付きで表示する。
#
# 使い方 (hermes-backend のローカルリポジトリのルートで実行):
#   bash support_reply.sh                    # チケット一覧
#   bash support_reply.sh --show <ticketId>  # そのチケットのやり取りを表示
#   bash support_reply.sh --reply <ticketId> # 運営返信を INSERT する
#
# 返信文はカレントディレクトリの support_reply_body.txt に書いておく。
# 無ければ定型文を使う。--reply では status も in_progress に更新し、
# 挿入後のスレッドを表示して確認できるようにする。
#
# 前提は fix_event_points.sh と同じ (.env の MYSQL_* / mysql クライアント)。
# commit はしません (DB のデータ更新のみ)。

set -u

if [ ! -f ./.env ]; then
  echo "エラー: カレントディレクトリに .env がありません。"
  echo "hermes-backend のルートで実行してください。"
  exit 1
fi

set -a
# shellcheck disable=SC1091
. ./.env
set +a

DB_USER_VAL="${MYSQL_USER:-${DB_USER:-}}"
DB_NAME_VAL="${MYSQL_DATABASE:-${DB_NAME:-}}"
DB_HOST_VAL="${MYSQL_HOST:-${DB_HOST:-}}"
DB_PORT_VAL="${MYSQL_PORT:-${DB_PORT:-3306}}"
export MYSQL_PWD="${MYSQL_PWD:-${DB_PASS:-}}"

if [ -z "$DB_USER_VAL" ] || [ -z "$DB_NAME_VAL" ] || [ -z "$MYSQL_PWD" ]; then
  echo "エラー: .env から MYSQL_USER / MYSQL_PWD / MYSQL_DATABASE を読み取れませんでした。"
  exit 1
fi

if ! command -v mysql >/dev/null 2>&1; then
  echo "エラー: mysql クライアントが見つかりません。"
  exit 1
fi

MYSQL_ARGS=(-u "$DB_USER_VAL" -D "$DB_NAME_VAL" --default-character-set=utf8mb4)
if [ -n "$DB_HOST_VAL" ]; then
  case "$DB_HOST_VAL" in
    *:*) HOST_ONLY="${DB_HOST_VAL%%:*}"; PORT_FROM_HOST="${DB_HOST_VAL##*:}" ;;
    *)   HOST_ONLY="$DB_HOST_VAL";    PORT_FROM_HOST="" ;;
  esac
  MYSQL_ARGS+=(-h "$HOST_ONLY" -P "${PORT_FROM_HOST:-$DB_PORT_VAL}" --protocol=TCP)
elif [ -n "${INSTANCE_CONNECTION_NAME:-}" ]; then
  echo "エラー: INSTANCE_CONNECTION_NAME 方式のようです。"
  echo "Cloud SQL Auth Proxy 経由 (127.0.0.1) + .env に MYSQL_HOST=127.0.0.1 を足して再実行してください。"
  exit 1
fi

MODE="${1:-list}"
TICKET_ID="${2:-}"

case "$MODE" in
  list)
    echo "=== お問い合わせ一覧（新しい順） ==="
    mysql "${MYSQL_ARGS[@]}" -e "
SELECT t.id, t.subject, t.category, t.status, u.display_name AS asker,
       COUNT(m.id) AS msgs, t.created_at
FROM support_tickets t
JOIN users u ON u.id = t.user_id
LEFT JOIN support_messages m ON m.ticket_id = t.id
GROUP BY t.id, t.subject, t.category, t.status, u.display_name, t.created_at
ORDER BY t.created_at DESC;"
    ;;
  --show)
    if [ -z "$TICKET_ID" ]; then echo "使い方: bash support_reply.sh --show <ticketId>"; exit 1; fi
    echo "=== チケット情報 ==="
    mysql "${MYSQL_ARGS[@]}" -e "
SELECT t.id, t.subject, t.category, t.status, u.display_name AS asker, t.created_at
FROM support_tickets t
JOIN users u ON u.id = t.user_id
WHERE t.id = '${TICKET_ID}';"
    echo "=== やり取り ==="
    mysql "${MYSQL_ARGS[@]}" -e "
SELECT created_at, sender_role, body
FROM support_messages
WHERE ticket_id = '${TICKET_ID}'
ORDER BY created_at;"
    ;;
  --reply)
    if [ -z "$TICKET_ID" ]; then echo "使い方: bash support_reply.sh --reply <ticketId>"; exit 1; fi
    if [ -f ./support_reply_body.txt ]; then
      REPLY_BODY="$(cat ./support_reply_body.txt)"
      echo "返信文は support_reply_body.txt から読みました。"
    else
      REPLY_BODY="お問い合わせありがとうございます。運営事務局です。内容を確認いたしました。ご不便をおかけし申し訳ございません。引き続き Hermes をよろしくお願いいたします。"
      echo "support_reply_body.txt が無いため定型文を使います。"
    fi
    # SQL エスケープ（バックスラッシュは2重に、単一引用符は '' に）
    SQ="'"
    ESCAPED_BODY="${REPLY_BODY//\\/\\\\}"
    ESCAPED_BODY="${ESCAPED_BODY//$SQ/$SQ$SQ}"
    echo "=== 運営返信を INSERT ==="
    mysql "${MYSQL_ARGS[@]}" -e "
INSERT INTO support_messages (id, ticket_id, sender_id, sender_role, body)
VALUES (UUID(), '${TICKET_ID}', NULL, 'admin', '${ESCAPED_BODY}');
UPDATE support_tickets SET status = 'in_progress' WHERE id = '${TICKET_ID}';"
    echo "=== 挿入後のやり取り ==="
    mysql "${MYSQL_ARGS[@]}" -e "
SELECT created_at, sender_role, body
FROM support_messages
WHERE ticket_id = '${TICKET_ID}'
ORDER BY created_at;"
    echo "完了: 運営返信を 1 件追加し、status を in_progress にしました。"
    ;;
  *)
    echo "使い方:"
    echo "  bash support_reply.sh                    # 一覧"
    echo "  bash support_reply.sh --show <ticketId>  # やり取り表示"
    echo "  bash support_reply.sh --reply <ticketId> # 運営返信を INSERT"
    exit 1
    ;;
esac
