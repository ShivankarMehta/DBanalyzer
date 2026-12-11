package analyzer

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"time"

	"github.com/xuri/excelize/v2"
)

const maxLargeExportRows = 10000
const maxLargeExportBytes = 16 << 20
const maxExportCellBytes = 32 << 20

type exportWriter struct {
	ctx       context.Context
	writer    io.Writer
	remaining int
}

func (w *exportWriter) Write(data []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	if len(data) > w.remaining {
		return 0, errors.New("Excel export exceeded the 16 MiB file limit")
	}
	n, err := w.writer.Write(data)
	w.remaining -= n
	return n, err
}

func (s *appState) runExportJob(ctx context.Context, entry *job, input reportInput) error {
	report, err := describeReport(input.reportPlan)
	if err != nil {
		return errors.New("the export connection is unavailable; inspect the source again")
	}
	file := excelize.NewFile(excelize.Options{TmpDir: s.dir})
	defer file.Close()
	const sheet = "Report"
	if err := file.SetSheetName("Sheet1", sheet); err != nil {
		return err
	}
	stream, err := file.NewStreamWriter(sheet)
	if err != nil {
		return err
	}
	if err := stream.SetColWidth(1, len(report.Headers), 24); err != nil {
		return err
	}
	if err := stream.SetRow("A1", []any{report.Title}); err != nil {
		return err
	}
	if err := stream.SetRow("A2", []any{"Read-only export · up to 10,000 rows"}); err != nil {
		return err
	}
	headers := make([]any, len(report.Headers))
	for i, header := range report.Headers {
		headers[i] = header
	}
	if err := stream.SetRow("A4", headers); err != nil {
		return err
	}
	n, cellBytes := 0, 0
	limited := false
	chartRows := [][]any{}
	queryCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	command, err := readReport(queryCtx, input, maxLargeExportRows, func(row []any) error {
		if n >= maxLargeExportRows {
			limited = true
			return nil
		}
		for _, value := range row {
			if value != nil {
				cellBytes += len(fmt.Sprint(value))
			}
		}
		if cellBytes > maxExportCellBytes {
			return reportValidationError("export exceeded the 32 MiB data limit; choose fewer columns")
		}
		n++
		if len(chartRows) < chartLimits[report.Chart] {
			chartRows = append(chartRows, row)
		}
		if err := stream.SetRow("A"+strconv.Itoa(4+n), row); err != nil {
			return reportValidationError("could not write the Excel report rows")
		}
		if n%500 == 0 {
			entry.Progress = analysisEvent{Phase: "export", Completed: n, Total: maxLargeExportRows}
			return s.saveJob(queryCtx, *entry, "running")
		}
		return nil
	})
	if err != nil {
		return err
	}
	if limited {
		if err := stream.SetRow("A"+strconv.Itoa(n+6), []any{"More rows were available. This export contains the first 10,000."}); err != nil {
			return err
		}
	}
	if err := stream.Flush(); err != nil {
		return err
	}
	if len(chartRows) > 0 {
		if err := validateChart(report.Chart, chartRows); err != nil {
			return err
		}
		if _, err := file.NewSheet("Chart"); err != nil {
			return err
		}
		end := strconv.Itoa(4 + len(chartRows))
		if err := file.AddChart("Chart", "A2", &excelize.Chart{
			Type:   excelCharts[report.Chart],
			Title:  excelize.ChartTitle{Paragraph: []excelize.RichTextRun{{Text: report.Title}}},
			Series: []excelize.ChartSeries{{Name: "Report!$B$4", Categories: "Report!$A$5:$A$" + end, Values: "Report!$B$5:$B$" + end}},
		}); err != nil {
			return err
		}
	}
	if err := addCommandSheet(file, command); err != nil {
		return err
	}
	path := s.workbookPath(entry.ID)
	output, err := os.OpenFile(path+".partial", os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return errors.New("could not create the Excel export file")
	}
	defer os.Remove(path + ".partial")
	// Route Excelize's ZIP writer directly to the file. Its default Write
	// implementation buffers the finished archive before copying it.
	bounded := &exportWriter{ctx: ctx, writer: output, remaining: maxLargeExportBytes}
	file.SetZipWriter(func(io.Writer) excelize.ZipWriter { return zip.NewWriter(bounded) })
	err = file.Write(io.Discard)
	closeErr := output.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err := os.Rename(path+".partial", path); err != nil {
		return errors.New("could not finalize the Excel export")
	}
	entry.Progress = analysisEvent{Phase: "done", Completed: n, Total: maxLargeExportRows, Limited: limited}
	return nil
}
