package webserver

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bondrenai/TriageLab/internal/auth"
	"github.com/bondrenai/TriageLab/internal/coderepo"
	"github.com/bondrenai/TriageLab/internal/investigation"
)

type repositoryClient interface {
	investigation.RepositoryResolver
	Refs(context.Context, coderepo.Entry) (coderepo.Refs, error)
}

// The registry is never serialized to the client. Run users get just the
// choices needed at intake; credential references belong to administrators.
func repositoryView(entries []coderepo.Entry, admin bool) []map[string]any {
	result := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		view := map[string]any{"id": entry.ID, "repository": entry.Repository.Repository, "default_role": entry.DefaultRole, "default_enabled": entry.DefaultEnabled}
		if admin {
			view["include"], view["exclude"] = entry.Include, entry.Exclude
			view["has_token"], view["token_env"], view["secret_name"] = entry.Token != "", entry.TokenEnv, entry.SecretName
		}
		result = append(result, view)
	}
	return result
}

func (s *Server) repositoryRoute(w http.ResponseWriter, r *http.Request) {
	root := filepath.Join(s.directory, ".repos")
	rest := strings.TrimPrefix(r.URL.Path, "/api/repositories")
	actor := actorFrom(r.Context())
	if r.Method == http.MethodGet {
		entries, err := coderepo.Load(root)
		if err != nil {
			fail(w, 500, "Could not read the repository registry")
			return
		}
		if rest == "" {
			jsonResponse(w, 200, map[string]any{"repositories": repositoryView(entries, actor.Role.AtLeast(auth.RoleAdmin))})
			return
		}
		if rest == "/configmap" && actor.Role.AtLeast(auth.RoleAdmin) {
			allowlist, err := coderepo.AllowlistJSON(entries)
			if err != nil {
				fail(w, 500, "Could not render the repository allowlist ConfigMap")
				return
			}
			jsonResponse(w, 200, map[string]any{
				"apiVersion": "v1",
				"kind":       "ConfigMap",
				"metadata": map[string]any{
					"name":        coderepo.DefaultConfigMapName,
					"namespace":   s.config.Namespace,
					"annotations": map[string]string{"triagelab.bondren.ai/managed-by": "triagelab"},
				},
				"data": map[string]string{
					coderepo.DefaultConfigMapKey: string(allowlist),
				},
			})
			return
		}
		parts := strings.Split(strings.TrimPrefix(rest, "/"), "/")
		if len(parts) == 2 && parts[1] == "refs" {
			for _, entry := range entries {
				if entry.ID != parts[0] {
					continue
				}
				refs, err := s.repoClient.Refs(r.Context(), entry)
				if err != nil {
					fail(w, http.StatusBadGateway, "Could not list GitHub refs. Check repository access or enter a ref directly.")
					return
				}
				jsonResponse(w, 200, refs)
				return
			}
		}
		fail(w, 404, "Repository not found")
		return
	}

	create := rest == "" && r.Method == http.MethodPost
	id := strings.TrimPrefix(rest, "/")
	if !create && (id == "" || strings.Contains(id, "/") || r.Method != http.MethodPut && r.Method != http.MethodDelete) {
		fail(w, 405, "Method not allowed")
		return
	}
	var input struct {
		coderepo.Repository
		Token      string `json:"token"`
		ClearToken bool   `json:"clear_token"`
	}
	if r.Method != http.MethodDelete {
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
		d.DisallowUnknownFields()
		if d.Decode(&input) != nil || d.Decode(new(any)) != io.EOF || input.ID != "" || input.Token != "" && (input.ClearToken || input.TokenEnv != "") {
			fail(w, 400, "Invalid repository configuration")
			return
		}
	}
	s.repoMu.Lock()
	defer s.repoMu.Unlock()
	entries, err := coderepo.Load(root)
	if err != nil {
		fail(w, 500, "Could not read the repository registry")
		return
	}
	at := slices.IndexFunc(entries, func(e coderepo.Entry) bool { return e.ID == id })
	if !create && at < 0 {
		fail(w, 404, "Repository not found")
		return
	}
	switch {
	case create:
		id, err = coderepo.NewID()
		if err != nil {
			fail(w, 500, "Could not create repository identifier")
			return
		}
		input.ID = id
		entries = append(entries, coderepo.Entry{Repository: input.Repository, Token: input.Token})
	case r.Method == http.MethodDelete:
		entries = slices.Delete(entries, at, at+1)
	default:
		if entries[at].Repository.Repository != input.Repository.Repository {
			fail(w, 400, "Register a new entry to change the repository name")
			return
		}
		input.ID = id
		token := input.Token
		if token == "" && !input.ClearToken && input.TokenEnv == "" {
			token = entries[at].Token
		}
		entries[at] = coderepo.Entry{Repository: input.Repository, Token: token}
	}
	if err := coderepo.ValidateEntries(entries); err != nil {
		fail(w, 400, err.Error())
		return
	}
	if err := coderepo.Save(root, entries); err != nil {
		fail(w, 500, "Could not save the repository registry")
		return
	}
	syncWarning := ""
	if s.resourceWrites && s.deployments != nil {
		if allowlist, err := coderepo.AllowlistJSON(entries); err == nil {
			if err := s.deployments.SyncConfigMap(r.Context(), coderepo.DefaultConfigMapName, map[string]string{
				coderepo.DefaultConfigMapKey: string(allowlist),
			}); err != nil {
				syncWarning = "Saved locally, but could not sync ConfigMap " + coderepo.DefaultConfigMapName + " in Kubernetes."
			}
		}
	}
	s.addSecret(input.Token)
	s.recordAudit(actor, "repository.configure", id, "ok", r.Method)
	resp := map[string]any{"repositories": repositoryView(entries, true)}
	if syncWarning != "" {
		resp["sync_warning"] = syncWarning
	}
	jsonResponse(w, 200, resp)
}
