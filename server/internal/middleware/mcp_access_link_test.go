package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/internal/auth"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// An associate access link works only for an admin-issued key on its own
// workspace; it reaches the MCP handler as an ordinary bearer request on the
// plain MCP path, with the key gone from the URL.
func TestMCPAccessLink(t *testing.T) {
	pool := openPool(t)
	defer pool.Close()
	wsID, cleanup := setupResolverFixture(t, pool)
	defer cleanup()
	ctx := context.Background()

	var userID string
	email := "link-" + uuid.NewString() + "@example.test"
	if err := pool.QueryRow(ctx, `INSERT INTO "user" (name, email) VALUES ('Link', $1) RETURNING id`, email).Scan(&userID); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	defer pool.Exec(ctx, `DELETE FROM "user" WHERE id = $1`, userID)

	mint := func(issued bool, workspace *string) string {
		raw, err := auth.GeneratePATToken()
		if err != nil {
			t.Fatal(err)
		}
		var issuer any
		if issued {
			issuer = userID
		}
		if _, err := pool.Exec(ctx, `INSERT INTO personal_access_token (user_id, name, token_hash, token_prefix, scopes, workspace_id, issued_by)
			VALUES ($1, 'k', $2, $3, ARRAY['mcp:read'], $4, $5)`, userID, auth.HashToken(raw), raw[:12], workspace, issuer); err != nil {
			t.Fatalf("insert key: %v", err)
		}
		return raw
	}
	associateKey := mint(true, &wsID)
	plainKey := mint(false, &wsID)
	unboundKey := mint(true, nil)
	defer pool.Exec(ctx, `DELETE FROM personal_access_token WHERE user_id = $1`, userID)

	var gotAuth, gotPath string
	router := chi.NewRouter()
	router.With(MCPAccessLink(db.New(pool))).Handle("/w/{slug}/mcp/k/{key}", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotPath = r.Header.Get("Authorization"), r.URL.Path
		w.WriteHeader(http.StatusOK)
	}))
	call := func(slug, key string) int {
		gotAuth, gotPath = "", ""
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/w/"+slug+"/mcp/k/"+key, nil))
		return rec.Code
	}

	if code := call(testResolverSlug, associateKey); code != http.StatusOK {
		t.Fatalf("associate key status = %d", code)
	}
	if gotAuth != "Bearer "+associateKey || gotPath != "/w/"+testResolverSlug+"/mcp" {
		t.Fatalf("forwarded auth=%q path=%q", gotAuth, gotPath)
	}
	for name, tc := range map[string]struct{ slug, key string }{
		"plain personal token":  {testResolverSlug, plainKey},
		"key not bound to a ws": {testResolverSlug, unboundKey},
		"other workspace":       {"some-other-workspace", associateKey},
		"not a token":           {testResolverSlug, "hello"},
	} {
		if code := call(tc.slug, tc.key); code == http.StatusOK {
			t.Errorf("%s: link accepted", name)
		}
	}
}
