-- Интеграция сайта kubvisa.kz (07.12.2026): заявки и обращения с сайта,
-- этапы оформления визы и события для сайта. Миграции прогоняются при каждой
-- выкладке — всё здесь идемпотентно.

-- Карточки клиентов, о которых знает сайт: создана заявкой с сайта или найдена
-- поиском по подтверждённому телефону. Только по ним сайт видит услуги и
-- обращения и получает события.
CREATE TABLE IF NOT EXISTS site_contacts (
    client_id       INT PRIMARY KEY REFERENCES clients(id) ON DELETE CASCADE,
    created_by_site BOOLEAN NOT NULL DEFAULT FALSE,
    linked_at       TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Заявки с сайта: ключ идемпотентности и сохранённый ответ для повторов.
CREATE TABLE IF NOT EXISTS site_lead_requests (
    id                 BIGSERIAL PRIMARY KEY,
    idempotency_key    VARCHAR(200) NOT NULL UNIQUE,
    request_hash       VARCHAR(64)  NOT NULL,
    lead_id            INT REFERENCES leads(id) ON DELETE SET NULL,
    client_id          INT REFERENCES clients(id) ON DELETE SET NULL,
    kind               VARCHAR(20),
    visa_type          VARCHAR(20),
    contact_created    BOOLEAN NOT NULL DEFAULT FALSE,
    possible_duplicate BOOLEAN NOT NULL DEFAULT FALSE,
    response           JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS site_lead_requests_lead_idx ON site_lead_requests(lead_id);

-- Обращения клиентов из личного кабинета и переписка по ним.
CREATE TABLE IF NOT EXISTS site_tickets (
    id              SERIAL PRIMARY KEY,
    client_id       INT NOT NULL REFERENCES clients(id) ON DELETE CASCADE,
    site_ticket_id  VARCHAR(100) NOT NULL UNIQUE,
    subject         TEXT NOT NULL,
    status          VARCHAR(20) NOT NULL DEFAULT 'new',
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_message_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT site_tickets_status_chk CHECK (status IN ('new','in_progress','answered','closed'))
);
CREATE INDEX IF NOT EXISTS site_tickets_client_idx ON site_tickets(client_id);
CREATE INDEX IF NOT EXISTS site_tickets_status_idx ON site_tickets(status);

CREATE TABLE IF NOT EXISTS site_ticket_messages (
    id              BIGSERIAL PRIMARY KEY,
    ticket_id       INT NOT NULL REFERENCES site_tickets(id) ON DELETE CASCADE,
    author          VARCHAR(10) NOT NULL,
    user_id         INT REFERENCES users(id) ON DELETE SET NULL,
    text            TEXT NOT NULL,
    idempotency_key VARCHAR(200),
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT site_ticket_messages_author_chk CHECK (author IN ('client','staff'))
);
CREATE INDEX IF NOT EXISTS site_ticket_messages_ticket_idx ON site_ticket_messages(ticket_id, id);
CREATE UNIQUE INDEX IF NOT EXISTS site_ticket_messages_idem_uq
    ON site_ticket_messages(ticket_id, idempotency_key) WHERE idempotency_key IS NOT NULL;

-- Тексты этапов для клиента: какой текст сайт показывает вместо названия этапа
-- воронки. Нет строки — показывается название этапа.
CREATE TABLE IF NOT EXISTS site_stage_titles (
    stage_id     INT PRIMARY KEY REFERENCES funnel_stages(id) ON DELETE CASCADE,
    public_title TEXT NOT NULL,
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- События для сайта: отправляются вебхуком и доступны запросом по расписанию.
CREATE TABLE IF NOT EXISTS site_events (
    id              BIGSERIAL PRIMARY KEY,
    type            VARCHAR(40) NOT NULL,
    contact_id      INT,
    payload         JSONB NOT NULL,
    occurred_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    delivered_at    TIMESTAMPTZ,
    attempts        INT NOT NULL DEFAULT 0,
    next_attempt_at TIMESTAMPTZ DEFAULT NOW(),
    last_error      TEXT
);
CREATE INDEX IF NOT EXISTS site_events_pending_idx ON site_events(next_attempt_at) WHERE delivered_at IS NULL;

-- Публичный этап: свой текст из site_stage_titles, иначе название этапа.
CREATE OR REPLACE FUNCTION site_public_stage(p_stage INT) RETURNS TEXT AS $$
    SELECT COALESCE(NULLIF(BTRIM(st.public_title), ''), fs.name)
    FROM funnel_stages fs
    LEFT JOIN site_stage_titles st ON st.stage_id = fs.id
    WHERE fs.id = p_stage
$$ LANGUAGE sql STABLE;

-- Тип визы кодом сайта: из заявки с сайта, иначе по тексту «Краткой информации».
CREATE OR REPLACE FUNCTION site_visa_type_code(p_lead INT) RETURNS TEXT AS $$
    SELECT COALESCE(
        (SELECT r.visa_type FROM site_lead_requests r
          WHERE r.lead_id = p_lead AND COALESCE(r.visa_type, '') <> ''
          ORDER BY r.id DESC LIMIT 1),
        (SELECT CASE
            WHEN COALESCE(BTRIM(l.brief_visa_type), '') = '' THEN NULL
            WHEN LOWER(l.brief_visa_type) LIKE '%тур%' THEN 'tourist'
            WHEN LOWER(l.brief_visa_type) LIKE '%раб%' THEN 'work'
            WHEN LOWER(l.brief_visa_type) LIKE '%уч%' OR LOWER(l.brief_visa_type) LIKE '%студ%' THEN 'study'
            WHEN LOWER(l.brief_visa_type) LIKE '%бизн%' OR LOWER(l.brief_visa_type) LIKE '%делов%' THEN 'business'
            WHEN LOWER(l.brief_visa_type) LIKE '%леч%' OR LOWER(l.brief_visa_type) LIKE '%мед%' THEN 'medical'
            WHEN LOWER(l.brief_visa_type) LIKE '%гост%' THEN 'guest'
            ELSE 'other' END
         FROM leads l WHERE l.id = p_lead)
    )
$$ LANGUAGE sql STABLE;

-- Визовая услуга (сделка) так, как её видит сайт.
CREATE OR REPLACE FUNCTION site_case_json(p_deal INT) RETURNS JSONB AS $$
    SELECT jsonb_build_object(
        'case_id', d.id,
        'country', NULLIF(COALESCE(NULLIF(BTRIM(l.brief_country), ''), NULLIF(BTRIM(cip.country), ''), ''), ''),
        'visa_type', site_visa_type_code(d.lead_id),
        'public_stage', site_public_stage(d.stage_id),
        'updated_at', GREATEST(d.created_at, COALESCE(
            (SELECT MAX(e.occurred_at) FROM site_events e
              WHERE e.type IN ('case.created','case.stage_changed')
                AND (e.payload->>'case_id')::int = d.id), d.created_at))
    )
    FROM deals d
    LEFT JOIN leads l ON l.id = d.lead_id
    LEFT JOIN client_individual_profiles cip ON cip.client_id = d.client_id
    WHERE d.id = p_deal
$$ LANGUAGE sql STABLE;

-- События по сделкам клиентов сайта: новая услуга и смена публичного этапа.
-- Ловятся триггером, чтобы не зависеть от того, каким экраном сотрудник
-- двигает сделку (канбан, карточка, переходы воронки).
CREATE OR REPLACE FUNCTION site_deal_events() RETURNS TRIGGER AS $$
DECLARE
    v_type TEXT;
    v_case JSONB;
BEGIN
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
    ELSIF NEW.stage_id IS DISTINCT FROM OLD.stage_id
          AND site_public_stage(NEW.stage_id) IS DISTINCT FROM site_public_stage(OLD.stage_id) THEN
        v_type := 'case.stage_changed';
    ELSE
        RETURN NEW;
    END IF;
    v_case := site_case_json(NEW.id);
    INSERT INTO site_events (type, contact_id, payload)
    VALUES (v_type, NEW.client_id, v_case || jsonb_build_object('contact_id', NEW.client_id, 'updated_at', NOW()));
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS site_deal_events_trg ON deals;
CREATE TRIGGER site_deal_events_trg
    AFTER INSERT OR UPDATE OF stage_id, client_id ON deals
    FOR EACH ROW EXECUTE FUNCTION site_deal_events();
