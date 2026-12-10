-- Откат возможен, только если у каждого сотрудника не больше одного ящика.
DROP INDEX IF EXISTS uq_mail_accounts_user_email;
DROP INDEX IF EXISTS idx_mail_accounts_user;
ALTER TABLE mail_accounts ADD CONSTRAINT mail_accounts_user_id_key UNIQUE (user_id);
