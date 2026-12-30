CREATE TABLE websearch_config (
    id INTEGER PRIMARY KEY CHECK(id=1),
    revision INTEGER NOT NULL CHECK(revision>=0),
    mode TEXT NOT NULL CHECK(mode IN ('quick','agent')),
    max_rounds INTEGER NOT NULL CHECK(max_rounds BETWEEN 1 AND 10),
    search_chain_json TEXT NOT NULL CHECK(json_valid(search_chain_json)),
    fetch_chain_json TEXT NOT NULL CHECK(json_valid(fetch_chain_json)),
    updated_at INTEGER NOT NULL
) STRICT;
