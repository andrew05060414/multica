package handler

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/logger"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Associates are AI assistants outside Multica (ChatGPT, Grok, Gemini...) that
// are members of a workspace. The endpoints here let an owner or admin give an
// associate a fixed identity without anyone signing in as it:
//
//   - POST /workspaces/{id}/associates adds one with no email or password.
//   - Access keys: MCP-only, workspace-bound personal access tokens owned by
//     the associate's account. A client sends one as a Bearer header, or, if
//     it can only take a URL, in the path of its own MCP address.
//   - OAuth connections an admin approved on the associate's behalf (see
//     mcpoauth act_as_user_id) are listed and revoked here too.

// AssociateEmailDomain is the reserved domain of accounts created for
// associates. .invalid can never receive mail, so no sign-in code reaches it.
const AssociateEmailDomain = auth.AssociateEmailDomain

// ErrAssociateSignIn is returned when someone tries to sign in as an associate.
const ErrAssociateSignIn = "associates sign in with an access key or an admin-approved connection, not by email"

// IsAssociateEmail reports whether email belongs to an account created for an
// associate, which never signs in.
func IsAssociateEmail(email string) bool {
	return auth.IsAssociateEmail(email)
}

type CreateAssociateRequest struct {
	Name string `json:"name"`
}

// CreateAssociate adds an associate to the workspace as a member with role
// member, backed by a new account that cannot sign in.
// POST /api/workspaces/{id}/associates
func (h *Handler) CreateAssociate(w http.ResponseWriter, r *http.Request) {
	workspaceID := workspaceIDFromURL(r, "id")
	requester, ok := h.workspaceMember(w, r, workspaceID)
	if !ok {
		return
	}
	var req CreateAssociateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	if len([]rune(name)) > 80 {
		writeError(w, http.StatusBadRequest, "name is too long")
		return
	}

	memberLimit, err := h.memberLimitFor(r.Context(), requester.WorkspaceID, "member", false)
	if err != nil {
		if writeLimitReached(w, err) {
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to add associate")
		return
	}

	suffix := make([]byte, 8)
	if _, err := rand.Read(suffix); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to add associate")
		return
	}
	email := "associate-" + hex.EncodeToString(suffix) + "@" + AssociateEmailDomain

	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to add associate")
		return
	}
	defer tx.Rollback(r.Context())
	qtx := h.Queries.WithTx(tx)
	if err := memberLimit.lock(r.Context(), qtx); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to add associate")
		return
	}
	limitAdmission, err := memberLimit.admit(r.Context(), qtx)
	if err != nil {
		_ = tx.Rollback(r.Context())
		if isLimitReached(err) {
			limitAdmission.record(r.Context())
			writeLimitReached(w, err)
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to add associate")
		return
	}
	user, err := qtx.CreateAssociateUser(r.Context(), db.CreateAssociateUserParams{Name: name, Email: email})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to add associate")
		return
	}
	// The workspace layout sends an account that never finished onboarding
	// back to the questionnaire; an associate never sees it.
	if _, err := qtx.MarkUserOnboarded(r.Context(), user.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to add associate")
		return
	}
	member, err := qtx.CreateMember(r.Context(), db.CreateMemberParams{
		WorkspaceID: requester.WorkspaceID,
		UserID:      user.ID,
		Role:        "member",
		Kind:        MemberKindAssociate,
	})
	if err != nil {
		if isNotFound(err) {
			writeErrorCode(w, http.StatusConflict, workspaceDeletionPendingCode, workspaceDeletionPendingMessage)
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to add associate")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to add associate")
		return
	}
	limitAdmission.record(r.Context())

	wsID := uuidToString(member.WorkspaceID)
	memberResp := h.memberWithUserResponse(member, user)
	slog.Info("associate added", append(logger.RequestAttrs(r), "workspace_id", wsID, "user_id", uuidToString(user.ID))...)
	h.publish(protocol.EventMemberAdded, wsID, "member", requestUserID(r), map[string]any{"member": memberResp})
	writeJSON(w, http.StatusCreated, memberResp)
}

type AssociateAccessKeyResponse struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	TokenPrefix  string   `json:"token_prefix"`
	Scopes       []string `json:"scopes"`
	IssuedByName string   `json:"issued_by_name"`
	CreatedAt    string   `json:"created_at"`
	LastUsedAt   *string  `json:"last_used_at"`
}

type AssociateConnectionResponse struct {
	ID             string   `json:"id"`
	ClientName     string   `json:"client_name"`
	Scopes         []string `json:"scopes"`
	ApprovedByName string   `json:"approved_by_name"`
	CreatedAt      string   `json:"created_at"`
	LastUsedAt     *string  `json:"last_used_at"`
}

type AssociateAccessResponse struct {
	Keys        []AssociateAccessKeyResponse  `json:"keys"`
	Connections []AssociateConnectionResponse `json:"connections"`
}

