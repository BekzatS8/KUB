-- 121: в одобренных анкетах с сайта — номер карточки клиента в записи Ленты
-- (ссылка из Ленты ведёт на клиента) и итог вместо пометки «появится после
-- проверки» в описании лида. Повторный прогон ничего не меняет.
UPDATE feed_events fe
SET payload = fe.payload || jsonb_build_object('client_id', r.client_id, 'client_created', r.contact_created)
FROM site_lead_requests r
WHERE r.feed_event_id = fe.id
  AND r.anketa_status = 'approved'
  AND r.client_id IS NOT NULL
  AND NOT (fe.payload ? 'client_id');

UPDATE leads l
SET description = REPLACE(l.description, E'\nКарточка клиента: появится после проверки анкеты в Ленте', '')
FROM site_lead_requests r
WHERE r.lead_id = l.id
  AND r.anketa_status = 'approved'
  AND l.description LIKE '%Карточка клиента: появится после проверки анкеты в Ленте%'
  AND l.description LIKE '%Карточка клиента: №%';

UPDATE feed_events fe
SET payload = fe.payload || '{"anketa_rejected": true}'::jsonb
FROM site_lead_requests r
WHERE r.feed_event_id = fe.id
  AND r.anketa_status = 'rejected'
  AND NOT (fe.payload ? 'anketa_rejected');

UPDATE leads l
SET description = REPLACE(l.description, 'Карточка клиента: появится после проверки анкеты в Ленте',
                          'Карточка клиента: не заведена — анкета отклонена в Ленте')
FROM site_lead_requests r
WHERE r.lead_id = l.id
  AND r.anketa_status = 'rejected'
  AND l.description LIKE '%Карточка клиента: появится после проверки анкеты в Ленте%';
