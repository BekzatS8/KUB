-- Сайт kubvisa.kz, 13.12.2026: короткий список этапов для клиента с кодами,
-- статусы заявок (лидов) с сайта, тип заявки «франшиза».
-- Миграции прогоняются при каждой выкладке — всё здесь идемпотентно.
-- Функции из 110 переопределяются здесь (110 идёт раньше и при каждой
-- выкладке возвращает старые версии, 116 — ставит эти).

-- Справочник того, что видит клиент: этапы визы (case) и статусы заявки (lead).
CREATE TABLE IF NOT EXISTS site_public_codes (
    code     VARCHAR(40) PRIMARY KEY,
    scope    VARCHAR(10) NOT NULL CHECK (scope IN ('case', 'lead')),
    name     TEXT NOT NULL,
    position INT NOT NULL,
    is_final BOOLEAN NOT NULL DEFAULT FALSE
);

INSERT INTO site_public_codes (code, scope, name, position, is_final) VALUES
    ('accepted',          'case', 'Заявка принята',        10, FALSE),
    ('docs_collecting',   'case', 'Сбор документов',       20, FALSE),
    ('docs_review',       'case', 'Проверка документов',   30, FALSE),
    ('consulate_booking', 'case', 'Запись в консульство',  40, FALSE),
    ('docs_submitted',    'case', 'Документы поданы',      50, FALSE),
    ('visa_review',       'case', 'Рассмотрение визы',     60, FALSE),
    ('visa_ready',        'case', 'Виза готова',           70, TRUE),
    ('rejected',          'case', 'Отказ',                 80, TRUE),
    ('paused',            'case', 'Приостановлено',        90, FALSE),
    ('new',               'lead', 'Новая',                 10, FALSE),
    ('contacted',         'lead', 'Менеджер связался',     20, FALSE),
    ('consultation',      'lead', 'Консультация назначена', 30, FALSE),
    ('in_progress',       'lead', 'Оформление начато',     40, TRUE),
    ('closed',            'lead', 'Закрыта',               50, TRUE)
ON CONFLICT (code) DO UPDATE SET scope = EXCLUDED.scope, name = EXCLUDED.name,
    position = EXCLUDED.position, is_final = EXCLUDED.is_final;

-- Этап воронки → код для клиента. Пусто — код подбирается автоматически.
-- Свободный текст (public_title) больше не используется: сайту нужен код.
ALTER TABLE site_stage_titles ADD COLUMN IF NOT EXISTS case_code VARCHAR(40) REFERENCES site_public_codes(code);
ALTER TABLE site_stage_titles ADD COLUMN IF NOT EXISTS lead_code VARCHAR(40) REFERENCES site_public_codes(code);
ALTER TABLE site_stage_titles ALTER COLUMN public_title DROP NOT NULL;

-- Заявки с сайта: последний статус, о котором сайт уже знает, и данные франшизы.
ALTER TABLE site_lead_requests ADD COLUMN IF NOT EXISTS last_status VARCHAR(40);
ALTER TABLE site_lead_requests ADD COLUMN IF NOT EXISTS franchise JSONB;
CREATE INDEX IF NOT EXISTS site_lead_requests_client_idx ON site_lead_requests(client_id);
CREATE INDEX IF NOT EXISTS leads_merged_into_idx ON leads(merged_into_id) WHERE merged_into_id IS NOT NULL;

-- Код этапа визы для клиента. Порядок: отказ по статусу сделки → настройка
-- этапа → этап отказа → по названию этапа → «Заявка принята».
CREATE OR REPLACE FUNCTION site_case_stage_code(p_stage INT, p_status TEXT) RETURNS TEXT AS $$
DECLARE
    st RECORD;
    n  TEXT;
BEGIN
    IF p_status = 'lost' THEN
        RETURN 'rejected';
    END IF;
    SELECT fs.type, COALESCE(fs.is_rejection, FALSE) AS is_rejection, LOWER(COALESCE(fs.name, '')) AS name, t.case_code
      INTO st
      FROM funnel_stages fs
      LEFT JOIN site_stage_titles t ON t.stage_id = fs.id
     WHERE fs.id = p_stage;
    IF NOT FOUND THEN
        RETURN 'accepted';
    END IF;
    IF COALESCE(st.case_code, '') <> '' THEN
        RETURN st.case_code;
    END IF;
    IF st.is_rejection OR st.type = 'lost' THEN
        RETURN 'rejected';
    END IF;
    n := st.name;
    IF n LIKE '%приостанов%' THEN RETURN 'paused'; END IF;
    IF n LIKE '%отказ%' THEN RETURN 'rejected'; END IF;
    IF n LIKE '%рассмотр%' THEN RETURN 'visa_review'; END IF;
    IF n LIKE '%подач%' OR n LIKE '%подан%' THEN RETURN 'docs_submitted'; END IF;
    IF n LIKE '%запис%' OR n LIKE '%консульств%' THEN RETURN 'consulate_booking'; END IF;
    IF n LIKE '%проверка док%' THEN RETURN 'docs_review'; END IF;
    IF n LIKE '%сбор док%' OR n LIKE '%документ%' OR (n LIKE '%приглашени%' AND n NOT LIKE '%в офис%') THEN
        RETURN 'docs_collecting';
    END IF;
    IF st.type = 'won' THEN RETURN 'visa_ready'; END IF;
    RETURN 'accepted';