type CreatedAssociateAccessKeyResponse struct {
	AssociateAccessKeyResponse
	// Key is shown once and never stored in the clear.
	Key string `json:"key"`
	// MCPURL is the workspace MCP address; send Key as a Bearer token to it.
	MCPURL string `json:"mcp_url"`
	// LinkURL carries Key in its path, for clients that only take a URL.
	LinkURL string `json:"link_url"`
}

type CreateAssociateAccessKeyRequest struct {
	Name string `json:"name"`
	// Access is "rw" (default) or "ro".
	Access string `json:"access"`
}

// associateTarget loads the member in the URL and checks it is an associate
// of the requester's workspace.
func (h *Handler) associateTarget(w http.ResponseWriter, r *http.Request) (db.Member, bool) {
	workspaceID := workspaceIDFromURL(r, "id")
	requester, ok := h.workspaceMember(w, r, workspaceID)
	if !ok {
		return db.Member{}, false
	}
	memberUUID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "memberId"), "member id")
	if !ok {
		return db.Member{}, false
	}
	target, err := h.Queries.GetMember(r.Context(), memberUUID)
	if err != nil || uuidToString(target.WorkspaceID) != uuidToString(requester.WorkspaceID) {
		writeError(w, http.StatusNotFound, "member not found")
		return db.Member{}, false
	}
	if target.Kind != MemberKindAssociate {
		writeError(w, http.StatusBadRequest, "access keys and approved connections are only for associates")
		return db.Member{}, false
	}
	account, err := h.Queries.GetUser(r.Context(), target.UserID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to verify associate account")
		return db.Member{}, false
	}
	if !auth.IsAssociateEmail(account.Email) {
		writeError(w, http.StatusBadRequest, "only dedicated associate accounts allow delegated access")
		return db.Member{}, false
	}
	return target, true
}

// GetAssociateAccess lists an associate's access keys and approved
// connections in this workspace.
// GET /api/workspaces/{id}/members/{memberId}/access
func (h *Handler) GetAssociateAccess(w http.ResponseWriter, r *http.Request) {
	target, ok := h.associateTarget(w, r)
	if !ok {
		return
	}
	keys, err := h.Queries.ListAssociateAccessKeys(r.Context(), db.ListAssociateAccessKeysParams{
		UserID:      target.UserID,
		WorkspaceID: target.WorkspaceID,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list access")
		return
	}
	grants, err := h.Queries.ListActiveMCPOAuthGrantsByUserInWorkspace(r.Context(), db.ListActiveMCPOAuthGrantsByUserInWorkspaceParams{
		UserID:      target.UserID,
		WorkspaceID: target.WorkspaceID,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list access")
		return
	}
	resp := AssociateAccessResponse{
		Keys:        make([]AssociateAccessKeyResponse, 0, len(keys)),
		Connections: make([]AssociateConnectionResponse, 0, len(grants)),
	}
	for _, k := range keys {
		resp.Keys = append(resp.Keys, AssociateAccessKeyResponse{
			ID:           uuidToString(k.ID),
			Name:         k.Name,
			TokenPrefix:  k.TokenPrefix,
			Scopes:       auth.EffectivePATScopes(k.Scopes),
			IssuedByName: k.IssuedByName,
			CreatedAt:    timestampToString(k.CreatedAt),
			LastUsedAt:   timestampToPtr(k.LastUsedAt),
		})
	}
	for _, g := range grants {
		resp.Connections = append(resp.Connections, AssociateConnectionResponse{
			ID:             uuidToString(g.ID),
			ClientName:     g.ClientName,
			Scopes:         g.Scopes,
			ApprovedByName: g.ApprovedByName,
			CreatedAt:      timestampToString(g.CreatedAt),
			LastUsedAt:     timestampToPtr(g.LastUsedAt),
		})
	}
	writeJSON(w, http.StatusOK, resp)
}

// CreateAssociateAccessKey mints an access key for an associate. The raw key
// is returned once, with both ways to use it.
// POST /api/workspaces/{id}/members/{memberId}/access/keys
func (h *Handler) CreateAssociateAccessKey(w http.ResponseWriter, r *http.Request) {
	target, ok := h.associateTarget(w, r)
	if !ok {
		return
	}
	var req CreateAssociateAccessKeyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = "MCP key"
	}
	if len([]rune(name)) > 80 {
		writeError(w, http.StatusBadRequest, "name is too long")
		return
	}
	var scopes []string
	switch strings.TrimSpace(req.Access) {
	case "", "rw":
		scopes = []string{auth.PATScopeMCPRead, auth.PATScopeMCPWrite}
	case "ro":
		scopes = []string{auth.PATScopeMCPRead}
	default:
		writeError(w, http.StatusBadRequest, "access must be 'rw' or 'ro'")
		return
	}
	ws, err := h.Queries.GetWorkspace(r.Context(), target.WorkspaceID)
	if err != nil {
		writeError(w, http.StatusNotFound, "workspace not found")
		return
	}

	rawKey, err := auth.GeneratePATToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to generate key")
		return
	}
	prefix := rawKey
	if len(prefix) > 12 {
		prefix = prefix[:12]
	}
	issuer := parseUUID(requestUserID(r))
	key, err := h.Queries.CreateAssociateAccessKey(r.Context(), db.CreateAssociateAccessKeyParams{
		UserID:      target.UserID,
		Name:        name,
		TokenHash:   auth.HashToken(rawKey),
		TokenPrefix: prefix,
		Scopes:      scopes,
		WorkspaceID: target.WorkspaceID,
		IssuedBy:    issuer,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create key")
		return
	}
	issuerName := ""
	if u, err := h.Queries.GetUser(r.Context(), issuer); err == nil {
		issuerName = u.Name
	}
	slog.Info("associate access key created", append(logger.RequestAttrs(r),
		"workspace_id", uuidToString(target.WorkspaceID),
		"associate_user_id", uuidToString(target.UserID),
		"key_prefix", prefix)...)

	base := strings.TrimRight(h.cfg.PublicURL, "/") + "/w/" + ws.Slug + "/mcp"
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, CreatedAssociateAccessKeyResponse{
		AssociateAccessKeyResponse: AssociateAccessKeyResponse{
			ID:           uuidToString(key.ID),
			Name:         key.Name,
			TokenPrefix:  key.TokenPrefix,
			Scopes:       auth.EffectivePATScopes(key.Scopes),
			IssuedByName: issuerName,
			CreatedAt:    timestampToString(key.CreatedAt),
		},
		Key:     rawKey,
		MCPURL:  base,
		LinkURL: base + "/k/" + rawKey,
	})
}

