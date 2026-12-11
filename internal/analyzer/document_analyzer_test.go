package analyzer

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

func TestPDFDocumentChunks(t *testing.T) {
	fixture := documentFixturePDF("Document evidence")
	chunks, err := pdfDocumentChunks(t.Context(), bytes.NewReader(fixture), int64(len(fixture)))
	if err != nil || len(chunks) != 1 || chunks[0].Page != 1 || !strings.Contains(chunks[0].Text, "Document evidence") {
		t.Fatalf("unexpected PDF extraction: %+v, %v", chunks, err)
	}
}

func documentFixturePDF(text string) []byte {
	content := "BT /F1 12 Tf 20 40 Td (" + text + ") Tj ET"
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Count 1 /Kids [3 0 R] >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 300 300] /Resources << /Font << /F1 5 0 R >> >> /Contents 4 0 R >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content), content),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
	}
	var fixture bytes.Buffer
	fixture.WriteString("%PDF-1.4\n")
	offsets := []int{}
	for i, object := range objects {
		offsets = append(offsets, fixture.Len())
		fmt.Fprintf(&fixture, "%d 0 obj\n%s\nendobj\n", i+1, object)
	}
	crossReference := fixture.Len()
	fmt.Fprintf(&fixture, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, offset := range offsets {
		fmt.Fprintf(&fixture, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&fixture, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, crossReference)
	return fixture.Bytes()
}
