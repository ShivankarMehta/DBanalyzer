package domain

// DemoSpec is the built-in demo carried on a catalog snapshot.
type DemoSpec struct {
	Label       string       `json:"label"`
	Description string       `json:"description"`
	Reports     []DemoReport `json:"reports"`
	Prompt      string       `json:"prompt"`
}

// DemoReport is one prepared report inside a demo.
type DemoReport struct {
	Label string     `json:"label"`
	Plan  ReportPlan `json:"plan"`
}
