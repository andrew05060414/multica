package middleware

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/multica-ai/multica/server/internal/auth"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// mcpAccessLinkSegment separates the MCP endpoint from the key in an
// associate access link: /w/{slug}/mcp/k/{key}.
const mcpAccessLinkSegment = "/mcp/k/"

// MCPAccessLink serves associate access links, for MCP clients that can only
// be given a URL (no header, no OAuth). It moves the key from the path into
// the Authorization header and strips it from the path, so the regular MCP
// auth middleware and service handle the request exactly as if the client
// had sent the key as a bearer token.
//
// Only keys an admin issued for an associate (issued_by set) work this way,
// and only on the workspace the key is bound to. An ordinary personal access
// token in a URL is refused, because a URL leaks far more easily than a
// header (proxy logs, browser history, chat transcripts).
func MCPAccessLink(queries *db.Queries) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			key := strings.TrimSpace(chi.URLParam(r, "key"))
			slug := strings.TrimSpace(chi.URLParam(r, "slug"))
			if !strings.HasPrefix(key, "mul_") || slug == "" || queries == nil {
				writeError(w, http.StatusNotFound, "not found")
				return
			}
			pat, err := queries.GetPersonalAccessTokenByHash(r.Context(), auth.HashToken(key))
			if err != nil || !pat.IssuedBy.Valid || !pat.WorkspaceID.Valid {
				// Same answer for unknown, revoked and non-associate keys, so the
				// link cannot be used to probe which tokens exist.
				writeError(w, http.StatusUnauthorized, "invalid or revoked access link")
				return
			}
			ws, err := queries.GetWorkspaceBySlug(r.Context(), slug)
			if err != nil || ws.ID != pat.WorkspaceID {
				writeError(w, http.StatusUnauthorized, "invalid or revoked access link")
				return
			}

			// Work on a copy: the request logger holds the original request and
			// must keep seeing (and redacting) the original path.
			r2 := r.Clone(r.Context())
			r2.Header.Set("Authorization", "Bearer "+key)
			if i := strings.Index(r2.URL.Path, mcpAccessLinkSegment); i >= 0 {
				r2.URL.Path = r2.URL.Path[:i] + "/mcp"
				r2.URL.RawPath = ""
			}
			next.ServeHTTP(w, r2)
		})
	}
}
