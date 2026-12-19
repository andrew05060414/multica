package handler

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func createAssociateForTest(t *testing.T, name string) MemberWithUserResponse {
	t.Helper()
	req := newRequest("POST", "/api/workspaces/"+testWorkspaceID+"/associates", CreateAssociateRequest{Name: name})
	req = withURLParam(req, "id", testWorkspaceID)
	var member MemberWithUserResponse
	testutil.Call(t, testHandler.CreateAssociate, req).Want(http.StatusCreated).JSON(&member)
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = testPool.Exec(ctx, `DELETE FROM personal_access_token WHERE user_id = $1`, member.UserID)
		_, _ = testPool.Exec(ctx, `DELETE FROM member WHERE user_id = $1`, member.UserID)
		_, _ = testPool.Exec(ctx, `DELETE FROM "user" WHERE id = $1`, member.UserID)
	})
	return member
}

func associateAccessRequest(method, memberID, suffix string, body any) *http.Request {
	req := newRequest(method, "/api/workspaces/"+testWorkspaceID+"/members/"+memberID+"/access"+suffix, body)
	return withURLParams(req, "id", testWorkspaceID, "memberId", memberID)
}

// An admin adds an associate without an email: the account cannot sign in,
// skips onboarding and joins as a plain member of kind associate.
func TestCreateAssociate_NoEmailNoSignIn(t *testing.T) {
	member := createAssociateForTest(t, "Dot-9")
	req := withURLParams(newRequest("PATCH", "/api/workspaces/"+testWorkspaceID+"/members/"+member.ID,
		map[string]string{"kind": "human"}), "id", testWorkspaceID, "memberId", member.ID)
	testutil.Call(t, testHandler.UpdateMember, req).Want(http.StatusBadRequest)
	if member.Kind != MemberKindAssociate || member.Role != "member" {
		t.Fatalf("got kind %q role %q, want associate member", member.Kind, member.Role)
	}
	if !IsAssociateEmail(member.Email) {
		t.Fatalf("associate email %q is not on the reserved domain", member.Email)
	}
	var onboarded bool
	dbfx.QueryRow(t, `SELECT onboarded_at IS NOT NULL FROM "user" WHERE id = $1`, member.UserID).Scan(&onboarded)
	if !onboarded {
		t.Fatal("associate account was left in onboarding")
	}
	if _, _, err := testHandler.findOrCreateUser(context.Background(), member.Email); err == nil {
		t.Fatal("sign-in path accepted an associate address")
	}

	empty := newRequest("POST", "/api/workspaces/"+testWorkspaceID+"/associates", CreateAssociateRequest{Name: "  "})
	empty = withURLParam(empty, "id", testWorkspaceID)
	testutil.Call(t, testHandler.CreateAssociate, empty).Want(http.StatusBadRequest)
}

