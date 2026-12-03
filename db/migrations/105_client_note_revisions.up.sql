-- История правок примечаний клиента (замечание 03.12.2026): при правке
-- прежний текст не теряется, а показывается зачёркнутым.
CREATE TABLE IF NOT EXISTS client_note_revisions (
    id         SERIAL PRIMARY KEY,
    note_id    INT NOT NULL REFERENCES client_note_items(id) ON DELETE CASCADE,
    text       TEXT NOT NULL,
    written_by INT REFERENCES users(id) ON DELETE SET NULL,
    written_at TIMESTAMPTZ NOT NULL,
    edited_by  INT REFERENCES users(id) ON DELETE SET NULL,
    edited_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_client_note_revisions_note ON client_note_revisions (note_id, id);
