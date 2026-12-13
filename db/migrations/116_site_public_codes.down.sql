DROP TRIGGER IF EXISTS site_lead_events_trg ON leads;
DROP FUNCTION IF EXISTS site_lead_events();
DROP FUNCTION IF EXISTS site_refresh_lead_status(INT);
DROP FUNCTION IF EXISTS site_lead_json(INT);
DROP FUNCTION IF EXISTS site_lead_status_code(INT);
DROP FUNCTION IF EXISTS site_lead_resolve(INT);
DROP INDEX IF EXISTS leads_merged_into_idx;
DROP INDEX IF EXISTS site_lead_requests_client_idx;
ALTER TABLE site_lead_requests DROP COLUMN IF EXISTS franchise;
ALTER TABLE site_lead_requests DROP COLUMN IF EXISTS last_status;
ALTER TABLE site_stage_titles DROP COLUMN IF EXISTS lead_code;
ALTER TABLE site_stage_titles DROP COLUMN IF EXISTS case_code;
-- site_public_stage, site_case_json и триггер сделок вернёт миграция 110.
DROP FUNCTION IF EXISTS site_case_stage_code(INT, TEXT);
DROP TABLE IF EXISTS site_public_codes;
