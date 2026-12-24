package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// githubAgentApp is one agent's own GitHub App, so its commits and pull
// requests carry its own avatar instead of the shared App's. The operator
// drops <agent id>.json files into GITHUB_AGENT_APPS_DIR; an agent without a
// file keeps using the shared App.
type githubAgentApp struct {
	AppID      int64  `json:"app_id"`
	Slug       string `json:"slug"`
	PrivateKey string `json:"private_key"`
	// BotUserID is the numeric user ID of <slug>[bot], not the App ID. GitHub
	// links a commit to the bot only through this ID in the noreply address.
	BotUserID int64 `json:"bot_user_id"`
}

func (a *githubAgentApp) identity() (botLogin, botEmail string) {
	login := a.Slug + "[bot]"
	return login, fmt.Sprintf("%d+%s@users.noreply.github.com", a.BotUserID, login)
}

// loadGitHubAgentApp returns nil when the agent has no App of its own. It
// reads the file on every call, so adding an App needs no restart.
func loadGitHubAgentApp(agentID pgtype.UUID) *githubAgentApp {
	dir := strings.TrimSpace(os.Getenv("GITHUB_AGENT_APPS_DIR"))
	if dir == "" || !agentID.Valid {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(dir, uuidToString(agentID)+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	var app githubAgentApp
	if err == nil {
		err = json.Unmarshal(raw, &app)
	}
	if err == nil && (app.AppID <= 0 || app.Slug == "" || app.PrivateKey == "" || app.BotUserID <= 0) {
		err = errors.New("incomplete App file")
	}
	if err != nil {
		slog.Warn("github agent app: unusable, using the shared App", "agent_id", uuidToString(agentID), "error", err)
		return nil
	}
	return &app
}

// issueAgentAppRepositoriesToken mints the repository token from the agent's
// own App. ok is false when the agent has none or it cannot serve these
// repositories; the caller then uses the shared App.
func (h *Handler) issueAgentAppRepositoriesToken(ctx context.Context, workspaceID, agentID, owner string, repos []string) (resp daemonGitHubRepoTokenResponse, ok bool) {
	id, err := parseStrictUUID(agentID)
	if err != nil {
		return resp, false
	}
	app := loadGitHubAgentApp(id)
	if app == nil {
		return resp, false
	}
	if _, err := h.Queries.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{ID: id, WorkspaceID: parseUUID(workspaceID)}); err != nil {
		return resp, false
	}
	token, err := app.repositoriesToken(ctx, owner, repos)
	if err != nil {
		slog.WarnContext(ctx, "github agent app: token failed, using the shared App", "agent_id", agentID, "app", app.Slug, "owner", owner, "repos", repos, "error", err)
		return resp, false
	}
	resp = daemonGitHubRepoTokenResponse{Managed: true, Token: token, Owner: owner}
	resp.BotLogin, resp.BotEmail = app.identity()
	return resp, true
}

func (a *githubAgentApp) repositoriesToken(ctx context.Context, owner string, repos []string) (string, error) {
	appJWT, err := signGitHubAppJWTFor(fmt.Sprint(a.AppID), a.PrivateKey, time.Now())
	if err != nil {
		return "", err
	}
	installationID, err := repositoryInstallationID(ctx, appJWT, owner, repos[0])
	if err != nil {
		return "", err
	}
	return createRepositoriesInstallationToken(ctx, appJWT, installationID, owner, repos, managedAgentTokenOptionalPermissions)
}

func repositoryInstallationID(ctx context.Context, appJWT, owner, repo string) (int64, error) {
	endpoint := fmt.Sprintf("%s/repos/%s/%s/installation", strings.TrimRight(githubAPIBase, "/"), owner, repo)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return 0, err
	}
	setGitHubAPIHeaders(req, appJWT)
	res, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("find installation for %s/%s: github status %d", owner, repo, res.StatusCode)
	}
	var installation struct {
		ID int64 `json:"id"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, githubAPIResponseLimit)).Decode(&installation); err != nil {
		return 0, fmt.Errorf("decode installation: %w", err)
	}
	return installation.ID, nil
}

// workspaceOwnerGitIdentity is the co-author for Managed Bot runs whose human
// has no Git identity, such as autopilots and agent-to-agent work.
func (h *Handler) workspaceOwnerGitIdentity(ctx context.Context, workspaceID pgtype.UUID) (name, email string) {
	members, err := h.Queries.ListMembers(ctx, workspaceID)
	if err != nil {
		slog.WarnContext(ctx, "load workspace owner git identity", "error", err)
		return "", ""
	}
	for _, m := range members {
		if m.Role != "owner" {
			continue
		}
		u, err := h.Queries.GetUser(ctx, m.UserID)
		if err != nil {
			continue
		}
		if name, email = effectiveUserGitIdentity(u.Name, u.GithubUserID, u.GithubLogin, u.GitName, u.GitEmail); email != "" {
			return name, email
		}
	}
	return "", ""
}
