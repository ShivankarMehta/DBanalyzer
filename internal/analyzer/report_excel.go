package analyzer

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/xuri/excelize/v2"
)

var excelCharts = map[string]excelize.ChartType{
	"column": excelize.Col, "bar": excelize.Bar, "line": excelize.Line,
	"area": excelize.Area, "pie": excelize.Pie, "doughnut": excelize.Doughnut,
	"dot": excelize.Line, "step": excelize.Line, "lollipop": excelize.Bar,
}

func reportWorkbook(report reportData) (*bytes.Buffer, error) {
	file := excelize.NewFile()
	defer file.Close()
	if err := file.SetSheetName("Sheet1", "Report"); err != nil {
		return nil, err
	}
	if err := writeReportSheet(file, "Report", report); err != nil {
		return nil, err
	}
	if err := addCommandSheet(file, reportCommand{SQL: report.SQL, Mongosh: report.Mongosh, Parameters: report.Parameters}); err != nil {
		return nil, err
	}
	return file.WriteToBuffer()
}

func dashboardWorkbook(reports []reportData) (*bytes.Buffer, error) {
	if len(reports) < 1 || len(reports) > 8 {
		return nil, errors.New("dashboard exports support one to eight reports")
	}
	file := excelize.NewFile()
	defer file.Close()
	for i, report := range reports {
		sheet := fmt.Sprintf("Report %d", i+1)
		if i == 0 {
			if err := file.SetSheetName("Sheet1", sheet); err != nil {
				return nil, err
			}
		} else if _, err := file.NewSheet(sheet); err != nil {
			return nil, err
		}
		if err := writeReportSheet(file, sheet, report); err != nil {
			return nil, err
		}
	}
	return file.WriteToBuffer()
}

func writeReportSheet(file *excelize.File, sheet string, report reportData) error {
	maxChartRows, ok := chartLimits[report.Chart]
	if !ok || len(report.Headers) < 1 || len(report.Headers) > 8 || len(report.Rows) > maxReportRows ||
		report.ChartRows < 0 || report.ChartRows > min(maxChartRows, len(report.Rows)) ||
		(report.ChartRows > 0 && len(report.Headers) != 2) {
		return errors.New("invalid report export")
	}
	for _, row := range report.Rows {
		if len(row) != len(report.Headers) {
			return errors.New("invalid report row")
		}
	}
	heading, err := file.NewStyle(&excelize.Style{
		Font: &excelize.Font{Bold: true, Color: "FFFFFF"},
		Fill: excelize.Fill{Type: "pattern", Pattern: 1, Color: []string{"22574E"}},
	})
	if err != nil {
		return err
	}
	last, err := excelize.ColumnNumberToName(len(report.Headers))
	if err != nil {
		return err
	}
	if err := file.SetCellStr(sheet, "A1", report.Title); err != nil {
		return err
	}
	note := fmt.Sprintf("%d result rows", len(report.Rows))
	if report.Limited {
		note += " (results limited)"
	}
	if report.ChartRows > 0 && report.ChartRows < len(report.Rows) {
		note += fmt.Sprintf("; chart uses the first %d", report.ChartRows)
	}
	switch report.Chart {
	case "dot", "step":
		note += "; Excel uses a line chart for this view"
	case "lollipop":
		note += "; Excel uses a bar chart for this view"
	}
	if err := file.SetCellStr(sheet, "A2", note); err != nil {
		return err
	}
	if err := file.SetColWidth(sheet, "A", last, 24); err != nil {
		return err
	}
	headers := make([]any, len(report.Headers))
	for i, header := range report.Headers {
		headers[i] = header
	}
	if err := file.SetSheetRow(sheet, "A4", &headers); err != nil {
		return err
	}
	if err := file.SetCellStyle(sheet, "A4", last+"4", heading); err != nil {
		return err
	}
	for i, row := range report.Rows {
		for j, value := range row {
			cell, err := excelize.CoordinatesToCellName(j+1, i+5)
			if err != nil {
				return err
			}
			if n, ok := value.(json.Number); ok {
				// Keep long identifiers exact in Excel's 15-digit number model.
				if !strings.ContainsAny(n.String(), ".eE") && len(strings.TrimPrefix(n.String(), "-")) > 15 {
					value = n.String()
				} else if number, ok := reportNumber(n); ok {
					value = number
				} else {
					return errors.New("invalid numeric report value")
				}
			}
			if err := file.SetCellValue(sheet, cell, value); err != nil {
				return err
			}
		}
	}
	if report.ChartRows > 0 {
		end := strconv.Itoa(4 + report.ChartRows)
		reference := "'" + sheet + "'!"
		chart := &excelize.Chart{Type: excelCharts[report.Chart],
			Title:  excelize.ChartTitle{Paragraph: []excelize.RichTextRun{{Text: report.Title}}},
			Series: []excelize.ChartSeries{{Name: reference + "$B$4", Categories: reference + "$A$5:$A$" + end, Values: reference + "$B$5:$B$" + end}},
		}
		if err := file.AddChart(sheet, "D4", chart); err != nil {
			return err
		}
	}
	return nil
}

func addCommandSheet(file *excelize.File, report reportCommand) error {
	if report.SQL != "" || report.Mongosh != "" {
		source, label, command := "Source SQL", "Read-only report query", report.SQL
		if command == "" {
			source, label, command = "Source Command", "Read-only mongosh aggregation", report.Mongosh
		}
		if _, err := file.NewSheet(source); err != nil {
			return err
		}
		if err := file.SetCellStr(source, "A1", label); err != nil {
			return err
		}
		if err := file.SetCellStr(source, "A2", command); err != nil {
			return err
		}
		if len(report.Parameters) > 0 {
			params, _ := json.Marshal(report.Parameters)
			if err := file.SetCellStr(source, "A3", "Parameters in order"); err != nil {
				return err
			}
			if err := file.SetCellStr(source, "A4", string(params)); err != nil {
				return err
			}
		}
		if err := file.SetColWidth(source, "A", "A", 110); err != nil {
			return err
		}
		sqlStyle, err := file.NewStyle(&excelize.Style{Alignment: &excelize.Alignment{WrapText: true}, Font: &excelize.Font{Family: "Consolas"}})
		if err != nil {
			return err
		}
		if err := file.SetCellStyle(source, "A2", "A2", sqlStyle); err != nil {
			return err
		}
		height := float64(min(405, max(40, (strings.Count(command, "\n")+1)*15)))
		if err := file.SetRowHeight(source, 2, height); err != nil {
			return err
		}
	}
	return nil
}
