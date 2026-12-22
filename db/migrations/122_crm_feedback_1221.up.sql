-- Замечания CRM 21.12.2026.
-- Почта: «Важное» (ключевое слово $Important) — отдельно от «Избранного» (\Flagged).
ALTER TABLE mail_messages ADD COLUMN IF NOT EXISTS important BOOLEAN NOT NULL DEFAULT FALSE;
CREATE INDEX IF NOT EXISTS idx_mail_messages_account_flagged ON mail_messages (account_id) WHERE flagged;
CREATE INDEX IF NOT EXISTS idx_mail_messages_account_important ON mail_messages (account_id) WHERE important;

-- Лента: админ убирает записи из ленты (сами заявки и журнал остаются в базе).
CREATE TABLE IF NOT EXISTS feed_hidden_items (
    source     TEXT NOT NULL,
    item_id    BIGINT NOT NULL,
    hidden_by  INT REFERENCES users(id) ON DELETE SET NULL,
    hidden_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (source, item_id)
);

-- Обращения с сайта (22.12.2026): удалённые в админке сайта заявки и вопросы
-- CRM не получает — руководство и админ убирают их из раздела сами. Лид и
-- переписка остаются; повтор заявки с сайта по-прежнему узнаётся по ключу.
ALTER TABLE site_lead_requests ADD COLUMN IF NOT EXISTS hidden_at TIMESTAMPTZ;
ALTER TABLE site_lead_requests ADD COLUMN IF NOT EXISTS hidden_by INT REFERENCES users(id) ON DELETE SET NULL;
ALTER TABLE site_tickets ADD COLUMN IF NOT EXISTS hidden_at TIMESTAMPTZ;
ALTER TABLE site_tickets ADD COLUMN IF NOT EXISTS hidden_by INT REFERENCES users(id) ON DELETE SET NULL;
