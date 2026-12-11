package analyzer

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"
)

const healthInterval = 30 * time.Second

type monitorRequest struct {
	inspection
	Snapshot string `json:"snapshot_id"`
	Enabled  bool   `json:"enabled"`
}

func (s *appState) setHealthMonitor(ctx context.Context, input monitorRequest) error {
	source, err := s.workspaceSource(ctx, input.Snapshot)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !input.Enabled {
		if stop := s.monitors[source]; stop != nil {
			stop()
			delete(s.monitors, source)
		}
		return nil
	}
	actual := scaleSource(reportInput{inspection: input.inspection}).Engine
	if _, ok := healthKeys[actual]; !ok || source != scopedSourceIdentity(ctx, input.inspection) {
		return errors.New("reconnect a live database or select a scale fixture before starting monitoring")
	}
	if s.monitors[source] != nil {
		return nil
	}
	if len(s.monitors) >= 20 {
		return errors.New("stop another monitor before starting a new one")
	}
	worker, cancel := context.WithCancel(s.workerContext)
	worker = context.WithValue(worker, workspaceScopeKey{}, currentWorkspace(ctx))
	s.monitors[source] = cancel
	go s.monitorHealth(worker, source, input.inspection)
	return nil
}

func (s *appState) monitorHealth(ctx context.Context, source string, input inspection) {
	ticker := time.NewTicker(healthInterval)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		sample, err := checkHealth(ctx, input)
		if err == nil && ctx.Err() == nil {
			var recorded healthSample
			recorded, err = s.recordHealth(ctx, source, sample)
			if err == nil {
				for i, event := range recorded.Events {
					kind := "health alert"
					if strings.Contains(strings.ToLower(event), "recover") {
						kind = "health recovery"
					}
					s.routeOpsAlert(ctx, kind, source+recorded.CheckedAt.String()+fmt.Sprint(i))
				}
			}
		}
		if err != nil && ctx.Err() == nil {
			log.Print("Could not record a scheduled database health check.")
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
