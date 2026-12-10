-- Несколько почтовых ящиков у одного сотрудника (замечание 10.12.2026):
-- вместо «один ящик на сотрудника» — один ящик на адрес у сотрудника.
ALTER TABLE mail_accounts DROP CONSTRAINT IF EXISTS mail_accounts_user_id_key;
CREATE INDEX IF NOT EXISTS idx_mail_accounts_user ON mail_accounts (user_id);
CREATE UNIQUE INDEX IF NOT EXISTS uq_mail_accounts_user_email ON mail_accounts (user_id, lower(email));
