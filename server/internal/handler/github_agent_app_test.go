package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func writeAgentApp(t *testing.T, dir, agentID string) {
	t.Helper()
	pemBytes, _ := generateTestRSAKeyPEM(t)
	raw, err := json.Marshal(githubAgentApp{AppID: 77, Slug: "role-app", PrivateKey: string(pemBytes), BotUserID: 4242})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, agentID+".json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func enableBotIdentityMode(t *testing.T) {
	t.Helper()
	dbfx.Exec(t, `UPDATE workspace SET settings = COALESCE(settings, '{}'::jsonb) || '{"agent_git_identity_mode":"bot"}'::jsonb WHERE id = $1`, testWorkspaceID)
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `UPDATE workspace SET settings = COALESCE(settings, '{}'::jsonb) - 'agent_git_identity_mode' WHERE id = $1`, testWorkspaceID)
	})
}

func TestRepoTokenUsesTheAgentsOwnApp(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	runtimeID := createClaimReclaimRuntime(t, context.Background(), "agent-app-token")
	withApp := dbfx.Agent(t, "agent-with-app", runtimeID)
	withoutApp := dbfx.Agent(t, "agent-without-app", runtimeID)
	dir := t.TempDir()
	t.Setenv("GITHUB_AGENT_APPS_DIR", dir)
	writeAgentApp(t, dir, withApp)
	enableBotIdentityMode(t)

	const agentInstallation = "/app/installations/808080"
	withQoderGitHubApp(t, func(w http.ResponseWriter, r *http.Request) {
		repo := []map[string]any{{"name": "app", "owner": map[string]any{"login": "acme"}}, {"name": "uncovered", "owner": map[string]any{"login": "acme"}}}
		var body struct {
			Repositories []string `json:"repositories"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if len(body.Repositories) == 1 && body.Repositories[0] == "app" {
			repo = repo[:1]
		} else {
			repo = repo[1:]
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /repos/acme/app/installation":
			writeJSON(w, http.StatusOK, map[string]any{"id": 808080})
		case "GET " + agentInstallation, "GET /app/installations/909090":
			writeJSON(w, http.StatusOK, map[string]any{"permissions": fullyGrantedInstallation})
		case "POST " + agentInstallation + "/access_tokens":
			writeJSON(w, http.StatusCreated, map[string]any{"token": "ghs_agent", "repositories": repo})
		case "POST /app/installations/909090/access_tokens":
			writeJSON(w, http.StatusCreated, map[string]any{"token": "ghs_shared", "repositories": repo})
		default:
			http.NotFound(w, r)
		}
	})

	for _, tc := range []struct{ name, agentID, repo, token string }{
		{"own App", withApp, "app", "ghs_agent"},
		{"own App does not cover the repository", withApp, "uncovered", "ghs_shared"},
		{"no own App", withoutApp, "app", "ghs_shared"},
		{"older daemon", "", "app", "ghs_shared"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := newOwnerDaemonRequest(http.MethodPost, "/api/daemon/workspaces/"+testWorkspaceID+"/github/repo-token",
				map[string]any{"repo_url": "https://github.com/acme/" + tc.repo, "agent_id": tc.agentID})
			req = withURLParam(req, "workspaceId", testWorkspaceID)
			var resp daemonGitHubRepoTokenResponse
			testutil.Call(t, testHandler.IssueDaemonGitHubRepoToken, req).Want(http.StatusOK).JSON(&resp)
			if !resp.Managed || resp.Token != tc.token || resp.Repo != tc.repo {
				t.Fatalf("response = %+v, want token %s", resp, tc.token)
			}
			ownBot := resp.BotLogin == "role-app[bot]" && resp.BotEmail == "4242+role-app[bot]@users.noreply.github.com"
			if ownBot != (tc.token == "ghs_agent") {
				t.Fatalf("bot = %q %q with token %s", resp.BotLogin, resp.BotEmail, resp.Token)
			}
		})
	}
}

func TestLoadGitHubAgentAppIgnoresBrokenFiles(t *testing.T) {
	const agentID = "11111111-1111-1111-1111-111111111111"
	dir := t.TempDir()
	t.Setenv("GITHUB_AGENT_APPS_DIR", dir)
	for _, raw := range []string{"not json", `{"app_id":1,"slug":"x"}`} {
		if err := os.WriteFile(filepath.Join(dir, agentID+".json"), []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		if app := loadGitHubAgentApp(parseUUID(agentID)); app != nil {
			t.Fatalf("%q loaded as %+v", raw, app)
		}
	}
}

// A run nobody with a linked GitHub account started is co-signed by the
// workspace owner, and a claimed agent with its own App shows that App's bot.
func TestClaimTask_ManagedBotSignsAsWorkspaceOwner(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	unreachable := httptest.NewServer(http.NotFoundHandler())
	defer unreachable.Close()
	prevBase := githubAPIBase
	githubAPIBase = unreachable.URL
	t.Cleanup(func() { githubAPIBase = prevBase })

	runtimeID := setupWorkspaceMcpClaimFixture(t, ctx, "bot-owner-signature", `{}`)
	enableBotIdentityMode(t)
	dbfx.Exec(t, `UPDATE agent_task_queue SET originator_user_id = NULL, initiator_user_id = NULL WHERE runtime_id = $1`, runtimeID)
	dbfx.Exec(t, `UPDATE "user" SET github_user_id = 5150, github_login = 'the-owner', git_name = 'The Owner' WHERE id = $1`, testUserID)
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `UPDATE "user" SET github_user_id = NULL, github_login = NULL, git_name = NULL WHERE id = $1`, testUserID)
	})
	var agentID string
	dbfx.QueryRow(t, `SELECT agent_id::text FROM agent_task_queue WHERE runtime_id = $1`, runtimeID).Scan(&agentID)
	dir := t.TempDir()
	t.Setenv("GITHUB_AGENT_APPS_DIR", dir)
	writeAgentApp(t, dir, agentID)

	code, task, raw := claimTaskForTest(t, runtimeID)
	if code != http.StatusOK || task == nil {
		t.Fatalf("claim failed: %d %s", code, raw)
	}
	if task.InitiatorGitName != "The Owner" || task.InitiatorGitEmail != "5150+the-owner@users.noreply.github.com" {
		t.Fatalf("co-author = %q <%s>, want the workspace owner", task.InitiatorGitName, task.InitiatorGitEmail)
	}
	if task.GitHubBotName != "role-app[bot]" || task.GitHubBotEmail != "4242+role-app[bot]@users.noreply.github.com" {
		t.Fatalf("bot = %q <%s>, want the agent's own App", task.GitHubBotName, task.GitHubBotEmail)
	}
}
