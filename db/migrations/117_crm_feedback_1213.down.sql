DROP TABLE IF EXISTS client_doc_templates;
ALTER TABLE organization
    DROP COLUMN IF EXISTS activity_type,
    DROP COLUMN IF EXISTS director_name,
    DROP COLUMN IF EXISTS contact_person_name,
    DROP COLUMN IF EXISTS contact_person_phone,
    DROP COLUMN IF EXISTS extra_contacts,
    DROP COLUMN IF EXISTS logo_key;
DROP TABLE IF EXISTS user_profile_extras;
DROP TABLE IF EXISTS employee_files;
ALTER TABLE employees
    DROP COLUMN IF EXISTS id_doc_number,
    DROP COLUMN IF EXISTS id_doc_issued_at,
    DROP COLUMN IF EXISTS id_doc_issued_by;
UPDATE funnels SET name = replace(name, 'Отдел сопровождения клиентов', 'Визовый отдел')
WHERE name LIKE '%Отдел сопровождения клиентов%';
UPDATE departments SET name = 'Визовый отдел ВО' WHERE code = 'visa';
UPDATE roles SET name = 'Отдел сопровождения' WHERE code = 'visa';
