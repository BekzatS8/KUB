-- Лента примечаний в карточке клиента (замечание 02.12.2026): несколько
-- записей, у каждой автор и время правки. Единственное примечание из
-- clients.notes (миграция 102) становится первой записью ленты.
CREATE TABLE IF NOT EXISTS client_note_items (
    id         SERIAL PRIMARY KEY,
    client_id  INT NOT NULL REFERENCES clients(id) ON DELETE CASCADE,
    text       TEXT NOT NULL,
    author_id  INT REFERENCES users(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_by INT REFERENCES users(id) ON DELETE SET NULL
);

CREATE INDEX IF NOT EXISTS idx_client_note_items_client ON client_note_items (client_id, id);

INSERT INTO client_note_items (client_id, text, author_id, created_at, updated_at, updated_by)
SELECT c.id, c.notes, c.notes_updated_by,
       COALESCE(c.notes_updated_at, NOW()), COALESCE(c.notes_updated_at, NOW()), c.notes_updated_by
FROM clients c
WHERE BTRIM(c.notes) <> ''
  AND NOT EXISTS (SELECT 1 FROM client_note_items i WHERE i.client_id = c.id);

-- Перенесено — повторный прогон миграции ничего не дублирует.
UPDATE clients SET notes = '' WHERE BTRIM(notes) <> '';