END;
$$ LANGUAGE plpgsql STABLE;

-- Совместимость: текст этапа для клиента = название кода.
CREATE OR REPLACE FUNCTION site_public_stage(p_stage INT) RETURNS TEXT AS $$
    SELECT c.name FROM site_public_codes c WHERE c.code = site_case_stage_code(p_stage, NULL)
$$ LANGUAGE sql STABLE;

-- Лид после объединений: куда в итоге влит (не глубже 10 шагов).
CREATE OR REPLACE FUNCTION site_lead_resolve(p_lead INT) RETURNS INT AS $$
DECLARE
    v_id   INT := p_lead;
    v_next INT;
    i      INT := 0;
BEGIN
    LOOP
        SELECT merged_into_id INTO v_next FROM leads WHERE id = v_id;
        EXIT WHEN v_next IS NULL OR v_next = v_id OR i >= 10;
        v_id := v_next;
        i := i + 1;
    END LOOP;
    RETURN v_id;
END;
$$ LANGUAGE plpgsql STABLE;

-- Статус заявки для клиента.
CREATE OR REPLACE FUNCTION site_lead_status_code(p_lead INT) RETURNS TEXT AS $$
DECLARE
    l  RECORD;
    st RECORD;
BEGIN
    SELECT id, status, stage_id, owner_id, deleted_at, merged_into_id
      INTO l FROM leads WHERE id = site_lead_resolve(p_lead);
    IF NOT FOUND OR l.deleted_at IS NOT NULL THEN
        RETURN 'closed';
    END IF;
    IF l.status = 'converted'
       OR EXISTS (SELECT 1 FROM deals d WHERE d.lead_id = l.id AND d.deleted_at IS NULL) THEN
        RETURN 'in_progress';
    END IF;
    SELECT fs.type, COALESCE(fs.is_rejection, FALSE) AS is_rejection, LOWER(COALESCE(fs.name, '')) AS name, t.lead_code
      INTO st
      FROM funnel_stages fs
      LEFT JOIN site_stage_titles t ON t.stage_id = fs.id
     WHERE fs.id = l.stage_id;
    IF l.status = 'cancelled' OR COALESCE(st.is_rejection, FALSE) OR st.type = 'lost' THEN
        RETURN 'closed';
    END IF;
    IF COALESCE(st.lead_code, '') <> '' THEN
        RETURN st.lead_code;
    END IF;
    IF st.type = 'won' THEN
        RETURN 'in_progress';
    END IF;
    IF st.name LIKE '%консультац%' OR st.name LIKE '%в офис%' THEN
        RETURN 'consultation';
    END IF;
    IF l.owner_id IS NOT NULL OR l.status IN ('in_progress', 'confirmed') THEN
        RETURN 'contacted';
    END IF;
    RETURN 'new';
END;
$$ LANGUAGE plpgsql STABLE;

-- Заявка с сайта так, как её видит сайт.
CREATE OR REPLACE FUNCTION site_lead_json(p_lead INT) RETURNS JSONB AS $$
    SELECT jsonb_build_object(
        'lead_id', r.lead_id,
        'contact_id', r.client_id,
        'kind', r.kind,
        'created_at', r.created_at,
        'public_status', c.name,
        'status', jsonb_build_object('code', c.code, 'name', c.name, 'is_final', c.is_final),
        'case_id', (SELECT d.id FROM deals d
                     WHERE d.deleted_at IS NULL AND d.lead_id IN (r.lead_id, site_lead_resolve(r.lead_id))
                     ORDER BY d.id DESC LIMIT 1),
        'updated_at', GREATEST(r.created_at, COALESCE(
            (SELECT MAX(e.occurred_at) FROM site_events e
              WHERE e.type = 'lead.status_changed' AND (e.payload->>'lead_id')::int = r.lead_id), r.created_at))
    )
    FROM site_lead_requests r
    JOIN site_public_codes c ON c.code = site_lead_status_code(r.lead_id)
    WHERE r.lead_id = p_lead
    ORDER BY r.id DESC
    LIMIT 1
$$ LANGUAGE sql STABLE;

-- Пересчитать статусы заявок с сайта, связанных с лидом (сам лид и лиды,
-- влитые в него), и отправить сайту событие, если статус изменился.
CREATE OR REPLACE FUNCTION site_refresh_lead_status(p_lead INT) RETURNS VOID AS $$
DECLARE
    r RECORD;
    v TEXT;
