package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/zalando/go-keyring"
)

type workspaceScopeKey struct{}
type workspaceScope struct {
	state *appState
	id    string
}

type localProfile struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type localWorkspace struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Owner string `json:"owner_id"`
}

type localWorkspaceDirectory struct {
	Profiles         []localProfile   `json:"profiles"`
	Workspaces       []localWorkspace `json:"workspaces"`
	Managed          bool             `json:"managed,omitempty"`
	DefaultWorkspace string           `json:"default_workspace,omitempty"`
}

type localWorkspaceRequest struct {
	Action, Name, Owner string
}

func currentWorkspace(ctx context.Context) workspaceScope {
	scope, _ := ctx.Value(workspaceScopeKey{}).(workspaceScope)
	return scope
}

func scopedSourceIdentity(ctx context.Context, input inspection) string {
	id := sourceIdentity(input)
	if scope := currentWorkspace(ctx); scope.id != "" {
		return contentID(scope.id, id)
	}
	return id
}

func (s *appState) workspaceDirectory(ctx context.Context) (localWorkspaceDirectory, error) {
	directory := localWorkspaceDirectory{Profiles: []localProfile{}, Workspaces: []localWorkspace{}}
	profiles, err := s.db.QueryContext(ctx, "SELECT id,name FROM local_profiles ORDER BY name,id")
	if err != nil {
		return directory, err
	}
	for profiles.Next() {
		var profile localProfile
		if err := profiles.Scan(&profile.ID, &profile.Name); err != nil {
			profiles.Close()
			return directory, err
		}
		directory.Profiles = append(directory.Profiles, profile)
	}
	profiles.Close()
	if err := profiles.Err(); err != nil {
		return directory, err
	}
	workspaces, err := s.db.QueryContext(ctx, "SELECT id,name,owner FROM local_workspaces ORDER BY name,id")
	if err != nil {
		return directory, err
	}
	defer workspaces.Close()
	for workspaces.Next() {
		var workspace localWorkspace
		if err := workspaces.Scan(&workspace.ID, &workspace.Name, &workspace.Owner); err != nil {
			return directory, err
		}
		directory.Workspaces = append(directory.Workspaces, workspace)
	}
	return directory, workspaces.Err()
}

func (s *appState) prepareRenderDemo(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	const owner = "2aec05cf35bc43fbb14fc311a0a8af21"
	if _, err := tx.ExecContext(ctx, `INSERT INTO local_profiles(id,name) VALUES(?,?) ON CONFLICT(id) DO NOTHING`, owner, "Demo operator"); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO local_workspaces(id,name,owner) VALUES(?,?,?) ON CONFLICT(id) DO NOTHING`, renderDemoWorkspace, "Submission demo", owner); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *appState) createWorkspaceEntry(ctx context.Context, input localWorkspaceRequest) (record, error) {
	name := strings.TrimSpace(input.Name)
	if name == "" || utf8.RuneCountInString(name) > 80 || strings.ContainsAny(name, "\r\n\x00") {
		return nil, errors.New("enter a name of up to 80 characters")
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return nil, err
	}
	id := hex.EncodeToString(random[:])
	switch input.Action {
	case "profile":
		if _, err := s.db.ExecContext(ctx, "INSERT INTO local_profiles(id,name) VALUES(?,?)", id, name); err != nil {
			return nil, errors.New("could not create profile; choose a unique name")
		}
	case "workspace":
		if _, err := s.db.ExecContext(ctx, "INSERT INTO local_workspaces(id,name,owner) VALUES(?,?,?)", id, name, input.Owner); err != nil {
			return nil, errors.New("choose an existing creator profile and a unique workspace name")
		}
	default:
		return nil, errors.New("choose a profile or workspace action")
	}
	return record{"id": id}, nil
}

func (s *appState) workspaceAIConfig(ctx context.Context, id string) (aiConfig, error) {
	var config aiConfig
	err := s.db.QueryRowContext(ctx, "SELECT provider,model FROM local_workspaces WHERE id=?", id).Scan(&config.Provider, &config.Model)
	if errors.Is(err, sql.ErrNoRows) {
		return config, errors.New("workspace was not found")
	}
	if err != nil {
		return config, err
	}
	if config.Model == "" || (localAIOnly() && config.Provider != "ollama") {
		config = aiConfig{Provider: "ollama", Model: strings.TrimSpace(os.Getenv("OLLAMA_MODEL"))}
		if config.Model == "" {
			config.Model = defaultLocalModel
		}
	}
	return config, nil
}

func workspaceCredential(id, provider string) string {
	if id == "" {
		return provider
	}
	return "workspace:" + id + ":" + provider
}

func scopedAISettings(ctx context.Context) (settingsStatus, error) {
	scope := currentWorkspace(ctx)
	if scope.id == "" {
		return publicSettings(), nil
	}
	config, err := scope.state.workspaceAIConfig(ctx, scope.id)
	if err != nil {
		return settingsStatus{}, err
	}
	result := settingsStatus{aiConfig: config, CanSave: true, SavedKeys: []string{}, LocalOnly: localAIOnly(), Workspace: true}
	if !result.LocalOnly {
		for _, provider := range []string{"openai", "anthropic", "gemini"} {
			if key, _ := readCredential(workspaceCredential(scope.id, provider)); key != "" {
				result.SavedKeys = append(result.SavedKeys, provider)
			}
		}
	}
	return result, nil
}

func saveScopedAISettings(ctx context.Context, input settingsInput) (settingsStatus, error) {
	scope := currentWorkspace(ctx)
	if scope.id == "" {
		return saveSettings(input)
	}
	if err := validateAISettings(&input); err != nil {
		return settingsStatus{}, err
	}
	if localAIOnly() && input.Provider != "ollama" {
		return settingsStatus{}, errors.New("choose Ollama while local-only mode is active")
	}
	settingsLock.Lock()
	defer settingsLock.Unlock()
	if input.Provider != "ollama" {
		account := workspaceCredential(scope.id, input.Provider)
		if input.APIKey != "" {
			if err := keyring.Set(service, account, input.APIKey); err != nil {
				return settingsStatus{}, errors.New("could not save the workspace key in the OS credential store")
			}
		} else if key, err := readCredential(account); err != nil || key == "" {
			return settingsStatus{}, errors.New("enter an API key for this workspace and provider")
		}
	}
	_, err := scope.state.db.ExecContext(ctx, "UPDATE local_workspaces SET provider=?,model=? WHERE id=?", input.Provider, input.Model, scope.id)
	if err != nil {
		return settingsStatus{}, err
	}
	return scopedAISettings(ctx)
}

func selectedCredentialsFor(ctx context.Context) (aiConfig, string, error) {
	scope := currentWorkspace(ctx)
	if scope.id == "" {
		return selectedCredentials()
	}
	config, err := scope.state.workspaceAIConfig(ctx, scope.id)
	if err != nil || config.Provider == "ollama" {
		return config, "", err
	}
	key, err := readCredential(workspaceCredential(scope.id, config.Provider))
	if err == nil && key == "" {
		err = errors.New("save an API key in this workspace's AI settings")
	}
	return config, key, err
}
