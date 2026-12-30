CREATE TABLE revision_clock (id INTEGER PRIMARY KEY CHECK(id=1), value INTEGER NOT NULL CHECK(value>=0)) STRICT;
INSERT INTO revision_clock VALUES (1,0);
CREATE TABLE conversations (
    id TEXT PRIMARY KEY CHECK(id<>''), title TEXT NOT NULL, is_placeholder_title INTEGER NOT NULL,
    server_identifier TEXT NOT NULL, system_prompt TEXT NOT NULL, model_id TEXT NOT NULL,
    reasoning_effort TEXT NOT NULL, web_search_enabled INTEGER NOT NULL,
    version INTEGER NOT NULL CHECK(version>0), created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL,
    summary_text TEXT NOT NULL DEFAULT '', message_count INTEGER NOT NULL DEFAULT 0,
    last_message_at INTEGER NOT NULL DEFAULT 0, last_message_state TEXT NOT NULL DEFAULT '',
    pinned_at INTEGER NOT NULL DEFAULT 0, folder_id TEXT,
    active_leaf_message_id TEXT NOT NULL DEFAULT ''
) STRICT;
CREATE INDEX conversation_recency ON conversations(updated_at DESC,id);
CREATE TABLE messages (
    id TEXT PRIMARY KEY CHECK(id<>''), conversation_id TEXT NOT NULL REFERENCES conversations ON DELETE CASCADE,
    seq INTEGER NOT NULL CHECK(seq>=0), role TEXT NOT NULL CHECK(role IN ('user','assistant')),
    display_text TEXT NOT NULL, expanded_prompt TEXT NOT NULL, reasoning TEXT NOT NULL,
    model_id TEXT NOT NULL, state TEXT NOT NULL CHECK(state IN ('streaming','completed','stopped','interrupted','failed')),
    resolution TEXT NOT NULL, failure_kind TEXT NOT NULL, search_status TEXT NOT NULL, search_query TEXT NOT NULL,
    search_sources_json TEXT NOT NULL CHECK(json_valid(search_sources_json)),
    reply_to_message_id TEXT, omitted_turns INTEGER NOT NULL CHECK(omitted_turns>=0),
    omitted_messages INTEGER NOT NULL CHECK(omitted_messages>=0), omitted_characters INTEGER NOT NULL CHECK(omitted_characters>=0),
    omitted_images INTEGER NOT NULL CHECK(omitted_images>=0), created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL,
    version_index INTEGER NOT NULL DEFAULT 1 CHECK(version_index>0),
    tool_steps_json TEXT NOT NULL DEFAULT '[]' CHECK(json_valid(tool_steps_json)),
    last_input_tokens TEXT NOT NULL DEFAULT '',
    parent_id TEXT,
    arena_group_id TEXT NOT NULL DEFAULT '',
    trace_id TEXT NOT NULL DEFAULT '',
    executed_node_id TEXT NOT NULL DEFAULT '',
    origin_server_identifier TEXT NOT NULL DEFAULT '',
    UNIQUE(conversation_id,seq), UNIQUE(conversation_id,id),
    FOREIGN KEY(conversation_id,reply_to_message_id) REFERENCES messages(conversation_id,id),
    FOREIGN KEY(conversation_id,parent_id) REFERENCES messages(conversation_id,id)
) STRICT;
CREATE INDEX pending_messages ON messages(conversation_id) WHERE state='streaming';
CREATE INDEX messages_by_parent ON messages(conversation_id,parent_id,version_index,seq);
CREATE TABLE attempts (
    id TEXT PRIMARY KEY CHECK(id<>''), message_id TEXT NOT NULL REFERENCES messages ON DELETE CASCADE,
    attempt_index INTEGER NOT NULL CHECK(attempt_index>=0), protocol TEXT NOT NULL, model_id TEXT NOT NULL,
    requested_effort TEXT NOT NULL, applied_effort TEXT NOT NULL, omitted_effort INTEGER NOT NULL,
    state TEXT NOT NULL CHECK(state IN ('streaming','completed','stopped','interrupted','failed')),
    failure_kind TEXT NOT NULL, failure_status INTEGER NOT NULL, skipped_event INTEGER NOT NULL,
    usage_input TEXT NOT NULL, usage_output TEXT NOT NULL, usage_reasoning TEXT NOT NULL,
    usage_total TEXT NOT NULL, usage_cache_read TEXT NOT NULL, usage_cache_write TEXT NOT NULL,
    created_at INTEGER NOT NULL, completed_at INTEGER NOT NULL,
    duration_ns INTEGER CHECK(duration_ns IS NULL OR duration_ns>=0),
    ttft_ns INTEGER CHECK(ttft_ns IS NULL OR (duration_ns IS NOT NULL AND ttft_ns>=0 AND ttft_ns<=duration_ns)),
    UNIQUE(message_id,attempt_index)
) STRICT;
CREATE TABLE attachments (
    sha256 TEXT PRIMARY KEY CHECK(length(sha256)=64 AND sha256 NOT GLOB '*[^0-9a-f]*'),
    mime_type TEXT NOT NULL, size_bytes INTEGER NOT NULL CHECK(size_bytes>=0), created_at INTEGER NOT NULL
) STRICT;
CREATE TABLE message_attachments (
    message_id TEXT NOT NULL REFERENCES messages ON DELETE CASCADE, position INTEGER NOT NULL CHECK(position>=0),
    sha256 TEXT NOT NULL REFERENCES attachments, PRIMARY KEY(message_id,position)
) STRICT;
CREATE INDEX attachment_refs ON message_attachments(sha256);
CREATE TABLE memories (
    id TEXT PRIMARY KEY CHECK(id<>''), content TEXT NOT NULL, pinned INTEGER NOT NULL, enabled INTEGER NOT NULL,
    created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL
) STRICT;
CREATE TABLE skills (
    id TEXT PRIMARY KEY CHECK(id<>''), command TEXT NOT NULL UNIQUE CHECK(command<>''), name TEXT NOT NULL,
    template TEXT NOT NULL, enabled INTEGER NOT NULL, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL
) STRICT;
CREATE TABLE settings (
    id INTEGER PRIMARY KEY CHECK(id=1), global_rules TEXT NOT NULL, memory_enabled INTEGER NOT NULL,
    search_provider TEXT NOT NULL CHECK(search_provider IN ('','tavily','brave','exa','serper','serpAPI'))
) STRICT;
CREATE TABLE server_model_preferences (
    server_identifier TEXT PRIMARY KEY CHECK(server_identifier<>''), model_id TEXT NOT NULL, reasoning_effort TEXT NOT NULL
) STRICT;

