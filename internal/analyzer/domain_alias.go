package analyzer

import "database-analyzer/internal/domain"

// The names below are this service's spelling of internal/domain.
// They are aliases, not copies.

type record = domain.Record
type object = domain.Object
type catalog = domain.Catalog
type connection = domain.Connection
type inspection = domain.Inspection
type demoSpec = domain.DemoSpec
type demoReport = domain.DemoReport
type reportPlan = domain.ReportPlan
type reportFilter = domain.ReportFilter
type engineCapability = domain.EngineCapability

func newObject(name, kind string) object { return domain.NewObject(name, kind) }

func validReportName(name string) bool { return domain.ValidReportName(name) }
