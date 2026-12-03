-- File: migrations/001_init.sql

SET NAMES utf8mb4;
SET TIME_ZONE = '+00:00';

-- ==========================================
-- A. ユーザー・認証・金銭・AI設定
-- ==========================================

CREATE TABLE IF NOT EXISTS users (
    id CHAR(36) NOT NULL,
    display_name VARCHAR(100) NOT NULL,
    avatar_url TEXT NULL,
    bio TEXT NULL,
    invite_code VARCHAR(32) NOT NULL,
    rating_avg DECIMAL(3,2) NOT NULL DEFAULT 0.00,
    rating_count INT UNSIGNED NOT NULL DEFAULT 0,
    created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    PRIMARY KEY (id),
    UNIQUE KEY uq_users_invite_code (invite_code)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS user_auths (
    user_id CHAR(36) NOT NULL,
    email VARCHAR(255) NOT NULL,
    password_hash TEXT NOT NULL,
    role VARCHAR(20) NOT NULL DEFAULT 'user',
    last_login_at DATETIME(3) NULL,
    created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    PRIMARY KEY (user_id),
    UNIQUE KEY uq_user_auths_email (email),
    CONSTRAINT fk_user_auths_user FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS user_private_profiles (
    user_id CHAR(36) NOT NULL,
    postal_code VARCHAR(16) NULL,
    address TEXT NULL,
    notification_settings JSON NULL,
    payment_method_info JSON NULL,
    updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    PRIMARY KEY (user_id),
    CONSTRAINT fk_user_private_profiles_user FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS user_wallets (
    user_id CHAR(36) NOT NULL,
    balance INT NOT NULL DEFAULT 0,
    points INT NOT NULL DEFAULT 0,
    updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    PRIMARY KEY (user_id),
    CONSTRAINT fk_user_wallets_user FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS user_ai_settings (
    user_id CHAR(36) NOT NULL,
    custom_instructions TEXT NULL,
    default_compare_object VARCHAR(50) NOT NULL DEFAULT 'a4_paper',
    allow_auto_wishlist TINYINT(1) NOT NULL DEFAULT 1,
    allow_auto_negotiation TINYINT(1) NOT NULL DEFAULT 0,
    allow_auto_purchase TINYINT(1) NOT NULL DEFAULT 0,
    max_auto_purchase_price INT NOT NULL DEFAULT 0,
    updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    PRIMARY KEY (user_id),
    CONSTRAINT fk_user_ai_settings_user FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- ==========================================
-- B. カテゴリ・商品・画像・RAG検索・イベント
-- ==========================================

CREATE TABLE IF NOT EXISTS categories (
    id INT UNSIGNED NOT NULL AUTO_INCREMENT,
    parent_id INT UNSIGNED NULL,
    name VARCHAR(100) NOT NULL,
    slug VARCHAR(100) NOT NULL,
    display_order INT NOT NULL DEFAULT 0,
    PRIMARY KEY (id),
    UNIQUE KEY uq_categories_slug (slug),
    KEY idx_categories_parent (parent_id),
    CONSTRAINT fk_categories_parent FOREIGN KEY (parent_id) REFERENCES categories (id) ON DELETE SET NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS items (
    id CHAR(36) NOT NULL,
    seller_id CHAR(36) NOT NULL,
    category_id INT UNSIGNED NOT NULL,
    title VARCHAR(200) NOT NULL,
    description TEXT NOT NULL,
    item_condition VARCHAR(30) NOT NULL,
    base_price INT NOT NULL,
    cost_price INT NULL,
    sale_price INT NULL,
    sale_starts_at DATETIME(3) NULL,
    sale_ends_at DATETIME(3) NULL,
    visibility VARCHAR(20) NOT NULL DEFAULT 'public',
    sale_status VARCHAR(20) NOT NULL DEFAULT 'on_sale',
    width_mm DECIMAL(8,1) NULL,
    depth_mm DECIMAL(8,1) NULL,
    height_mm DECIMAL(8,1) NULL,
    weight_g INT NULL,
    size_label VARCHAR(50) NULL,
    size_source VARCHAR(20) NOT NULL DEFAULT 'user',
    like_count INT UNSIGNED NOT NULL DEFAULT 0,
    created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    PRIMARY KEY (id),
    KEY idx_items_seller (seller_id),
    KEY idx_items_filter (visibility, sale_status, category_id, base_price),
    KEY idx_items_created (created_at),
    CONSTRAINT fk_items_seller FOREIGN KEY (seller_id) REFERENCES users (id),
    CONSTRAINT fk_items_category FOREIGN KEY (category_id) REFERENCES categories (id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS item_images (
    id CHAR(36) NOT NULL,
    item_id CHAR(36) NOT NULL,
    image_url TEXT NOT NULL,
    display_order INT NOT NULL DEFAULT 0,
    width_px INT NULL,
    height_px INT NULL,
    object_bbox JSON NULL,
    created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    PRIMARY KEY (id),
    KEY idx_item_images_item_order (item_id, display_order),
    CONSTRAINT fk_item_images_item FOREIGN KEY (item_id) REFERENCES items (id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS item_search_documents (
    item_id CHAR(36) NOT NULL,
    search_text TEXT NOT NULL,
    embedding JSON NULL,
    embedding_model VARCHAR(100) NULL,
    updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    PRIMARY KEY (item_id),
    CONSTRAINT fk_item_search_documents_item FOREIGN KEY (item_id) REFERENCES items (id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS events (
    id CHAR(36) NOT NULL,
    title VARCHAR(150) NOT NULL,
    event_type VARCHAR(30) NOT NULL,
    description TEXT NULL,
    discount_rate DECIMAL(5,4) NULL,
    bonus_points INT NULL,
    conditions JSON NULL,
    starts_at DATETIME(3) NOT NULL,
    ends_at DATETIME(3) NOT NULL,
    is_active TINYINT(1) NOT NULL DEFAULT 1,
    created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    PRIMARY KEY (id),
    KEY idx_events_active_period (is_active, starts_at, ends_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- ==========================================
-- C. 交渉・取引・評価・公開コメント
-- ==========================================

CREATE TABLE IF NOT EXISTS negotiation_threads (
    id CHAR(36) NOT NULL,
    item_id CHAR(36) NOT NULL,
    buyer_id CHAR(36) NOT NULL,
    seller_id CHAR(36) NOT NULL,
    agreed_price INT NULL,
    status VARCHAR(20) NOT NULL DEFAULT 'open',
    created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    PRIMARY KEY (id),
    UNIQUE KEY uq_negotiation_item_buyer (item_id, buyer_id),
    KEY idx_negotiation_seller (seller_id),
    KEY idx_negotiation_buyer (buyer_id),
    CONSTRAINT fk_neg_threads_item FOREIGN KEY (item_id) REFERENCES items (id),
    CONSTRAINT fk_neg_threads_buyer FOREIGN KEY (buyer_id) REFERENCES users (id),
    CONSTRAINT fk_neg_threads_seller FOREIGN KEY (seller_id) REFERENCES users (id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS negotiation_messages (
    id CHAR(36) NOT NULL,
    thread_id CHAR(36) NOT NULL,
    sender_id CHAR(36) NOT NULL,
    sender_type VARCHAR(20) NOT NULL DEFAULT 'user',
    body TEXT NOT NULL,
    proposed_price INT NULL,
    offer_status VARCHAR(20) NULL,
    created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    PRIMARY KEY (id),
    KEY idx_neg_messages_thread_created (thread_id, created_at),
    CONSTRAINT fk_neg_messages_thread FOREIGN KEY (thread_id) REFERENCES negotiation_threads (id) ON DELETE CASCADE,
    CONSTRAINT fk_neg_messages_sender FOREIGN KEY (sender_id) REFERENCES users (id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS orders (
    id CHAR(36) NOT NULL,
    item_id CHAR(36) NOT NULL,
    buyer_id CHAR(36) NOT NULL,
    seller_id CHAR(36) NOT NULL,
    negotiation_thread_id CHAR(36) NULL,
    applied_event_id CHAR(36) NULL,
    payment_method VARCHAR(30) NOT NULL,
    item_price INT NOT NULL,
    discount_amount INT NOT NULL DEFAULT 0,
    points_used INT NOT NULL DEFAULT 0,
    total_paid_amount INT NOT NULL,
    platform_fee_rate DECIMAL(5,4) NOT NULL,
    platform_fee_amount INT NOT NULL,
    seller_payout_amount INT NOT NULL,
    shipping_status VARCHAR(30) NOT NULL DEFAULT 'pending_shipment',
    shipping_address_snapshot JSON NOT NULL,
    purchased_by VARCHAR(20) NOT NULL DEFAULT 'user',
    shipped_at DATETIME(3) NULL,
    completed_at DATETIME(3) NULL,
    created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    PRIMARY KEY (id),
    KEY idx_orders_item (item_id),
    KEY idx_orders_buyer_created (buyer_id, created_at),
    KEY idx_orders_seller_created (seller_id, created_at),
    CONSTRAINT fk_orders_item FOREIGN KEY (item_id) REFERENCES items (id),
    CONSTRAINT fk_orders_buyer FOREIGN KEY (buyer_id) REFERENCES users (id),
    CONSTRAINT fk_orders_seller FOREIGN KEY (seller_id) REFERENCES users (id),
    CONSTRAINT fk_orders_neg_thread FOREIGN KEY (negotiation_thread_id) REFERENCES negotiation_threads (id) ON DELETE SET NULL,
    CONSTRAINT fk_orders_event FOREIGN KEY (applied_event_id) REFERENCES events (id) ON DELETE SET NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS reviews (
    id CHAR(36) NOT NULL,
    order_id CHAR(36) NOT NULL,
    reviewer_id CHAR(36) NOT NULL,
    reviewee_id CHAR(36) NOT NULL,
    rating TINYINT UNSIGNED NOT NULL,
    comment TEXT NULL,
    created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    PRIMARY KEY (id),
    UNIQUE KEY uq_reviews_order_reviewer (order_id, reviewer_id),
    KEY idx_reviews_reviewee (reviewee_id),
    CONSTRAINT fk_reviews_order FOREIGN KEY (order_id) REFERENCES orders (id),
    CONSTRAINT fk_reviews_reviewer FOREIGN KEY (reviewer_id) REFERENCES users (id),
    CONSTRAINT fk_reviews_reviewee FOREIGN KEY (reviewee_id) REFERENCES users (id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS item_comments (
    id CHAR(36) NOT NULL,
    item_id CHAR(36) NOT NULL,
    user_id CHAR(36) NOT NULL,
    body TEXT NOT NULL,
    is_deleted TINYINT(1) NOT NULL DEFAULT 0,
    created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    PRIMARY KEY (id),
    KEY idx_item_comments_item_created (item_id, created_at),
    CONSTRAINT fk_item_comments_item FOREIGN KEY (item_id) REFERENCES items (id) ON DELETE CASCADE,
    CONSTRAINT fk_item_comments_user FOREIGN KEY (user_id) REFERENCES users (id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- ==========================================
-- D. AI単一窓口・エージェント・アクティビティ
-- ==========================================

CREATE TABLE IF NOT EXISTS ai_sessions (
    id CHAR(36) NOT NULL,
    user_id CHAR(36) NOT NULL,
    title VARCHAR(200) NULL,
    created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    PRIMARY KEY (id),
    KEY idx_ai_sessions_user_updated (user_id, updated_at),
    CONSTRAINT fk_ai_sessions_user FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS ai_messages (
    id CHAR(36) NOT NULL,
    session_id CHAR(36) NOT NULL,
    role VARCHAR(20) NOT NULL,
    content TEXT NOT NULL,
    attached_image_urls JSON NULL,
    tool_calls JSON NULL,
    ui_action JSON NULL,
    created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    PRIMARY KEY (id),
    KEY idx_ai_messages_session_created (session_id, created_at),
    CONSTRAINT fk_ai_messages_session FOREIGN KEY (session_id) REFERENCES ai_sessions (id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS agent_tasks (
    id CHAR(36) NOT NULL,
    user_id CHAR(36) NOT NULL,
    name VARCHAR(150) NOT NULL,
    search_query TEXT NOT NULL,
    filter_conditions JSON NULL,
    action_mode VARCHAR(30) NOT NULL,
    target_negotiation_price INT NULL,
    interval_minutes INT NOT NULL DEFAULT 60,
    is_active TINYINT(1) NOT NULL DEFAULT 1,
    last_run_at DATETIME(3) NULL,
    next_run_at DATETIME(3) NULL,
    created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    PRIMARY KEY (id),
    KEY idx_agent_tasks_user (user_id),
    KEY idx_agent_tasks_schedule (is_active, next_run_at),
    CONSTRAINT fk_agent_tasks_user FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS agent_execution_logs (
    id CHAR(36) NOT NULL,
    agent_task_id CHAR(36) NOT NULL,
    status VARCHAR(20) NOT NULL,
    matched_item_ids JSON NULL,
    actions_taken JSON NULL,
    summary TEXT NULL,
    executed_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    PRIMARY KEY (id),
    KEY idx_agent_logs_task_executed (agent_task_id, executed_at),
    CONSTRAINT fk_agent_logs_task FOREIGN KEY (agent_task_id) REFERENCES agent_tasks (id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS likes (
    user_id CHAR(36) NOT NULL,
    item_id CHAR(36) NOT NULL,
    created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    PRIMARY KEY (user_id, item_id),
    KEY idx_likes_item (item_id),
    CONSTRAINT fk_likes_user FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE CASCADE,
    CONSTRAINT fk_likes_item FOREIGN KEY (item_id) REFERENCES items (id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS wishlists (
    id CHAR(36) NOT NULL,
    user_id CHAR(36) NOT NULL,
    item_id CHAR(36) NOT NULL,
    added_by VARCHAR(20) NOT NULL DEFAULT 'user',
    agent_task_id CHAR(36) NULL,
    note TEXT NULL,
    created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    PRIMARY KEY (id),
    UNIQUE KEY uq_wishlists_user_item (user_id, item_id),
    KEY idx_wishlists_item (item_id),
    CONSTRAINT fk_wishlists_user FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE CASCADE,
    CONSTRAINT fk_wishlists_item FOREIGN KEY (item_id) REFERENCES items (id) ON DELETE CASCADE,
    CONSTRAINT fk_wishlists_agent_task FOREIGN KEY (agent_task_id) REFERENCES agent_tasks (id) ON DELETE SET NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS notifications (
    id CHAR(36) NOT NULL,
    user_id CHAR(36) NOT NULL,
    notification_type VARCHAR(40) NOT NULL,
    title VARCHAR(200) NOT NULL,
    body TEXT NOT NULL,
    link_url TEXT NULL,
    is_read TINYINT(1) NOT NULL DEFAULT 0,
    created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    PRIMARY KEY (id),
    KEY idx_notifications_user_read_created (user_id, is_read, created_at),
    CONSTRAINT fk_notifications_user FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- ==========================================
-- E. 招待・ウォレット履歴・運営連絡
-- ==========================================

CREATE TABLE IF NOT EXISTS invitations (
    id CHAR(36) NOT NULL,
    inviter_id CHAR(36) NOT NULL,
    invitee_id CHAR(36) NOT NULL,
    event_id CHAR(36) NULL,
    reward_granted TINYINT(1) NOT NULL DEFAULT 0,
    created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    PRIMARY KEY (id),
    UNIQUE KEY uq_invitations_invitee (invitee_id),
    KEY idx_invitations_inviter (inviter_id),
    CONSTRAINT fk_invitations_inviter FOREIGN KEY (inviter_id) REFERENCES users (id),
    CONSTRAINT fk_invitations_invitee FOREIGN KEY (invitee_id) REFERENCES users (id),
    CONSTRAINT fk_invitations_event FOREIGN KEY (event_id) REFERENCES events (id) ON DELETE SET NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS wallet_transactions (
    id CHAR(36) NOT NULL,
    user_id CHAR(36) NOT NULL,
    currency_type VARCHAR(20) NOT NULL,
    amount_delta INT NOT NULL,
    reason VARCHAR(40) NOT NULL,
    order_id CHAR(36) NULL,
    event_id CHAR(36) NULL,
    created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    PRIMARY KEY (id),
    KEY idx_wallet_tx_user_created (user_id, created_at),
    CONSTRAINT fk_wallet_tx_user FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE CASCADE,
    CONSTRAINT fk_wallet_tx_order FOREIGN KEY (order_id) REFERENCES orders (id) ON DELETE SET NULL,
    CONSTRAINT fk_wallet_tx_event FOREIGN KEY (event_id) REFERENCES events (id) ON DELETE SET NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS support_tickets (
    id CHAR(36) NOT NULL,
    user_id CHAR(36) NOT NULL,
    subject VARCHAR(200) NOT NULL,
    status VARCHAR(20) NOT NULL DEFAULT 'open',
    related_item_id CHAR(36) NULL,
    related_order_id CHAR(36) NULL,
    created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    PRIMARY KEY (id),
    KEY idx_support_tickets_user (user_id),
    CONSTRAINT fk_support_tickets_user FOREIGN KEY (user_id) REFERENCES users (id),
    CONSTRAINT fk_support_tickets_item FOREIGN KEY (related_item_id) REFERENCES items (id) ON DELETE SET NULL,
    CONSTRAINT fk_support_tickets_order FOREIGN KEY (related_order_id) REFERENCES orders (id) ON DELETE SET NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS support_messages (
    id CHAR(36) NOT NULL,
    ticket_id CHAR(36) NOT NULL,
    sender_id CHAR(36) NULL,
    sender_role VARCHAR(20) NOT NULL,
    body TEXT NOT NULL,
    created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    PRIMARY KEY (id),
    KEY idx_support_messages_ticket_created (ticket_id, created_at),
    CONSTRAINT fk_support_messages_ticket FOREIGN KEY (ticket_id) REFERENCES support_tickets (id) ON DELETE CASCADE,
    CONSTRAINT fk_support_messages_sender FOREIGN KEY (sender_id) REFERENCES users (id) ON DELETE SET NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;