CREATE VIRTUAL TABLE title_fts USING fts5(title,content=conversations);
CREATE VIRTUAL TABLE body_fts USING fts5(display_text,content=messages);
CREATE TRIGGER title_insert AFTER INSERT ON conversations BEGIN
    INSERT INTO title_fts(rowid,title) VALUES(new.rowid,new.title);
END;
CREATE TRIGGER title_delete AFTER DELETE ON conversations BEGIN
    INSERT INTO title_fts(title_fts,rowid,title) VALUES('delete',old.rowid,old.title);
END;
CREATE TRIGGER title_update AFTER UPDATE OF title ON conversations BEGIN
    INSERT INTO title_fts(title_fts,rowid,title) VALUES('delete',old.rowid,old.title);
    INSERT INTO title_fts(rowid,title) VALUES(new.rowid,new.title);
END;
CREATE TRIGGER body_insert AFTER INSERT ON messages BEGIN
    INSERT INTO body_fts(rowid,display_text) VALUES(new.rowid,new.display_text);
END;
CREATE TRIGGER body_delete AFTER DELETE ON messages BEGIN
    INSERT INTO body_fts(body_fts,rowid,display_text) VALUES('delete',old.rowid,old.display_text);
END;
CREATE TRIGGER body_update AFTER UPDATE OF display_text ON messages BEGIN
    INSERT INTO body_fts(body_fts,rowid,display_text) VALUES('delete',old.rowid,old.display_text);
    INSERT INTO body_fts(rowid,display_text) VALUES(new.rowid,new.display_text);
END;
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
    tool_steps_json TEXT NOT NULL DEFAULT '[]' CHECK(json_valid(tool_steps_json)),
    last_input_tokens TEXT NOT NULL DEFAULT '',
    UNIQUE(reply_to_message_id,version_index),
    FOREIGN KEY(conversation_id,reply_to_message_id) REFERENCES messages(conversation_id,id) ON DELETE CASCADE
) STRICT;
CREATE INDEX reply_versions_by_turn ON reply_versions(conversation_id,reply_to_message_id);
CREATE TABLE reply_version_attachments (
    version_id TEXT NOT NULL REFERENCES reply_versions(id) ON DELETE CASCADE, position INTEGER NOT NULL,
    sha256 TEXT NOT NULL REFERENCES attachments, PRIMARY KEY(version_id,position)
) STRICT;
CREATE INDEX archived_attachment_refs ON reply_version_attachments(sha256);
PRAGMA user_version=5;
