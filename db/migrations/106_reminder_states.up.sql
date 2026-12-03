-- Всплывающие напоминания о встречах и задачах (замечание 03.12.2026):
-- что сотрудник сделал с напоминанием — «напомнить позже» или «ОК».
-- Ключ включает время срабатывания: перенесли встречу / сменили срок задачи —
-- напоминание о новом времени придёт заново.
CREATE TABLE IF NOT EXISTS reminder_states (
    user_id       INT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    kind          TEXT NOT NULL,
    item_id       BIGINT NOT NULL,
    trigger_at    TIMESTAMPTZ NOT NULL,
    snoozed_until TIMESTAMPTZ,
    dismissed_at  TIMESTAMPTZ,
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (user_id, kind, item_id, trigger_at)
);
