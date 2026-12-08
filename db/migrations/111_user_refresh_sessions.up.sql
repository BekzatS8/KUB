-- Отдельная сессия входа на каждое устройство (08.12.2026). Раньше у сотрудника
-- был один refresh-токен в users: вход с телефона гасил сессию на компьютере, а
-- две вкладки, одновременно продлевающие сессию, выбивали друг друга на экран
-- входа (менеджеров выкидывало по 10–15 раз в день). Миграции прогоняются при
-- каждой выкладке — всё здесь идемпотентно.
CREATE TABLE IF NOT EXISTS user_refresh_tokens (
    id         BIGSERIAL PRIMARY KEY,
    user_id    INT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    token_hash VARCHAR(80) NOT NULL UNIQUE,
    expires_at TIMESTAMPTZ NOT NULL,
    -- Когда токен обменяли на новый. Ещё 2 минуты после обмена он принимается:
    -- соседняя вкладка могла отправить его в ту же секунду.
    rotated_at TIMESTAMPTZ,
    revoked    BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS user_refresh_tokens_user_idx ON user_refresh_tokens(user_id);
