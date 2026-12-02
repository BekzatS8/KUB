ALTER TABLE chats DROP COLUMN IF EXISTS avatar_updated_at, DROP COLUMN IF EXISTS avatar_key;
DROP TABLE IF EXISTS message_hidden;
DROP TABLE IF EXISTS message_reactions;
DROP INDEX IF EXISTS messages_chat_id_desc_idx;
ALTER TABLE messages
    DROP COLUMN IF EXISTS mention_ids,
    DROP COLUMN IF EXISTS forwarded_from_user_id,
    DROP COLUMN IF EXISTS reply_to_id;
