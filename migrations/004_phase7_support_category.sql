-- File: migrations/004_phase7_support_category.sql

SET NAMES utf8mb4;
SET TIME_ZONE = '+00:00';

-- support_tickets に問い合わせ種別（category）を冪等に追加する
-- 既存行は DEFAULT 'other' として非破壊で保持される
SET @col_exists := (
  SELECT COUNT(*)
  FROM information_schema.columns
  WHERE table_schema = DATABASE()
    AND table_name = 'support_tickets'
    AND column_name = 'category'
);

SET @ddl := IF(
  @col_exists = 0,
  'ALTER TABLE support_tickets ADD COLUMN category VARCHAR(30) NOT NULL DEFAULT ''other'' AFTER user_id',
  'SELECT 1'
);

PREPARE stmt FROM @ddl;
EXECUTE stmt;
DEALLOCATE PREPARE stmt;

-- ユーザー別新着一覧取得用の複合インデックスを冪等に追加
SET @idx_exists := (
  SELECT COUNT(*)
  FROM information_schema.statistics
  WHERE table_schema = DATABASE()
    AND table_name = 'support_tickets'
    AND index_name = 'idx_support_tickets_user_created'
);

SET @ddl2 := IF(
  @idx_exists = 0,
  'ALTER TABLE support_tickets ADD KEY idx_support_tickets_user_created (user_id, created_at)',
  'SELECT 1'
);

PREPARE stmt2 FROM @ddl2;
EXECUTE stmt2;
DEALLOCATE PREPARE stmt2;