-- 120: анкета клиента с сайта kubvisa.kz (15.12.2026).
-- Сайт присылает лид с contact.profile — полной анкетой визового центра. Лид
-- создаётся сразу, а карточка клиента — только после того, как сотрудник
-- проверит анкету в Ленте (заявка pending_site_client) и одобрит её.

-- Финальный constraint типов событий Ленты (прошлый финальный — 089, теперь NOT VALID).
ALTER TABLE feed_events DROP CONSTRAINT IF EXISTS feed_events_event_type_check;
ALTER TABLE feed_events ADD CONSTRAINT feed_events_event_type_check CHECK (event_type IN (
    'pending_create_lead', 'pending_edit_lead', 'pending_delete_lead',
    'pending_create_deal', 'pending_edit_deal', 'pending_delete_deal',
    'pending_create_client', 'pending_edit_client', 'pending_delete_client',
    'pending_create_document', 'pending_edit_document', 'pending_delete_document',
    'pending_send_document', 'pending_review_document',
    'drive_delete',
    'pending_site_client'
));

-- Анкета при заявке: данные (JSON), статус проверки и заявка в Ленте.
ALTER TABLE site_lead_requests ADD COLUMN IF NOT EXISTS anketa JSONB;
ALTER TABLE site_lead_requests ADD COLUMN IF NOT EXISTS anketa_status VARCHAR(20);
ALTER TABLE site_lead_requests ADD COLUMN IF NOT EXISTS feed_event_id INT;
ALTER TABLE site_lead_requests DROP CONSTRAINT IF EXISTS site_lead_requests_anketa_status_chk;
ALTER TABLE site_lead_requests ADD CONSTRAINT site_lead_requests_anketa_status_chk
    CHECK (anketa_status IS NULL OR anketa_status IN ('pending', 'approved', 'rejected'));
