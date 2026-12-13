-- WARP egress accounts: panel-managed Cloudflare WARP (WireGuard) tunnels a
-- node can chain through as its exit. Secrets (device access token, tunnel
-- private key, WARP+ license key) live encrypted in secret_enc, mirroring the
-- nodes.secret_enc pattern; everything else is public tunnel parameters.
CREATE TABLE warp_accounts (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    name            TEXT    NOT NULL,
    device_id       TEXT    NOT NULL DEFAULT '',
    secret_enc      BLOB,
    reserved        TEXT    NOT NULL DEFAULT '',
    address_v4      TEXT    NOT NULL DEFAULT '',
    address_v6      TEXT    NOT NULL DEFAULT '',
    peer_public_key TEXT    NOT NULL DEFAULT '',
    endpoint        TEXT    NOT NULL DEFAULT 'engage.cloudflareclient.com',
    endpoint_port   INTEGER NOT NULL DEFAULT 2408,
    status          TEXT    NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'paused', 'revoked')),
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL
);

-- Third chain target: an entry node exits through a WARP account instead of a
-- managed exit node or a custom-node line. Mutually exclusive with the other
-- two chain targets at the application layer (same convention as 0012); the
-- partial unique index enforces one node per account so tunnels never share a
-- device key concurrently.
ALTER TABLE nodes ADD COLUMN chain_warp_account_id INTEGER REFERENCES warp_accounts (id);
CREATE UNIQUE INDEX idx_nodes_chain_warp_account ON nodes (chain_warp_account_id) WHERE chain_warp_account_id IS NOT NULL;
