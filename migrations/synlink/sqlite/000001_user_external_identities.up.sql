CREATE TABLE IF NOT EXISTS user_external_identities (
    provider      VARCHAR(32)  NOT NULL,
    subject       VARCHAR(128) NOT NULL,
    user_id       VARCHAR(36)  NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at    DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    last_login_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (provider, subject)
);
CREATE INDEX IF NOT EXISTS idx_user_external_identities_user ON user_external_identities (user_id);
