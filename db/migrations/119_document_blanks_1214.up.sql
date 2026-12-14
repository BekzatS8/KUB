-- 119_document_blanks_1214.up.sql
-- Бланки документов 14.12.2026 (архив CRM.zip от отделов продаж, сопровождения
-- и кадров). Сами бланки лежат в assets/templates: клиентские — в docx/,
-- кадровые — в hr/. Миграция раскладывает новые клиентские документы по отделам
-- и добавляет кадровые бланки в список шаблонов отдела кадров.
-- This migration is re-applied on every deploy, so every statement is idempotent.

-- Разовые засевы: отметка, что засев уже был. Без неё повторный прогон вернул
-- бы связи и шаблоны, которые админ намеренно убрал.
CREATE TABLE IF NOT EXISTS kub_seed_marks (
    name       TEXT PRIMARY KEY,
    applied_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Новые клиентские документы — в отделы. Существующие связи не трогаем.
INSERT INTO document_template_departments (doc_type, scope)
SELECT seed.doc_type, seed.scope
FROM (VALUES
    ('contract_paid_25x4',  'sales'),
    ('third_party_payment', 'sales'),
    ('third_party_payment', 'visa'),
    ('receipt_cash_loan',   'visa')
) AS seed(doc_type, scope)
WHERE NOT EXISTS (SELECT 1 FROM kub_seed_marks WHERE name = 'doc_departments_1214')
ON CONFLICT (doc_type, scope) DO NOTHING;

INSERT INTO kub_seed_marks (name) VALUES ('doc_departments_1214') ON CONFLICT (name) DO NOTHING;

-- Кадровые бланки: встроенные шаблоны (файл builtin/hr/… читается из папки
-- приложения). Удалённый из списка шаблон назад не возвращается: проверка идёт
-- по ключу файла среди всех строк, включая удалённые.
INSERT INTO hr_document_templates (name, kind, file_key, original_name)
SELECT seed.name, seed.kind, seed.file_key, seed.original_name
FROM (VALUES
    ('Должностная инструкция администратора офиса', 'job_description', 'builtin/hr/job_office_admin.docx', 'Должностная инструкция администратора офиса.docx'),
    ('Должностная инструкция менеджера отдела продаж МОП', 'job_description', 'builtin/hr/job_sales_manager.docx', 'Должностная инструкция менеджера отдела продаж МОП.docx'),
    ('Должностная инструкция менеджера отдела сопровождения клиентов МОСК', 'job_description', 'builtin/hr/job_client_support_manager.docx', 'Должностная инструкция менеджера отдела сопровождения клиентов МОСК.docx'),
    ('Должностная инструкция оператора колл-центра ОКЦ', 'job_description', 'builtin/hr/job_call_center.docx', 'Должностная инструкция оператора колл-центра ОКЦ.docx'),
    ('Должностная инструкция руководителей структурных подразделений и филиалов РСПФ', 'job_description', 'builtin/hr/job_heads.docx', 'Должностная инструкция руководителей структурных подразделений и филиалов РСПФ.docx'),
    ('Правила трудового распорядка компании', 'other', 'builtin/hr/labor_rules.docx', 'Правила трудового распорядка компании.docx'),
    ('Регламент работы администратора офиса', 'other', 'builtin/hr/reg_office_admin.docx', 'Регламент работы администратора офиса.docx'),
    ('Регламент работы менеджера отдела продаж МОП', 'other', 'builtin/hr/reg_sales_manager.docx', 'Регламент работы менеджера отдела продаж МОП.docx'),
    ('Регламент работы менеджера отдела сопровождения клиентов МОСК', 'other', 'builtin/hr/reg_client_support_manager.docx', 'Регламент работы менеджера отдела сопровождения клиентов МОСК.docx'),
    ('Регламент работы оператора колл-центра ОКЦ', 'other', 'builtin/hr/reg_call_center.docx', 'Регламент работы оператора колл-центра ОКЦ.docx'),
    ('Регламент работы руководителей структурных подразделений и филиалов', 'other', 'builtin/hr/reg_heads.docx', 'Регламент работы руководителей структурных подразделений и филиалов.docx'),
    ('Сборник внутренних положений компании', 'other', 'builtin/hr/book_provisions.docx', 'Сборник внутренних положений компании.docx'),
    ('Сборник внутренних регламентов компании', 'other', 'builtin/hr/book_regulations.docx', 'Сборник внутренних регламентов компании.docx'),
    ('Сборник корпоративных политик компании для руководителей', 'other', 'builtin/hr/book_policies_heads.docx', 'Сборник корпоративных политик компании для руководителей.docx'),
    ('Сборник корпоративных политик компании для рядовых сотрудников', 'other', 'builtin/hr/book_policies_staff.docx', 'Сборник корпоративных политик компании для рядовых сотрудников.docx'),
    ('Согласие сотрудника на фото и видео', 'other', 'builtin/hr/consent_photo_video.docx', 'Согласие сотрудника на фото и видео.docx'),
    ('Заявление о приёме на работу', 'other', 'builtin/hr/hire_application.docx', 'Заявление о приёме на работу.docx'),
    ('Заявление об увольнении', 'other', 'builtin/hr/resignation_application.docx', 'Заявление об увольнении.docx'),
    ('Соглашение о конфиденциальности', 'nda', 'builtin/hr/nda.docx', 'Соглашение о конфиденциальности.docx'),
    ('Соглашение о материальной ответственности', 'liability', 'builtin/hr/liability.docx', 'Соглашение о материальной ответственности.docx'),
    ('Соглашение о неконкуренции', 'non_compete', 'builtin/hr/non_compete.docx', 'Соглашение о неконкуренции.docx'),
    ('Трудовой договор', 'labor_contract', 'builtin/hr/labor_contract.docx', 'Трудовой договор.docx')
) AS seed(name, kind, file_key, original_name)
WHERE NOT EXISTS (SELECT 1 FROM hr_document_templates t WHERE t.file_key = seed.file_key);