// Access keys are MCP-only, bound to the workspace, issued by the admin, and
// stop working the moment they are revoked.
func TestAssociateAccessKeys_CreateListRevoke(t *testing.T) {
	member := createAssociateForTest(t, "Muse")

	var created CreatedAssociateAccessKeyResponse
	testutil.Call(t, testHandler.CreateAssociateAccessKey,
		associateAccessRequest("POST", member.ID, "/keys", CreateAssociateAccessKeyRequest{Name: "Muse skill", Access: "ro"}),
	).Want(http.StatusCreated).JSON(&created)
	if !strings.HasPrefix(created.Key, "mul_") {
		t.Fatalf("key %q is not a personal access token", created.Key)
	}
	if !strings.HasSuffix(created.LinkURL, "/mcp/k/"+created.Key) || !strings.HasPrefix(created.LinkURL, created.MCPURL) {
		t.Fatalf("link %q does not extend mcp url %q with the key", created.LinkURL, created.MCPURL)
	}
	if len(created.Scopes) != 1 || created.Scopes[0] != auth.PATScopeMCPRead {
		t.Fatalf("read-only key scopes = %v", created.Scopes)
	}

	var owner, ws, issuer string
	dbfx.QueryRow(t, `SELECT user_id::text, workspace_id::text, issued_by::text FROM personal_access_token WHERE id = $1`, created.ID).Scan(&owner, &ws, &issuer)
	if owner != member.UserID || ws != testWorkspaceID || issuer != testUserID {
		t.Fatalf("stored key owner=%s ws=%s issuer=%s", owner, ws, issuer)
	}

	var access AssociateAccessResponse
	testutil.Call(t, testHandler.GetAssociateAccess, associateAccessRequest("GET", member.ID, "", nil)).Want(http.StatusOK).JSON(&access)
	if len(access.Keys) != 1 || access.Keys[0].ID != created.ID || access.Keys[0].IssuedByName == "" {
		t.Fatalf("listed keys = %+v", access.Keys)
	}

	revoke := withURLParams(associateAccessRequest("DELETE", member.ID, "/keys/"+created.ID, nil), "keyId", created.ID)
	testutil.Call(t, testHandler.RevokeAssociateAccessKey, revoke).Want(http.StatusNoContent)
	if _, err := testHandler.Queries.GetPersonalAccessTokenByHash(context.Background(), auth.HashToken(created.Key)); err == nil {
		t.Fatal("revoked key still resolves")
	}
	again := withURLParams(associateAccessRequest("DELETE", member.ID, "/keys/"+created.ID, nil), "keyId", created.ID)
	testutil.Call(t, testHandler.RevokeAssociateAccessKey, again).Want(http.StatusNotFound)

	bad := associateAccessRequest("POST", member.ID, "/keys", CreateAssociateAccessKeyRequest{Access: "admin"})
	testutil.Call(t, testHandler.CreateAssociateAccessKey, bad).Want(http.StatusBadRequest)
}

// Keys are only for associates: a human member cannot be given one here.
func TestAssociateAccessKeys_RejectHumanMember(t *testing.T) {
	var humanMemberID string
	dbfx.QueryRow(t, `SELECT id::text FROM member WHERE workspace_id = $1 AND user_id = $2`, testWorkspaceID, testUserID).Scan(&humanMemberID)
	testutil.Call(t, testHandler.CreateAssociateAccessKey,
		associateAccessRequest("POST", humanMemberID, "/keys", CreateAssociateAccessKeyRequest{}),
	).Want(http.StatusBadRequest)
	testutil.Call(t, testHandler.GetAssociateAccess,
		associateAccessRequest("GET", uuid.NewString(), "", nil),
	).Want(http.StatusNotFound)
}

func TestAssociateAccessKeys_RejectRelabeledAccount(t *testing.T) {
	_, memberID := createEphemeralMember(t, testWorkspaceID, "personal", "member")
	dbfx.Exec(t, "UPDATE member SET kind = 'associate' WHERE id = $1", memberID)
	rec := testutil.Call(t, testHandler.CreateAssociateAccessKey,
		associateAccessRequest("POST", memberID, "/keys", CreateAssociateAccessKeyRequest{}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("personal account key request returned %d, want 400", rec.Code)
	}
}

// Removing an associate revokes every key it holds in that workspace.
func TestDeleteMember_AssociateRevokesKeys(t *testing.T) {
	member := createAssociateForTest(t, "Gemini")
	var created CreatedAssociateAccessKeyResponse
	testutil.Call(t, testHandler.CreateAssociateAccessKey,
		associateAccessRequest("POST", member.ID, "/keys", CreateAssociateAccessKeyRequest{}),
	).Want(http.StatusCreated).JSON(&created)

	del := newRequest("DELETE", "/api/workspaces/"+testWorkspaceID+"/members/"+member.ID, nil)
	del = withURLParams(del, "id", testWorkspaceID, "memberId", member.ID)
	testutil.Call(t, testHandler.DeleteMember, del).WantOneOf(http.StatusOK, http.StatusNoContent)
	var revoked bool
	dbfx.QueryRow(t, `SELECT revoked FROM personal_access_token WHERE id = $1`, created.ID).Scan(&revoked)
	if !revoked {
		t.Fatal("removing the associate left its access key active")
	}
}
