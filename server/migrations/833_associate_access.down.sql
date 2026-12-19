ALTER TABLE mcp_oauth_grant DROP COLUMN IF EXISTS approved_by;
ALTER TABLE mcp_oauth_auth_code DROP COLUMN IF EXISTS approved_by;
ALTER TABLE personal_access_token DROP COLUMN IF EXISTS issued_by;
