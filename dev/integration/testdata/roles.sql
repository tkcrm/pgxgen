CREATE TABLE user_roles (
    role_id INTEGER NOT NULL,
    user_id INTEGER NOT NULL,
    tenant_id INTEGER NOT NULL,
    label VARCHAR(32) NOT NULL,
    deleted_at SOFT_TIMESTAMP,
    PRIMARY KEY (user_id, role_id)
);
