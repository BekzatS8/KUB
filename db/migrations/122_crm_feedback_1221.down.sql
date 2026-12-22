ALTER TABLE site_tickets DROP COLUMN IF EXISTS hidden_by;
ALTER TABLE site_tickets DROP COLUMN IF EXISTS hidden_at;
ALTER TABLE site_lead_requests DROP COLUMN IF EXISTS hidden_by;
ALTER TABLE site_lead_requests DROP COLUMN IF EXISTS hidden_at;
DROP TABLE IF EXISTS feed_hidden_items;
DROP INDEX IF EXISTS idx_mail_messages_account_important;
DROP INDEX IF EXISTS idx_mail_messages_account_flagged;
ALTER TABLE mail_messages DROP COLUMN IF EXISTS important;
