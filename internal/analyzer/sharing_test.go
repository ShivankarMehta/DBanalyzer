package analyzer

import (
	"bytes"
	"encoding/base64"
	"io"
	"mime"
	"mime/multipart"
	"net/mail"
	"testing"
)

func TestShareQRAndEmail(t *testing.T) {
	const link = "https://example.com/shared.html#v1.ZGF0YQ"
	qr, err := shareQRCode(link)
	if err != nil {
		t.Fatal(err)
	}
	png, err := base64.StdEncoding.DecodeString(qr["png"].(string))
	if err != nil || !bytes.HasPrefix(png, []byte("\x89PNG\r\n\x1a\n")) {
		t.Fatal("expected a QR PNG")
	}
	payload, err := shareEmailMessage("sender@example.com", "recipient@example.com", link)
	if err != nil {
		t.Fatal(err)
	}
	message, err := mail.ReadMessage(bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	_, params, err := mime.ParseMediaType(message.Header.Get("Content-Type"))
	if err != nil {
		t.Fatal(err)
	}
	parts := multipart.NewReader(message.Body, params["boundary"])
	body, err := parts.NextPart()
	if err != nil {
		t.Fatal(err)
	}
	text, err := io.ReadAll(base64.NewDecoder(base64.StdEncoding, body))
	if err != nil || !bytes.Contains(text, []byte(link)) {
		t.Fatal("email body did not contain the exact link")
	}
	attachment, err := parts.NextPart()
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(base64.NewDecoder(base64.StdEncoding, attachment))
	if err != nil || attachment.FileName() != "database-share.png" || !bytes.Equal(data, png) {
		t.Fatal("QR attachment differs from the generated image")
	}
}

func TestShareURLValidation(t *testing.T) {
	for _, link := range []string{"http://example.com/#v1.ZGF0YQ", "javascript:alert(1)", "https://example.com/#date", "https://user@example.com/#v1.ZGF0YQ"} {
		if validateShareURL(link) == nil {
			t.Errorf("accepted invalid URL %q", link)
		}
	}
}
