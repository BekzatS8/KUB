-- Даты выдачи и окончания удостоверения личности клиента (замечание 04.12.2026):
-- поля были в форме, но в базе для них не было места.
ALTER TABLE client_individual_profiles
    ADD COLUMN IF NOT EXISTS id_issue_date DATE,
    ADD COLUMN IF NOT EXISTS id_expire_date DATE;
