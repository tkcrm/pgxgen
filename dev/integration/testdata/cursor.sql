CREATE TABLE cursor_items (
    id BIGINT NOT NULL PRIMARY KEY,
    created_at CURSOR_TYPE NOT NULL,
    tenant_id INTEGER NOT NULL,
    score INTEGER NOT NULL,
    deleted_at TIMESTAMP NULL
);
