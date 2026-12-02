-- Внутренний чат как полноценный мессенджер (замечание 02.12.2026):
-- ответы, пересылка, отметки (@), реакции, «удалить у себя», аватар группы.
-- Миграция идемпотентна: выкладка прогоняет её повторно.

ALTER TABLE messages
    ADD COLUMN IF NOT EXISTS reply_to_id INT REFERENCES messages(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS forwarded_from_user_id INT REFERENCES users(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS mention_ids INT[] NOT NULL DEFAULT '{}';

CREATE INDEX IF NOT EXISTS messages_chat_id_desc_idx ON messages(chat_id, id DESC);

-- Одна реакция на сообщение от сотрудника (как в Telegram без премиума).
CREATE TABLE IF NOT EXISTS message_reactions (
    message_id INT NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
    user_id INT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    emoji TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (message_id, user_id)
);

-- «Удалить у себя»: сообщение остаётся у остальных участников.
CREATE TABLE IF NOT EXISTS message_hidden (
    user_id INT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    message_id INT NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
    hidden_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (user_id, message_id)
);

-- Аватар группы: ключ файла в хранилище.
ALTER TABLE chats
    ADD COLUMN IF NOT EXISTS avatar_key TEXT,
    ADD COLUMN IF NOT EXISTS avatar_updated_at TIMESTAMPTZ;
