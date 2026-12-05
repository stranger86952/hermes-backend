-- File: migrations/003_phase6_points_events.sql

SET NAMES utf8mb4;
SET TIME_ZONE = '+00:00';

-- 同一注文に対するポイント二重付与・二重決済・二重返金を DB レベルでも防止する一意制約
-- （MySQL では NULL を含む UNIQUE KEY は複数行許容されるため、order_id IS NULL の招待報酬等には影響しない）
SET @idx_exists := (
  SELECT COUNT(*)
  FROM information_schema.statistics
  WHERE table_schema = DATABASE()
    AND table_name = 'wallet_transactions'
    AND index_name = 'uq_wallet_tx_order_reason'
);

SET @ddl := IF(
  @idx_exists = 0,
  'ALTER TABLE wallet_transactions ADD UNIQUE KEY uq_wallet_tx_order_reason (order_id, currency_type, reason)',
  'SELECT 1'
);

PREPARE stmt FROM @ddl;
EXECUTE stmt;
DEALLOCATE PREPARE stmt;

-- ==========================================
-- デモ用イベントの冪等シード（現在開催中として即時利用可能）
-- ==========================================

INSERT INTO events (
  id,
  title,
  event_type,
  description,
  discount_rate,
  bonus_points,
  conditions,
  starts_at,
  ends_at,
  is_active
) VALUES
(
  '00000000-0000-4000-8000-00000000bf01',
  'ブラックフライデー ポイント2倍キャンペーン',
  'point_multiplier',
  '期間中の商品購入（取引完了時）に獲得できる Hermes ポイントが通常の2倍になります。',
  NULL,
  2,
  JSON_OBJECT('pointMultiplier', 2, 'minItemPrice', 0),
  DATE_SUB(UTC_TIMESTAMP(3), INTERVAL 1 DAY),
  DATE_ADD(UTC_TIMESTAMP(3), INTERVAL 30 DAY),
  1
),
(
  '00000000-0000-4000-8000-00000000bf02',
  'ブラックフライデー 特別10%OFFクーポン',
  'discount',
  '1,000円以上の商品購入時に自動で10%割引が適用される期間限定キャンペーンです。',
  0.1000,
  NULL,
  JSON_OBJECT('minItemPrice', 1000),
  DATE_SUB(UTC_TIMESTAMP(3), INTERVAL 1 DAY),
  DATE_ADD(UTC_TIMESTAMP(3), INTERVAL 30 DAY),
  1
)
ON DUPLICATE KEY UPDATE
  title = VALUES(title),
  event_type = VALUES(event_type),
  description = VALUES(description),
  discount_rate = VALUES(discount_rate),
  bonus_points = VALUES(bonus_points),
  conditions = VALUES(conditions),
  starts_at = VALUES(starts_at),
  ends_at = VALUES(ends_at),
  is_active = VALUES(is_active);