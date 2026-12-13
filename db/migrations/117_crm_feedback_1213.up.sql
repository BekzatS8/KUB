-- 117_crm_feedback_1213.up.sql
-- Замечания по CRM от 13.12.2026 («что исправить, переделать, убрать, добавить»).
-- Миграции прогоняются при каждом деплое — всё идемпотентно.

-- 1) «Визовый отдел» → «Отдел сопровождения клиентов (ОСК)» везде.
--    034 при каждом деплое возвращает старое имя отдела (ON CONFLICT DO UPDATE),
--    эта миграция идёт позже и ставит новое.
UPDATE departments SET name = 'Отдел сопровождения клиентов ОСК', updated_at = NOW()
WHERE code = 'visa' AND name IS DISTINCT FROM 'Отдел сопровождения клиентов ОСК';
UPDATE roles SET name = 'Отдел сопровождения клиентов (ОСК)'
WHERE code = 'visa' AND name IS DISTINCT FROM 'Отдел сопровождения клиентов (ОСК)';
UPDATE funnels SET name = replace(name, 'Визовый отдел', 'Отдел сопровождения клиентов')
WHERE name LIKE '%Визовый отдел%';

-- 2) Сотрудник: удостоверение личности (нужно в кадровых шаблонах) и
--    загруженные документы, которые сотрудник приносит при трудоустройстве.
ALTER TABLE employees
    ADD COLUMN IF NOT EXISTS id_doc_number    VARCHAR(30),
    ADD COLUMN IF NOT EXISTS id_doc_issued_at DATE,
    ADD COLUMN IF NOT EXISTS id_doc_issued_by TEXT;

CREATE TABLE IF NOT EXISTS employee_files (
    id            BIGSERIAL PRIMARY KEY,
    employee_id   INT NOT NULL REFERENCES employees(id) ON DELETE CASCADE,
    -- passport | id_card | driver_license | diploma | certificate | other
    category      VARCHAR(30) NOT NULL DEFAULT 'other',
    title         TEXT NOT NULL DEFAULT '',
    file_key      TEXT NOT NULL,
    original_name TEXT NOT NULL DEFAULT '',
    mime_type     TEXT NOT NULL DEFAULT '',
    size_bytes    BIGINT NOT NULL DEFAULT 0,
    uploaded_by   INT REFERENCES users(id) ON DELETE SET NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at    TIMESTAMPTZ
);
ALTER TABLE employee_files DROP CONSTRAINT IF EXISTS employee_files_category_chk;
ALTER TABLE employee_files ADD CONSTRAINT employee_files_category_chk CHECK (
    category IN ('passport', 'id_card', 'driver_license', 'diploma', 'certificate', 'other')
);
CREATE INDEX IF NOT EXISTS employee_files_employee_idx ON employee_files(employee_id) WHERE deleted_at IS NULL;

-- 3) Профиль пользователя: соцсети и интересы. Отдельная таблица, чтобы не
--    трогать десяток выборок из users.
CREATE TABLE IF NOT EXISTS user_profile_extras (
    user_id      INT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    -- [{"network": "instagram", "value": "@name"}, ...]
    social_links JSONB NOT NULL DEFAULT '[]'::jsonb,
    interests    TEXT NOT NULL DEFAULT '',
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- 4) Профиль организации: логотип файлом, вид деятельности, руководитель,
--    контактное лицо, дополнительные телефоны/почты/сайты/соцсети.
ALTER TABLE organization
    ADD COLUMN IF NOT EXISTS activity_type        TEXT,
    ADD COLUMN IF NOT EXISTS director_name        TEXT,
    ADD COLUMN IF NOT EXISTS contact_person_name  TEXT,
    ADD COLUMN IF NOT EXISTS contact_person_phone TEXT,
    -- {"phones": [], "emails": [], "websites": [], "socials": [{"network": "", "value": ""}]}
    ADD COLUMN IF NOT EXISTS extra_contacts       JSONB NOT NULL DEFAULT '{}'::jsonb,
    ADD COLUMN IF NOT EXISTS logo_key             TEXT;

-- 5) Шаблоны документов клиентов, загруженные из настроек (без программиста).
--    code — код типа документа (documents.doc_type).
--    * код встроенного шаблона + file_key — встроенный бланк заменён новым файлом;
--    * код встроенного шаблона + is_hidden — шаблон убран из списков (старые
--      документы по нему остаются и открываются);
--    * новый код (is_custom) — шаблон целиком загружен из настроек.
CREATE TABLE IF NOT EXISTS client_doc_templates (
    code          VARCHAR(64) PRIMARY KEY,
    title         TEXT NOT NULL DEFAULT '',
    is_custom     BOOLEAN NOT NULL DEFAULT FALSE,
    is_hidden     BOOLEAN NOT NULL DEFAULT FALSE,
    file_key      TEXT,
    original_name TEXT NOT NULL DEFAULT '',
    uploaded_by   INT REFERENCES users(id) ON DELETE SET NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT client_doc_templates_code_chk CHECK (code ~ '^[a-z0-9_]{2,64}$'),
    CONSTRAINT client_doc_templates_custom_file_chk CHECK (NOT is_custom OR file_key IS NOT NULL)
);
