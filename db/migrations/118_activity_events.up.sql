-- Журнал событий для Ленты (замечания 11.12.2026): что произошло в CRM —
-- подписанные/проверенные документы, новые и удалённые клиенты, сделки,
-- сотрудники, пользователи (создан, удалён, заблокирован, сменили роль,
-- отдел, филиал). Пишется триггерами, чтобы ловить любое изменение
-- (форма, конвертация лида, одобрение заявки, сайт). Кто сделал — берётся
-- из полей записи, а если их нет, проставляется приложением после запроса.
-- Миграции применяются при каждой выкладке, поэтому всё идемпотентно.

CREATE TABLE IF NOT EXISTS activity_events (
    id          BIGSERIAL PRIMARY KEY,
    kind        VARCHAR(64)  NOT NULL,
    entity_type VARCHAR(32)  NOT NULL,
    entity_id   BIGINT,
    title       TEXT         NOT NULL DEFAULT '',
    details     JSONB        NOT NULL DEFAULT '{}'::jsonb,
    actor_id    INT,
    created_at  TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_activity_events_created ON activity_events (created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_activity_events_entity ON activity_events (entity_type, created_at DESC);

CREATE OR REPLACE FUNCTION kub_activity_add(p_kind TEXT, p_entity TEXT, p_id BIGINT, p_title TEXT, p_details JSONB, p_actor INT)
RETURNS VOID LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO activity_events (kind, entity_type, entity_id, title, details, actor_id)
    VALUES (p_kind, p_entity, p_id, COALESCE(NULLIF(TRIM(p_title), ''), '—'), COALESCE(p_details, '{}'::jsonb), NULLIF(p_actor, 0));
EXCEPTION WHEN OTHERS THEN
    -- Журнал не должен ломать основное действие.
    RAISE WARNING 'activity_events: %', SQLERRM;
END $$;

CREATE OR REPLACE FUNCTION kub_client_title(p_id BIGINT) RETURNS TEXT LANGUAGE sql STABLE AS $$
    SELECT COALESCE(NULLIF(TRIM(c.display_name), ''),
                    NULLIF(TRIM(CONCAT_WS(' ', c.last_name, c.first_name, c.middle_name)), ''),
                    NULLIF(TRIM(c.name), ''), 'Клиент #' || c.id)
    FROM clients c WHERE c.id = p_id
$$;

-- ── Клиенты ────────────────────────────────────────────────────────────────
CREATE OR REPLACE FUNCTION kub_activity_clients() RETURNS TRIGGER LANGUAGE plpgsql AS $$
DECLARE
    v_title TEXT;
    v_branch TEXT;
BEGIN
    v_title := COALESCE(NULLIF(TRIM(NEW.display_name), ''),
                        NULLIF(TRIM(CONCAT_WS(' ', NEW.last_name, NEW.first_name, NEW.middle_name)), ''),
                        NULLIF(TRIM(NEW.name), ''), 'Клиент #' || NEW.id);
    SELECT name INTO v_branch FROM branches WHERE id = NEW.branch_id;
    IF TG_OP = 'INSERT' THEN
        PERFORM kub_activity_add('client_created', 'client', NEW.id, v_title,
            jsonb_build_object('branch', v_branch, 'phone', NEW.primary_phone), NULL);
    ELSIF OLD.deleted_at IS NULL AND NEW.deleted_at IS NOT NULL THEN
        PERFORM kub_activity_add('client_deleted', 'client', NEW.id, v_title,
            jsonb_build_object('branch', v_branch), NEW.deleted_by);
    ELSIF OLD.deleted_at IS NOT NULL AND NEW.deleted_at IS NULL THEN
        PERFORM kub_activity_add('client_restored', 'client', NEW.id, v_title,
            jsonb_build_object('branch', v_branch), NULL);
    END IF;
    RETURN NULL;
END $$;
DROP TRIGGER IF EXISTS trg_activity_clients ON clients;
CREATE TRIGGER trg_activity_clients AFTER INSERT OR UPDATE OF deleted_at ON clients
    FOR EACH ROW EXECUTE FUNCTION kub_activity_clients();

-- ── Сделки ─────────────────────────────────────────────────────────────────
CREATE OR REPLACE FUNCTION kub_activity_deals() RETURNS TRIGGER LANGUAGE plpgsql AS $$
DECLARE
    v_title TEXT;
    v_det JSONB;
BEGIN
    v_title := COALESCE(kub_client_title(NEW.client_id), 'Сделка #' || NEW.id);
    SELECT jsonb_build_object(
               'amount', NEW.amount, 'currency', NEW.currency,
               'branch', (SELECT name FROM branches WHERE id = NEW.branch_id),
               'funnel', (SELECT name FROM funnels WHERE id = NEW.funnel_id),
               'client_id', NEW.client_id)
      INTO v_det;
    IF TG_OP = 'INSERT' THEN
        PERFORM kub_activity_add('deal_created', 'deal', NEW.id, v_title, v_det, NULL);
    ELSIF OLD.deleted_at IS NULL AND NEW.deleted_at IS NOT NULL THEN
        PERFORM kub_activity_add('deal_deleted', 'deal', NEW.id, v_title, v_det, NEW.deleted_by);
    ELSIF OLD.deleted_at IS NOT NULL AND NEW.deleted_at IS NULL THEN
        PERFORM kub_activity_add('deal_restored', 'deal', NEW.id, v_title, v_det, NULL);
    END IF;
    RETURN NULL;
END $$;
DROP TRIGGER IF EXISTS trg_activity_deals ON deals;
CREATE TRIGGER trg_activity_deals AFTER INSERT OR UPDATE OF deleted_at ON deals
    FOR EACH ROW EXECUTE FUNCTION kub_activity_deals();

-- Окончательное удаление из корзины.
CREATE OR REPLACE FUNCTION kub_activity_purge() RETURNS TRIGGER LANGUAGE plpgsql AS $$
BEGIN
    IF TG_TABLE_NAME = 'deals' THEN
        PERFORM kub_activity_add('deal_purged', 'deal', OLD.id,
            COALESCE(kub_client_title(OLD.client_id), 'Сделка #' || OLD.id),
            jsonb_build_object('amount', OLD.amount, 'currency', OLD.currency), NULL);
    ELSE
        PERFORM kub_activity_add('client_purged', 'client', OLD.id,
            COALESCE(NULLIF(TRIM(OLD.display_name), ''),
                     NULLIF(TRIM(CONCAT_WS(' ', OLD.last_name, OLD.first_name, OLD.middle_name)), ''),
                     NULLIF(TRIM(OLD.name), ''), 'Клиент #' || OLD.id), '{}'::jsonb, NULL);
    END IF;
    RETURN NULL;
END $$;
DROP TRIGGER IF EXISTS trg_activity_deals_purge ON deals;
CREATE TRIGGER trg_activity_deals_purge AFTER DELETE ON deals
    FOR EACH ROW EXECUTE FUNCTION kub_activity_purge();
DROP TRIGGER IF EXISTS trg_activity_clients_purge ON clients;
CREATE TRIGGER trg_activity_clients_purge AFTER DELETE ON clients
    FOR EACH ROW EXECUTE FUNCTION kub_activity_purge();

-- ── Сотрудники ─────────────────────────────────────────────────────────────
CREATE OR REPLACE FUNCTION kub_activity_employees() RETURNS TRIGGER LANGUAGE plpgsql AS $$
DECLARE
    v_det JSONB;
BEGIN
    v_det := jsonb_build_object('position', NEW.position,
                                'branch', (SELECT name FROM branches WHERE id = NEW.branch_id));
    IF TG_OP = 'INSERT' THEN
        PERFORM kub_activity_add('employee_created', 'employee', NEW.id, NEW.full_name, v_det, NEW.created_by);
    ELSIF OLD.deleted_at IS NULL AND NEW.deleted_at IS NOT NULL THEN
        PERFORM kub_activity_add('employee_deleted', 'employee', NEW.id, NEW.full_name, v_det, NULL);
    ELSIF OLD.fired_at IS NULL AND NEW.fired_at IS NOT NULL THEN
        PERFORM kub_activity_add('employee_fired', 'employee', NEW.id, NEW.full_name,
            v_det || jsonb_build_object('fired_at', NEW.fired_at), NULL);
    END IF;
    RETURN NULL;
END $$;
DROP TRIGGER IF EXISTS trg_activity_employees ON employees;
CREATE TRIGGER trg_activity_employees AFTER INSERT OR UPDATE OF deleted_at, fired_at ON employees
    FOR EACH ROW EXECUTE FUNCTION kub_activity_employees();

-- ── Документы: подписан / отправлен на подпись / отозван ───────────────────
CREATE OR REPLACE FUNCTION kub_activity_documents() RETURNS TRIGGER LANGUAGE plpgsql AS $$
DECLARE
    v_kind TEXT;
    v_owner TEXT;
    v_title TEXT;
BEGIN
    IF NEW.status IS NOT DISTINCT FROM OLD.status THEN
        RETURN NULL;
    END IF;
    v_kind := CASE NEW.status
        WHEN 'signed' THEN 'document_signed'
        WHEN 'sent_for_signature' THEN 'document_sent'
        WHEN 'approved' THEN 'document_approved'
        WHEN 'revoked' THEN 'document_revoked'
        ELSE NULL END;
    IF v_kind IS NULL THEN
        RETURN NULL;
    END IF;
    IF NEW.employee_id IS NOT NULL THEN
        SELECT full_name INTO v_owner FROM employees WHERE id = NEW.employee_id;
    ELSE
        v_owner := kub_client_title(COALESCE(NEW.client_id, (SELECT client_id FROM deals WHERE id = NEW.deal_id)));
    END IF;
    v_title := COALESCE(NULLIF(TRIM(NEW.title), ''), NEW.doc_type, 'Документ #' || NEW.id);
    PERFORM kub_activity_add(v_kind, 'document', NEW.id, v_title,
        jsonb_build_object('doc_type', NEW.doc_type, 'owner', v_owner,
                           'employee_id', NEW.employee_id, 'client_id', NEW.client_id,
                           'deal_id', NEW.deal_id, 'signed_by', NEW.signed_by,
                           'sign_method', NEW.sign_method, 'sent_via', NEW.sent_via,
                           'branch', (SELECT name FROM branches WHERE id = NEW.branch_id)),
        NULL);
    RETURN NULL;
END $$;
DROP TRIGGER IF EXISTS trg_activity_documents ON documents;
CREATE TRIGGER trg_activity_documents AFTER UPDATE OF status ON documents
    FOR EACH ROW EXECUTE FUNCTION kub_activity_documents();

-- ── Пользователи ───────────────────────────────────────────────────────────
CREATE OR REPLACE FUNCTION kub_user_title(u users) RETURNS TEXT LANGUAGE sql STABLE AS $$
    SELECT COALESCE(NULLIF(TRIM(CONCAT_WS(' ', u.last_name, u.first_name)), ''), NULLIF(u.company_name, ''), 'Пользователь #' || u.id)
$$;

CREATE OR REPLACE FUNCTION kub_activity_users() RETURNS TRIGGER LANGUAGE plpgsql AS $$
DECLARE
    v_title TEXT;
    v_changes JSONB := '[]'::jsonb;
    v_deleted BOOLEAN;
BEGIN
    v_title := kub_user_title(NEW);
    IF TG_OP = 'INSERT' THEN
        PERFORM kub_activity_add('user_created', 'user', NEW.id, v_title,
            jsonb_build_object('role', (SELECT name FROM roles WHERE id = NEW.role_id),
                               'branch', (SELECT name FROM branches WHERE id = NEW.branch_id),
                               'department', (SELECT name FROM departments WHERE id = NEW.department_id)), NULL);
        RETURN NULL;
    END IF;

    v_deleted := NEW.email LIKE 'deleted-user-%@deleted.local' AND OLD.email NOT LIKE 'deleted-user-%@deleted.local';
    IF v_deleted THEN
        PERFORM kub_activity_add('user_deleted', 'user', NEW.id, v_title, '{}'::jsonb, NULL);
        RETURN NULL;
    END IF;

    IF COALESCE(OLD.is_active, TRUE) AND NOT COALESCE(NEW.is_active, TRUE) THEN
        PERFORM kub_activity_add('user_blocked', 'user', NEW.id, v_title, '{}'::jsonb, NULL);
    ELSIF NOT COALESCE(OLD.is_active, TRUE) AND COALESCE(NEW.is_active, TRUE) THEN
        PERFORM kub_activity_add('user_unblocked', 'user', NEW.id, v_title, '{}'::jsonb, NULL);
    END IF;

    IF NEW.role_id IS DISTINCT FROM OLD.role_id THEN
        v_changes := v_changes || jsonb_build_object('field', 'Роль',
            'from', (SELECT name FROM roles WHERE id = OLD.role_id),
            'to',   (SELECT name FROM roles WHERE id = NEW.role_id));
    END IF;
    IF NEW.department_id IS DISTINCT FROM OLD.department_id THEN
        v_changes := v_changes || jsonb_build_object('field', 'Отдел',
            'from', (SELECT name FROM departments WHERE id = OLD.department_id),
            'to',   (SELECT name FROM departments WHERE id = NEW.department_id));
    END IF;
    IF NEW.branch_id IS DISTINCT FROM OLD.branch_id THEN
        v_changes := v_changes || jsonb_build_object('field', 'Филиал',
            'from', (SELECT name FROM branches WHERE id = OLD.branch_id),
            'to',   (SELECT name FROM branches WHERE id = NEW.branch_id));
    END IF;
    IF NEW.position IS DISTINCT FROM OLD.position THEN
        v_changes := v_changes || jsonb_build_object('field', 'Должность', 'from', OLD.position, 'to', NEW.position);
    END IF;
    IF NEW.password_hash IS DISTINCT FROM OLD.password_hash THEN
        v_changes := v_changes || jsonb_build_object('field', 'Пароль', 'from', NULL, 'to', 'изменён');
    END IF;
    IF jsonb_array_length(v_changes) > 0 THEN
        PERFORM kub_activity_add('user_updated', 'user', NEW.id, v_title,
            jsonb_build_object('changes', v_changes), NULL);
    END IF;
    RETURN NULL;
END $$;
DROP TRIGGER IF EXISTS trg_activity_users ON users;
CREATE TRIGGER trg_activity_users AFTER INSERT OR UPDATE OF is_active, role_id, department_id, branch_id, position, email, password_hash ON users
    FOR EACH ROW EXECUTE FUNCTION kub_activity_users();

-- ── Разовое заполнение журнала за последние 60 дней ────────────────────────
-- Чтобы после выкладки журнал не начинался с пустого места. Повторно не
-- выполняется: отметка backfill в details.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM activity_events WHERE details ? 'backfill') THEN
        RETURN;
    END IF;

    INSERT INTO activity_events (kind, entity_type, entity_id, title, details, actor_id, created_at)
    SELECT 'document_signed', 'document', d.id,
           COALESCE(NULLIF(TRIM(d.title), ''), d.doc_type, 'Документ #' || d.id),
           jsonb_build_object('backfill', true, 'doc_type', d.doc_type,
               'owner', CASE WHEN d.employee_id IS NOT NULL
                             THEN (SELECT full_name FROM employees WHERE id = d.employee_id)
                             ELSE kub_client_title(COALESCE(d.client_id, (SELECT client_id FROM deals WHERE id = d.deal_id))) END,
               'employee_id', d.employee_id, 'client_id', COALESCE(d.client_id, (SELECT client_id FROM deals WHERE id = d.deal_id)),
               'deal_id', d.deal_id, 'signed_by', d.signed_by,
               'branch', (SELECT name FROM branches WHERE id = d.branch_id)),
           NULL, d.signed_at
    FROM documents d
    WHERE d.status = 'signed' AND d.signed_at IS NOT NULL AND d.signed_at > NOW() - INTERVAL '60 days'
      AND NOT EXISTS (SELECT 1 FROM activity_events x WHERE x.kind = 'document_signed' AND x.entity_id = d.id);

    INSERT INTO activity_events (kind, entity_type, entity_id, title, details, actor_id, created_at)
    SELECT 'client_created', 'client', c.id, kub_client_title(c.id),
           jsonb_build_object('backfill', true, 'phone', c.primary_phone,
                              'branch', (SELECT name FROM branches WHERE id = c.branch_id)),
           c.owner_id, c.created_at
    FROM clients c
    WHERE c.created_at > NOW() - INTERVAL '60 days'
      AND NOT EXISTS (SELECT 1 FROM activity_events x WHERE x.kind = 'client_created' AND x.entity_id = c.id);

    INSERT INTO activity_events (kind, entity_type, entity_id, title, details, actor_id, created_at)
    SELECT 'client_deleted', 'client', c.id, kub_client_title(c.id),
           jsonb_build_object('backfill', true, 'branch', (SELECT name FROM branches WHERE id = c.branch_id)),
           c.deleted_by, c.deleted_at
    FROM clients c
    WHERE c.deleted_at > NOW() - INTERVAL '60 days'
      AND NOT EXISTS (SELECT 1 FROM activity_events x WHERE x.kind = 'client_deleted' AND x.entity_id = c.id);

    INSERT INTO activity_events (kind, entity_type, entity_id, title, details, actor_id, created_at)
    SELECT 'deal_created', 'deal', d.id, COALESCE(kub_client_title(d.client_id), 'Сделка #' || d.id),
           jsonb_build_object('backfill', true, 'amount', d.amount, 'currency', d.currency, 'client_id', d.client_id,
                              'branch', (SELECT name FROM branches WHERE id = d.branch_id),
                              'funnel', (SELECT name FROM funnels WHERE id = d.funnel_id)),
           d.owner_id, d.created_at
    FROM deals d
    WHERE d.created_at > NOW() - INTERVAL '60 days'
      AND NOT EXISTS (SELECT 1 FROM activity_events x WHERE x.kind = 'deal_created' AND x.entity_id = d.id);

    INSERT INTO activity_events (kind, entity_type, entity_id, title, details, actor_id, created_at)
    SELECT 'deal_deleted', 'deal', d.id, COALESCE(kub_client_title(d.client_id), 'Сделка #' || d.id),
           jsonb_build_object('backfill', true, 'amount', d.amount, 'currency', d.currency, 'client_id', d.client_id,
                              'branch', (SELECT name FROM branches WHERE id = d.branch_id),
                              'funnel', (SELECT name FROM funnels WHERE id = d.funnel_id)),
           d.deleted_by, d.deleted_at
    FROM deals d
    WHERE d.deleted_at > NOW() - INTERVAL '60 days'
      AND NOT EXISTS (SELECT 1 FROM activity_events x WHERE x.kind = 'deal_deleted' AND x.entity_id = d.id);

    INSERT INTO activity_events (kind, entity_type, entity_id, title, details, actor_id, created_at)
    SELECT 'employee_created', 'employee', e.id, e.full_name,
           jsonb_build_object('backfill', true, 'position', e.position,
                              'branch', (SELECT name FROM branches WHERE id = e.branch_id)),
           e.created_by, e.created_at
    FROM employees e
    WHERE e.created_at > NOW() - INTERVAL '60 days'
      AND NOT EXISTS (SELECT 1 FROM activity_events x WHERE x.kind = 'employee_created' AND x.entity_id = e.id);

    -- Отметка, даже если за 60 дней ничего не нашлось.
    INSERT INTO activity_events (kind, entity_type, title, details, created_at)
    SELECT 'backfill_marker', 'system', 'backfill', '{"backfill": true}'::jsonb, '2000-01-01'
    WHERE NOT EXISTS (SELECT 1 FROM activity_events WHERE details ? 'backfill');
END $$;
