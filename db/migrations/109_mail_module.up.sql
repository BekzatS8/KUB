-- Модуль «Почта» (04.12.2026): у сотрудника свой ящик (IMAP/SMTP), как в
-- Thunderbird. Пароль хранится только зашифрованным; письма — кэш с сервера
-- почты, источник правды — сам ящик.
CREATE TABLE IF NOT EXISTS mail_accounts (
    id             SERIAL PRIMARY KEY,
    user_id        INT NOT NULL UNIQUE REFERENCES users(id) ON DELETE CASCADE,
    email          TEXT NOT NULL,
    display_name   TEXT NOT NULL DEFAULT '',
    username       TEXT NOT NULL DEFAULT '',
    password_enc   BYTEA NOT NULL,
    imap_host      TEXT NOT NULL,
    imap_port      INT NOT NULL,
    imap_security  TEXT NOT NULL DEFAULT 'ssl',
    smtp_host      TEXT NOT NULL,
    smtp_port      INT NOT NULL,
    smtp_security  TEXT NOT NULL DEFAULT 'ssl',
    signature      TEXT NOT NULL DEFAULT '',
    status         TEXT NOT NULL DEFAULT 'ok',
    last_error     TEXT NOT NULL DEFAULT '',
    last_sync_at   TIMESTAMPTZ,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS mail_folders (
    id            SERIAL PRIMARY KEY,
    account_id    INT NOT NULL REFERENCES mail_accounts(id) ON DELETE CASCADE,
    path          TEXT NOT NULL,
    name          TEXT NOT NULL,
    role          TEXT NOT NULL DEFAULT '',
    delimiter     TEXT NOT NULL DEFAULT '',
    uid_validity  BIGINT NOT NULL DEFAULT 0,
    last_uid      BIGINT NOT NULL DEFAULT 0,
    total         INT NOT NULL DEFAULT 0,
    unread        INT NOT NULL DEFAULT 0,
    synced_at     TIMESTAMPTZ,
    UNIQUE (account_id, path)
);

CREATE TABLE IF NOT EXISTS mail_messages (
    id                 BIGSERIAL PRIMARY KEY,
    account_id         INT NOT NULL REFERENCES mail_accounts(id) ON DELETE CASCADE,
    folder_id          INT NOT NULL REFERENCES mail_folders(id) ON DELETE CASCADE,
    uid                BIGINT NOT NULL,
    message_id         TEXT NOT NULL DEFAULT '',
    in_reply_to        TEXT NOT NULL DEFAULT '',
    references_hdr     TEXT NOT NULL DEFAULT '',
    subject            TEXT NOT NULL DEFAULT '',
    from_name          TEXT NOT NULL DEFAULT '',
    from_addr          TEXT NOT NULL DEFAULT '',
    to_addrs           JSONB NOT NULL DEFAULT '[]',
    cc_addrs           JSONB NOT NULL DEFAULT '[]',
    sent_at            TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    size               INT NOT NULL DEFAULT 0,
    seen               BOOLEAN NOT NULL DEFAULT FALSE,
    flagged            BOOLEAN NOT NULL DEFAULT FALSE,
    answered           BOOLEAN NOT NULL DEFAULT FALSE,
    has_attachments    BOOLEAN NOT NULL DEFAULT FALSE,
    snippet            TEXT NOT NULL DEFAULT '',
    body_loaded        BOOLEAN NOT NULL DEFAULT FALSE,
    body_text          TEXT NOT NULL DEFAULT '',
    body_html          TEXT NOT NULL DEFAULT '',
    has_remote_images  BOOLEAN NOT NULL DEFAULT FALSE,
    attachments        JSONB NOT NULL DEFAULT '[]',
    UNIQUE (folder_id, uid)
);

CREATE INDEX IF NOT EXISTS idx_mail_messages_folder_date ON mail_messages (folder_id, sent_at DESC);
CREATE INDEX IF NOT EXISTS idx_mail_messages_account_unread ON mail_messages (account_id) WHERE NOT seen;
