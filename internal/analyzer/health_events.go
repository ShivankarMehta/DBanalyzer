package analyzer

import "context"

type healthEvent struct {
	ID        int64  `json:"id"`
	CheckedAt string `json:"checked_at"`
	Message   string `json:"message"`
	Label     string `json:"label"`
}

func (s *appState) healthEvents(ctx context.Context, source string) ([]healthEvent, error) {
	query := `SELECT e.id,e.checked,e.message,COALESCE((
  SELECT COALESCE(NULLIF(json_extract(sn.meta,'$.demo.label'),''),NULLIF(json_extract(sn.meta,'$.database'),''))
  FROM source_versions sv JOIN snapshots sn ON sn.id=sv.snapshot
  WHERE sv.source=e.source ORDER BY sv.created DESC LIMIT 1
 ),'Database') FROM health_events e`
	var args []any
	if source != "" {
		query += " WHERE e.source=?"
		args = append(args, source)
	} else {
		query += ` WHERE EXISTS (
			SELECT 1 FROM source_versions sv JOIN snapshots sn ON sn.id=sv.snapshot
			WHERE sv.source=e.source AND COALESCE(json_extract(sn.meta,'$.workspace_id'),'')=?
		)`
		args = append(args, currentWorkspace(ctx).id)
	}
	rows, err := s.db.QueryContext(ctx, query+" ORDER BY e.id DESC LIMIT 50", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := []healthEvent{}
	for rows.Next() {
		var event healthEvent
		if err := rows.Scan(&event.ID, &event.CheckedAt, &event.Message, &event.Label); err != nil {
			return nil, err
		}
		events = append(events, event)
	}
	return events, rows.Err()
}
