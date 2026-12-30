CREATE TABLE folders (
    id TEXT PRIMARY KEY, name TEXT NOT NULL CHECK(name<>''), sort_order INTEGER NOT NULL,
    created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL
) STRICT;
CREATE INDEX conversation_organization ON conversations(pinned_at DESC,updated_at DESC,id);
CREATE TABLE reply_versions (
    id TEXT PRIMARY KEY, conversation_id TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
    reply_to_message_id TEXT NOT NULL, version_index INTEGER NOT NULL CHECK(version_index>0),
    server_identifier TEXT NOT NULL, display_text TEXT NOT NULL, expanded_prompt TEXT NOT NULL,
    reasoning TEXT NOT NULL, model_id TEXT NOT NULL,
    state TEXT NOT NULL CHECK(state IN ('completed','stopped','interrupted','failed')),
    resolution TEXT NOT NULL, failure_kind TEXT NOT NULL, search_status TEXT NOT NULL, search_query TEXT NOT NULL,
    search_sources_json TEXT NOT NULL CHECK(json_valid(search_sources_json)),
    omitted_turns INTEGER NOT NULL CHECK(omitted_turns>=0), omitted_messages INTEGER NOT NULL CHECK(omitted_messages>=0),
    omitted_characters INTEGER NOT NULL CHECK(omitted_characters>=0), omitted_images INTEGER NOT NULL CHECK(omitted_images>=0),
    attempts_json TEXT NOT NULL CHECK(json_valid(attempts_json)), created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL,
    UNIQUE(reply_to_message_id,version_index),
    FOREIGN KEY(conversation_id,reply_to_message_id) REFERENCES messages(conversation_id,id) ON DELETE CASCADE
) STRICT;
CREATE INDEX reply_versions_by_turn ON reply_versions(conversation_id,reply_to_message_id);
CREATE TABLE reply_version_attachments (
    version_id TEXT NOT NULL REFERENCES reply_versions(id) ON DELETE CASCADE, position INTEGER NOT NULL,
    sha256 TEXT NOT NULL REFERENCES attachments, PRIMARY KEY(version_id,position)
) STRICT;
CREATE INDEX archived_attachment_refs ON reply_version_attachments(sha256);
