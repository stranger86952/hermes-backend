-- File: migrations/002_seed_categories.sql

SET NAMES utf8mb4;

-- 親カテゴリ
INSERT IGNORE INTO categories (id, parent_id, name, slug, display_order) VALUES
  (1, NULL, '本・音楽・ゲーム', 'books-media', 10),
  (2, NULL, 'スマホ・PC・ガジェット', 'electronics', 20),
  (3, NULL, 'ファッション', 'fashion', 30),
  (4, NULL, 'インテリア・日用品', 'home-living', 40),
  (5, NULL, '家電・カメラ', 'appliances-camera', 50),
  (6, NULL, 'ホビー・グッズ', 'hobby', 60),
  (7, NULL, 'スポーツ・アウトドア', 'sports-outdoor', 70),
  (8, NULL, 'その他', 'other', 80);

-- 子カテゴリ（サイズ比較・検索デモで使いやすい主要分類）
INSERT IGNORE INTO categories (id, parent_id, name, slug, display_order) VALUES
  (101, 1, '学習参考書・問題集', 'study-books', 11),
  (102, 1, '技術書・専門書', 'tech-books', 12),
  (103, 1, 'コミック・小説', 'comics-novels', 13),
  (201, 2, 'PC周辺機器・キーボード', 'pc-peripherals', 21),
  (202, 2, 'スマートフォン・タブレット', 'smartphones-tablets', 22),
  (203, 2, 'オーディオ・イヤホン', 'audio', 23),
  (301, 3, 'トップス・アウター', 'tops-outer', 31),
  (302, 3, 'バッグ・リュック', 'bags', 32),
  (303, 3, '靴・スニーカー', 'shoes', 33),
  (401, 4, '食器・マグカップ', 'tableware', 41),
  (402, 4, '収納・デスク小物', 'desk-storage', 42),
  (501, 5, 'カメラ・レンズ', 'cameras', 51);