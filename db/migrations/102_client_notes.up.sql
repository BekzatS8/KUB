-- 102_client_notes.up.sql
-- Примечание в карточке клиента (замечание визового отдела 30.11.2026):
-- свободный текст, кто и когда правил последним. Отдельно от полей клиента —
-- правка клиента визовым отделом идёт через подтверждение, примечание — нет.
-- Миграции идут при каждом деплое — всё идемпотентно.

ALTER TABLE clients ADD COLUMN IF NOT EXISTS notes TEXT NOT NULL DEFAULT '';
ALTER TABLE clients ADD COLUMN IF NOT EXISTS notes_updated_at TIMESTAMPTZ;
ALTER TABLE clients ADD COLUMN IF NOT EXISTS notes_updated_by INT REFERENCES users(id) ON DELETE SET NULL;
