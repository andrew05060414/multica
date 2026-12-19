-- Access for associates (AI assistants outside Multica that are workspace
-- members). An owner or admin can give an associate a fixed MCP identity
-- without anyone signing in as it:
--   * personal_access_token.issued_by: a key an admin minted for an
--     associate. Only such keys may ride in the MCP URL path
--     (/w/{slug}/mcp/k/{key}), for clients that cannot send headers.
--   * approved_by on OAuth codes and grants: the admin who approved an
--     OAuth connection on the associate's behalf.
-- NULL keeps every existing row as it was. No foreign keys (repo rule).
ALTER TABLE personal_access_token ADD COLUMN IF NOT EXISTS issued_by UUID;
ALTER TABLE mcp_oauth_auth_code ADD COLUMN IF NOT EXISTS approved_by UUID;
ALTER TABLE mcp_oauth_grant ADD COLUMN IF NOT EXISTS approved_by UUID;
