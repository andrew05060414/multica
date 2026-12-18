package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
)

// An invitation records the kind its invitee joins as, and accepting it
// carries that kind onto the new member row.
func TestInvitation_ExternalAIKindCarriesToMember(t *testing.T) {
	clearInvitationsForTestWorkspace(t)
	allow := &stubInvitationRateLimiter{allowed: true}
	useInvitationRateLimiters(t, InvitationRateLimiters{Actor: allow, Workspace: allow, Recipient: allow})

	email := "external-ai-" + uuid.NewString() + "@multica.ai"
	userID := dbfx.User(t, "Dot-0", email)
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM member WHERE workspace_id = $1 AND user_id = $2`, testWorkspaceID, userID)
	})

	req := newRequest("POST", "/api/workspaces/"+testWorkspaceID+"/members", CreateMemberRequest{
		Email: email, Role: "member", Kind: MemberKindExternalAI,
	})
	req = withURLParam(req, "id", testWorkspaceID)
	var inv InvitationResponse
	testutil.Call(t, testHandler.CreateInvitation, req).Want(http.StatusCreated).JSON(&inv)
	if inv.MemberKind != MemberKindExternalAI {
		t.Fatalf("invitation kind = %q, want %q", inv.MemberKind, MemberKindExternalAI)
	}

	accept := newRequest("POST", "/api/invitations/"+inv.ID+"/accept", nil)
	accept.Header.Set("X-User-ID", userID)
	accept = withURLParam(accept, "id", inv.ID)
	var member MemberWithUserResponse
	testutil.Call(t, testHandler.AcceptInvitation, accept).Want(http.StatusOK).JSON(&member)
	if member.Kind != MemberKindExternalAI {
		t.Fatalf("accepted member kind = %q, want %q", member.Kind, MemberKindExternalAI)
	}
	if member.Role != "member" {
		t.Fatalf("accepted member role = %q, want member: kind must not change the role", member.Role)
	}

	var stored string
	dbfx.QueryRow(t, `SELECT kind FROM member WHERE workspace_id = $1 AND user_id = $2`, testWorkspaceID, userID).Scan(&stored)
	if stored != MemberKindExternalAI {
		t.Fatalf("stored member kind = %q, want %q", stored, MemberKindExternalAI)
	}

	list := newRequest("GET", "/api/workspaces/"+testWorkspaceID+"/members", nil)
	list = withURLParam(list, "id", testWorkspaceID)
	var members []MemberWithUserResponse
	testutil.Call(t, testHandler.ListMembersWithUser, list).Want(http.StatusOK).JSON(&members)
	found := false
	for _, m := range members {
		if m.UserID == userID {
			found = true
			if m.Kind != MemberKindExternalAI {
				t.Fatalf("listed kind = %q, want %q", m.Kind, MemberKindExternalAI)
			}
		} else if m.Kind == "" {
			t.Fatalf("member %s listed without a kind", m.UserID)
		}
	}
	if !found {
		t.Fatal("accepted external AI member missing from member list")
	}
}

func TestCreateInvitation_DefaultsKindToHumanAndRejectsUnknownKind(t *testing.T) {
	clearInvitationsForTestWorkspace(t)
	allow := &stubInvitationRateLimiter{allowed: true}
	useInvitationRateLimiters(t, InvitationRateLimiters{Actor: allow, Workspace: allow, Recipient: allow})

	req := newRequest("POST", "/api/workspaces/"+testWorkspaceID+"/members", CreateMemberRequest{
		Email: "kind-default-" + uuid.NewString() + "@multica.ai", Role: "member",
	})
	req = withURLParam(req, "id", testWorkspaceID)
	var inv InvitationResponse
	testutil.Call(t, testHandler.CreateInvitation, req).Want(http.StatusCreated).JSON(&inv)
	if inv.MemberKind != MemberKindHuman {
		t.Fatalf("default invitation kind = %q, want %q", inv.MemberKind, MemberKindHuman)
	}

	bad := newRequest("POST", "/api/workspaces/"+testWorkspaceID+"/members", CreateMemberRequest{
		Email: "kind-bad-" + uuid.NewString() + "@multica.ai", Role: "member", Kind: "robot",
	})
	bad = withURLParam(bad, "id", testWorkspaceID)
	testutil.Call(t, testHandler.CreateInvitation, bad).Want(http.StatusBadRequest)
}

// Changing a member's kind is an admin action like changing its role: plain
// members are refused by the route, admins cannot relabel an owner, and an
// unknown kind is a 400. A kind-only change leaves the role alone.
func TestUpdateMember_KindChange(t *testing.T) {
	_, targetMemberID := createEphemeralMember(t, testWorkspaceID, "kind-target", "member")
	adminUserID, _ := createEphemeralMember(t, testWorkspaceID, "kind-admin", "admin")
	plainUserID, _ := createEphemeralMember(t, testWorkspaceID, "kind-plain", "member")
	var ownerMemberID string
	dbfx.QueryRow(t, `SELECT id FROM member WHERE workspace_id = $1 AND user_id = $2`, testWorkspaceID, testUserID).Scan(&ownerMemberID)

	router := chi.NewRouter()
	router.Route("/api/workspaces/{id}", func(r chi.Router) {
		r.Group(func(r chi.Router) {
			r.Use(middleware.RequireWorkspaceRoleFromURL(testHandler.Queries, "id", "owner", "admin"))
			r.Patch("/members/{memberId}", testHandler.UpdateMember)
		})
	})
	call := func(userID, memberID string, body map[string]any) *httptest.ResponseRecorder {
		t.Helper()
		var buf bytes.Buffer
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPatch, "/api/workspaces/"+testWorkspaceID+"/members/"+memberID, &buf)
		req.Header.Set("X-User-ID", userID)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	storedKind := func(memberID string) (kind, role string) {
		t.Helper()
		dbfx.QueryRow(t, `SELECT kind, role FROM member WHERE id = $1`, memberID).Scan(&kind, &role)
		return kind, role
	}

	if rec := call(plainUserID, targetMemberID, map[string]any{"kind": MemberKindExternalAI}); rec.Code != http.StatusForbidden {
		t.Fatalf("plain member kind change status = %d, want 403: %s", rec.Code, rec.Body.String())
	}
	if kind, _ := storedKind(targetMemberID); kind != MemberKindHuman {
		t.Fatalf("kind after refused change = %q, want human", kind)
	}

	rec := call(adminUserID, targetMemberID, map[string]any{"kind": MemberKindExternalAI})
	if rec.Code != http.StatusOK {
		t.Fatalf("admin kind change status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var resp MemberWithUserResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Kind != MemberKindExternalAI || resp.Role != "member" {
		t.Fatalf("response kind/role = %q/%q, want external_ai/member", resp.Kind, resp.Role)
	}
	if kind, role := storedKind(targetMemberID); kind != MemberKindExternalAI || role != "member" {
		t.Fatalf("stored kind/role = %q/%q, want external_ai/member", kind, role)
	}

	// Role and kind together.
	if rec := call(adminUserID, targetMemberID, map[string]any{"role": "admin", "kind": MemberKindHuman}); rec.Code != http.StatusOK {
		t.Fatalf("admin role+kind change status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if kind, role := storedKind(targetMemberID); kind != MemberKindHuman || role != "admin" {
		t.Fatalf("stored kind/role = %q/%q, want human/admin", kind, role)
	}

	for _, body := range []map[string]any{{"kind": "robot"}, {"kind": ""}, {}} {
		if rec := call(adminUserID, targetMemberID, body); rec.Code != http.StatusBadRequest {
			t.Fatalf("body %v status = %d, want 400: %s", body, rec.Code, rec.Body.String())
		}
	}

	if rec := call(adminUserID, ownerMemberID, map[string]any{"kind": MemberKindExternalAI}); rec.Code != http.StatusForbidden {
		t.Fatalf("admin relabelling owner status = %d, want 403: %s", rec.Code, rec.Body.String())
	}
	if kind, _ := storedKind(ownerMemberID); kind != MemberKindHuman {
		t.Fatalf("owner kind = %q, want human", kind)
	}
}
