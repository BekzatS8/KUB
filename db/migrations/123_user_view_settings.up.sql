-- ТЗ «Доработки Ziperion» п.3–4 (23.12.2026): личные настройки просмотра
-- разделов (воронка, вид, область, филиал, источник, сортировка) и ночной режим
-- хранятся у пользователя, а не в браузере.
CREATE TABLE IF NOT EXISTS user_view_settings (
    user_id    INT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    key        VARCHAR(32) NOT NULL,
    value      JSONB NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (user_id, key)
);
