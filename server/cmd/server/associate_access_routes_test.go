package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/realtime"
	dbfx "github.com/multica-ai/multica/server/internal/testutil"
)

// An associate gets a fixed identity on MCP without anyone signing in as it:
// an admin approves an OAuth connection on its behalf, or issues it an access
// key that works as a header or inside its own MCP link.
func TestAssociateAccessEndToEnd(t *testing.T) {
	if testPool == nil {
		t.Skip("no database connection")
	}
	ctx := context.Background()
	fx := dbfx.New(testPool, testWorkspaceID, testUserID)
	slug := "assoc-" + uuid.NewString()[:8]
	ws := fx.Workspace(t, "Associate Workspace", slug, dbfx.Cols{"issue_prefix": "ASC"})
	fx.Member(t, ws, fx.UserID, "owner")
	plainUser := fx.User(t, "Plain Member", "assoc-plain-"+uuid.NewString()+"@example.test")
	fx.Member(t, ws, plainUser, "member")

	t.Setenv("MULTICA_PUBLIC_URL", "https://api.example.test")
	t.Setenv("MULTICA_APP_URL", "https://app.example.test")
	router, _ := NewRouterWithOptions(testPool, realtime.NewHub(), events.New(), analytics.NoopClient{}, nil, RouterOptions{})

	sign := func(uid string) string {
		tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
			"sub": uid, "email": uid + "@example.test", "exp": time.Now().Add(time.Hour).Unix(),
		}).SignedString(auth.JWTSecret())
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	ownerJWT, plainJWT := sign(fx.UserID), sign(plainUser)

	do := func(method, path, bearer string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Workspace-ID", ws)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// Add the associate. A plain member may not.
	if rec := do(http.MethodPost, "/api/workspaces/"+ws+"/associates", plainJWT, map[string]string{"name": "Dot-0"}); rec.Code != http.StatusForbidden {
		t.Fatalf("member adding associate: %d %s", rec.Code, rec.Body.String())
	}
	rec := do(http.MethodPost, "/api/workspaces/"+ws+"/associates", ownerJWT, map[string]string{"name": "Dot-0"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create associate: %d %s", rec.Code, rec.Body.String())
	}
	var associate struct {
		ID     string `json:"id"`
		UserID string `json:"user_id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &associate)
	t.Cleanup(func() {
		_, _ = testPool.Exec(ctx, `DELETE FROM mcp_oauth_grant WHERE user_id = $1`, associate.UserID)
		_, _ = testPool.Exec(ctx, `DELETE FROM personal_access_token WHERE user_id = $1`, associate.UserID)
		_, _ = testPool.Exec(ctx, `DELETE FROM member WHERE user_id = $1`, associate.UserID)
		_, _ = testPool.Exec(ctx, `DELETE FROM "user" WHERE id = $1`, associate.UserID)
	})

	// --- Access key, as header and as link.
	rec = do(http.MethodPost, "/api/workspaces/"+ws+"/members/"+associate.ID+"/access/keys", ownerJWT, map[string]string{"name": "Muse"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create key: %d %s", rec.Code, rec.Body.String())
	}
	var key struct {
		ID, Key, MCPURL, LinkURL string
	}
	var rawKey map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &rawKey)
	key.ID, key.Key, key.MCPURL, key.LinkURL = rawKey["id"].(string), rawKey["key"].(string), rawKey["mcp_url"].(string), rawKey["link_url"].(string)
	if key.MCPURL != "https://api.example.test/w/"+slug+"/mcp" {
		t.Fatalf("mcp_url = %q", key.MCPURL)
	}

	rpc := map[string]any{"jsonrpc": "2.0", "id": 1, "method": "resources/list"}
	if rec := do(http.MethodPost, "/w/"+slug+"/mcp", key.Key, rpc); rec.Code != http.StatusOK {
		t.Fatalf("key as header: %d %s", rec.Code, rec.Body.String())
	}
	linkPath := strings.TrimPrefix(key.LinkURL, "https://api.example.test")
	if rec := do(http.MethodPost, linkPath, "", rpc); rec.Code != http.StatusOK {
		t.Fatalf("key as link: %d %s", rec.Code, rec.Body.String())
	}
	// The key cannot reach the regular REST API.
	if rec := do(http.MethodGet, "/api/issues", key.Key, nil); rec.Code == http.StatusOK {
		t.Fatalf("MCP-only key reached REST: %d", rec.Code)
	}
	// A plain personal token is refused in a link.
	plainPAT := mintScopedPATDirect(t, fx.UserID, []string{auth.PATScopeMCPRead}, ws)
	if rec := do(http.MethodPost, "/w/"+slug+"/mcp/k/"+plainPAT, "", rpc); rec.Code != http.StatusUnauthorized {
		t.Fatalf("plain PAT as link: %d", rec.Code)
	}
	// Revoked keys stop at once.
	if rec := do(http.MethodDelete, "/api/workspaces/"+ws+"/members/"+associate.ID+"/access/keys/"+key.ID, ownerJWT, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("revoke key: %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodPost, linkPath, "", rpc); rec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked link: %d", rec.Code)
	}
	if rec := do(http.MethodPost, "/w/"+slug+"/mcp", key.Key, rpc); rec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked key header: %d", rec.Code)
	}

	// --- OAuth connection approved by the owner on the associate's behalf.
	redirectURI := "http://127.0.0.1:54321/callback"
	rec = do(http.MethodPost, "/oauth/register", "", map[string]any{
		"client_name": "ChatGPT Test", "redirect_uris": []string{redirectURI}, "token_endpoint_auth_method": "none",
	})
	var client struct {
		ClientID string `json:"client_id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &client)
	t.Cleanup(func() {
		_, _ = testPool.Exec(ctx, `DELETE FROM mcp_oauth_client WHERE client_id = $1`, client.ClientID)
	})
	verifier := "pkce_verifier_with_high_entropy_0123456789abcdefghijklmnopqrstuvwxyz"
	sum := sha256.Sum256([]byte(verifier))
	resource := "https://api.example.test/w/" + slug + "/mcp"
	authorize := func(jwtToken, actAs string) *httptest.ResponseRecorder {
		return do(http.MethodPost, "/api/oauth/mcp/authorize", jwtToken, map[string]any{
			"client_id": client.ClientID, "redirect_uri": redirectURI,
			"code_challenge": base64.RawURLEncoding.EncodeToString(sum[:]), "code_challenge_method": "S256",
			"state": "s", "workspace_id": ws, "access": "rw", "resource": resource, "act_as_user_id": actAs,
		})
	}
	if rec := authorize(plainJWT, associate.UserID); rec.Code != http.StatusForbidden {
		t.Fatalf("member acting as associate: %d %s", rec.Code, rec.Body.String())
	}
	if rec := authorize(ownerJWT, plainUser); rec.Code != http.StatusForbidden {
		t.Fatalf("owner acting as a human: %d %s", rec.Code, rec.Body.String())
	}
	fx.Exec(t, "UPDATE member SET kind = 'associate' WHERE workspace_id = $1 AND user_id = $2", ws, plainUser)
	if rec := authorize(ownerJWT, plainUser); rec.Code != http.StatusForbidden {
		t.Fatalf("delegating a personal account after relabeling: %d", rec.Code)
	}
	rec = authorize(ownerJWT, associate.UserID)
	if rec.Code != http.StatusOK {
		t.Fatalf("owner acting as associate: %d %s", rec.Code, rec.Body.String())
	}
	var authResp struct {
		RedirectTo string `json:"redirect_to"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &authResp)
	cb, _ := url.Parse(authResp.RedirectTo)
	form := url.Values{
		"grant_type": {"authorization_code"}, "code": {cb.Query().Get("code")}, "redirect_uri": {redirectURI},
		"client_id": {client.ClientID}, "code_verifier": {verifier}, "resource": {resource},
	}
	treq := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(form.Encode()))
	treq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	trec := httptest.NewRecorder()
	router.ServeHTTP(trec, treq)
	if trec.Code != http.StatusOK {
		t.Fatalf("token exchange: %d %s", trec.Code, trec.Body.String())
	}
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	_ = json.Unmarshal(trec.Body.Bytes(), &tok)
	var grantUser, approvedBy string
	if err := testPool.QueryRow(ctx, `SELECT t.user_id::text, g.approved_by::text FROM mcp_oauth_token t JOIN mcp_oauth_grant g ON g.id = t.grant_id WHERE t.token_hash = $1`,
		auth.HashToken(tok.AccessToken)).Scan(&grantUser, &approvedBy); err != nil {
		t.Fatalf("read grant: %v", err)
	}
	if grantUser != associate.UserID || approvedBy != fx.UserID {
		t.Fatalf("grant user=%s approved_by=%s", grantUser, approvedBy)
	}

	// The connection shows on the associate's page; removing the associate ends it.
	rec = do(http.MethodGet, "/api/workspaces/"+ws+"/members/"+associate.ID+"/access", ownerJWT, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "ChatGPT Test") {
		t.Fatalf("list access: %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodDelete, "/api/workspaces/"+ws+"/members/"+associate.ID, ownerJWT, nil); rec.Code >= 300 {
		t.Fatalf("remove associate: %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodPost, "/w/"+slug+"/mcp", tok.AccessToken, rpc); rec.Code != http.StatusUnauthorized {
		t.Fatalf("connection survived removal: %d", rec.Code)
	}
}
