CREATE TABLE IF NOT EXISTS tenant_bot_profiles (
    tenant_id                BIGINT       PRIMARY KEY,
    enabled                  BOOLEAN      NOT NULL DEFAULT TRUE,
    handle                   VARCHAR(64)  NOT NULL,
    display_name             VARCHAR(64)  NOT NULL,
    role_name                VARCHAR(64)  NOT NULL DEFAULT '',
    avatar                   VARCHAR(500) NOT NULL DEFAULT '',
    coordinator_agent_id     VARCHAR(36)  NOT NULL,
    coordinator_instructions TEXT         NOT NULL DEFAULT '',
    sort                     INTEGER      NOT NULL DEFAULT 0,
    created_at               TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    updated_at               TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW()
);
CREATE UNIQUE INDEX IF NOT EXISTS uk_tenant_bot_profiles_handle ON tenant_bot_profiles (handle);