// RevokeAssociateAccessKey revokes one of an associate's access keys.
// DELETE /api/workspaces/{id}/members/{memberId}/access/keys/{keyId}
func (h *Handler) RevokeAssociateAccessKey(w http.ResponseWriter, r *http.Request) {
	target, ok := h.associateTarget(w, r)
	if !ok {
		return
	}
	keyID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "keyId"), "key id")
	if !ok {
		return
	}
	hash, err := h.Queries.RevokeAssociateAccessKey(r.Context(), db.RevokeAssociateAccessKeyParams{
		ID:          keyID,
		UserID:      target.UserID,
		WorkspaceID: target.WorkspaceID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "key not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to revoke key")
		return
	}
	// Drop the cached lookup so the key stops working now, not at TTL.
	h.PATCache.Invalidate(r.Context(), hash)
	w.WriteHeader(http.StatusNoContent)
}

// RevokeAssociateConnection revokes an OAuth connection of an associate and
// every token issued under it.
// DELETE /api/workspaces/{id}/members/{memberId}/access/connections/{grantId}
func (h *Handler) RevokeAssociateConnection(w http.ResponseWriter, r *http.Request) {
	target, ok := h.associateTarget(w, r)
	if !ok {
		return
	}
	grantID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "grantId"), "connection id")
	if !ok {
		return
	}
	revoked, err := h.Queries.RevokeMCPOAuthGrantInWorkspace(r.Context(), db.RevokeMCPOAuthGrantInWorkspaceParams{
		ID:          grantID,
		UserID:      target.UserID,
		WorkspaceID: target.WorkspaceID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "connection not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to revoke connection")
		return
	}
	if err := h.Queries.RevokeMCPOAuthTokensByGrant(r.Context(), revoked); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to revoke connection")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// revokeAssociateAccess revokes every key and connection an associate holds
// in a workspace it is leaving, so adding it back later starts with none.
func (h *Handler) revokeAssociateAccess(r *http.Request, workspaceID, userID pgtype.UUID) {
	hashes, err := h.Queries.RevokeAssociateAccessKeysForMember(r.Context(), db.RevokeAssociateAccessKeysForMemberParams{
		UserID:      userID,
		WorkspaceID: workspaceID,
	})
	if err != nil {
		slog.Warn("revoke associate keys failed", append(logger.RequestAttrs(r), "error", err)...)
	}
	for _, hash := range hashes {
		h.PATCache.Invalidate(r.Context(), hash)
	}
	grants, err := h.Queries.RevokeMCPOAuthGrantsForMemberInWorkspace(r.Context(), db.RevokeMCPOAuthGrantsForMemberInWorkspaceParams{
		UserID:      userID,
		WorkspaceID: workspaceID,
	})
	if err != nil {
		slog.Warn("revoke associate connections failed", append(logger.RequestAttrs(r), "error", err)...)
	}
	for _, g := range grants {
		if err := h.Queries.RevokeMCPOAuthTokensByGrant(r.Context(), g); err != nil {
			slog.Warn("revoke associate connection tokens failed", append(logger.RequestAttrs(r), "error", err)...)
		}
	}
}
