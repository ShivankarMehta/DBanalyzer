package domain

// Record is one field, key, or index entry inside a catalog object.
type Record map[string]any

// Object is one table, view, collection, or other catalog entry.
type Object struct {
	Name        string   `json:"name"`
	Kind        string   `json:"kind"`
	Namespace   string   `json:"namespace,omitempty"`
	Description string   `json:"description,omitempty"`
	Partial     bool     `json:"partial,omitempty"`
	Fields      []Record `json:"fields"`
	References  []Record `json:"references"`
	Indexes     []Record `json:"indexes"`
	Constraints []Record `json:"constraints,omitempty"`
	SampleCount *int     `json:"sample_count,omitempty"`
	Validator   any      `json:"validator,omitempty"`
}

// NewObject returns an object with empty field, reference, and index lists.
func NewObject(name, kind string) Object {
	return Object{Name: name, Kind: kind, Fields: []Record{}, References: []Record{}, Indexes: []Record{}}
}

// Catalog is one inspected schema snapshot.
type Catalog struct {
	ConnectorID string    `json:"connector_id,omitempty"`
	WorkspaceID string    `json:"workspace_id,omitempty"`
	SourceID    string    `json:"source_id,omitempty"`
	SnapshotID  string    `json:"snapshot_id,omitempty"`
	Engine      string    `json:"engine"`
	Database    string    `json:"database"`
	Objects     []Object  `json:"objects"`
	Demo        *DemoSpec `json:"demo,omitempty"`
	DemoID      string    `json:"demo_id,omitempty"`
}

// EngineID is the connector, demo, or engine that selects capability policy.
func (c Catalog) EngineID(fallback string) string {
	if c.ConnectorID != "" {
		return c.ConnectorID
	}
	if c.DemoID != "" {
		return c.DemoID
	}
	if c.Engine != "" {
		return c.Engine
	}
	return fallback
}

// Connection is the address and credentials for one inspection.
// Field names match the connection form.
type Connection struct {
	Path      string `json:"path,omitempty"`
	Host      string `json:"host,omitempty"`
	Database  string `json:"database,omitempty"`
	Namespace string `json:"namespace,omitempty"`
	User      string `json:"user,omitempty"`
	Password  string `json:"password,omitempty"`
	URI       string `json:"uri,omitempty"`
	Port      string `json:"port,omitempty"`
	TLS       *bool  `json:"tls,omitempty"`
	Sample    bool   `json:"sample,omitempty"`
}

// UseTLS reports whether the connection verifies TLS. A nil setting means verify.
func (c Connection) UseTLS() bool { return c.TLS == nil || *c.TLS }

// Inspection is a request to read one database's catalog.
type Inspection struct {
	Engine      string
	Config      Connection
	ConnectorID string `json:"connector_id,omitempty"`
}

// AsInspection returns this inspection. Request types embed Inspection, and the
// hosted decoder uses the promoted method to reach that embedded value.
func (in *Inspection) AsInspection() *Inspection { return in }