BEGIN
    IF p_lead IS NULL THEN
        RETURN;
    END IF;
    FOR r IN
        SELECT slr.id, slr.lead_id, slr.client_id, slr.last_status
          FROM site_lead_requests slr
         WHERE slr.lead_id IS NOT NULL
           AND (slr.lead_id = p_lead
                OR slr.lead_id IN (SELECT l.id FROM leads l WHERE l.merged_into_id = p_lead))
    LOOP
        v := site_lead_status_code(r.lead_id);
        IF v IS DISTINCT FROM r.last_status THEN
            UPDATE site_lead_requests SET last_status = v WHERE id = r.id;
            IF r.client_id IS NOT NULL AND r.last_status IS NOT NULL THEN
                INSERT INTO site_events (type, contact_id, payload)
                VALUES ('lead.status_changed', r.client_id,
                        site_lead_json(r.lead_id) || jsonb_build_object('updated_at', NOW()));
            END IF;
        END IF;
    END LOOP;
END;
$$ LANGUAGE plpgsql;

-- Визовая услуга (сделка) так, как её видит сайт: код этапа и заявка.
CREATE OR REPLACE FUNCTION site_case_json(p_deal INT) RETURNS JSONB AS $$
    SELECT jsonb_build_object(
        'case_id', d.id,
        'lead_id', d.lead_id,
        'country', NULLIF(COALESCE(NULLIF(BTRIM(l.brief_country), ''), NULLIF(BTRIM(cip.country), ''), ''), ''),
        'visa_type', site_visa_type_code(d.lead_id),
        'public_stage', c.name,
        'stage', jsonb_build_object('code', c.code, 'name', c.name, 'is_final', c.is_final),
        'updated_at', GREATEST(d.created_at, COALESCE(
            (SELECT MAX(e.occurred_at) FROM site_events e
              WHERE e.type IN ('case.created','case.stage_changed')
                AND (e.payload->>'case_id')::int = d.id), d.created_at))
    )
    FROM deals d
    LEFT JOIN leads l ON l.id = d.lead_id
    LEFT JOIN client_individual_profiles cip ON cip.client_id = d.client_id
    JOIN site_public_codes c ON c.code = site_case_stage_code(d.stage_id, d.status)
    WHERE d.id = p_deal
$$ LANGUAGE sql STABLE;

-- События по сделкам: новая услуга, смена этапа для клиента; заодно статус
-- заявки, из которой сделка выросла.
CREATE OR REPLACE FUNCTION site_deal_events() RETURNS TRIGGER AS $$
DECLARE
    v_type TEXT;
BEGIN
    IF TG_OP = 'INSERT' OR NEW.lead_id IS DISTINCT FROM OLD.lead_id OR NEW.deleted_at IS DISTINCT FROM OLD.deleted_at THEN
        PERFORM site_refresh_lead_status(NEW.lead_id);
        IF TG_OP = 'UPDATE' AND OLD.lead_id IS DISTINCT FROM NEW.lead_id THEN
            PERFORM site_refresh_lead_status(OLD.lead_id);
        END IF;
    END IF;

    IF NEW.deleted_at IS NOT NULL OR NEW.client_id IS NULL THEN
        RETURN NEW;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM site_contacts sc WHERE sc.client_id = NEW.client_id) THEN
        RETURN NEW;
    END IF;
    IF TG_OP = 'INSERT' THEN
        v_type := 'case.created';
    ELSIF NEW.client_id IS DISTINCT FROM OLD.client_id THEN
        v_type := 'case.created';
    ELSIF site_case_stage_code(NEW.stage_id, NEW.status) IS DISTINCT FROM site_case_stage_code(OLD.stage_id, OLD.status) THEN
        v_type := 'case.stage_changed';
    ELSE
        RETURN NEW;
    END IF;
    INSERT INTO site_events (type, contact_id, payload)
    VALUES (v_type, NEW.client_id, site_case_json(NEW.id) || jsonb_build_object('contact_id', NEW.client_id, 'updated_at', NOW()));
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS site_deal_events_trg ON deals;
CREATE TRIGGER site_deal_events_trg
    AFTER INSERT OR UPDATE OF stage_id, client_id, status, lead_id, deleted_at ON deals
    FOR EACH ROW EXECUTE FUNCTION site_deal_events();

-- События по заявкам: смена этапа, статуса, ответственного, удаление, объединение.
CREATE OR REPLACE FUNCTION site_lead_events() RETURNS TRIGGER AS $$
BEGIN
    PERFORM site_refresh_lead_status(NEW.id);
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS site_lead_events_trg ON leads;
CREATE TRIGGER site_lead_events_trg
    AFTER UPDATE OF stage_id, status, owner_id, deleted_at, merged_into_id ON leads
    FOR EACH ROW EXECUTE FUNCTION site_lead_events();

-- Уже созданные заявки: запомнить текущий статус без событий.
UPDATE site_lead_requests
   SET last_status = site_lead_status_code(lead_id)
 WHERE lead_id IS NOT NULL AND last_status IS NULL;
