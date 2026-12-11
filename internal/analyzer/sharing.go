package analyzer

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"net/url"
	"strconv"
	"strings"
	"time"

	qrcode "github.com/skip2/go-qrcode"
	"github.com/zalando/go-keyring"
)

const maxShareURL = 1600

type shareMailSettings struct {
	Host          string `json:"host"`
	Port          int    `json:"port"`
	Security      string `json:"security"`
	From          string `json:"from"`
	Username      string `json:"username"`
	Password      string `json:"password,omitempty"`
	PasswordSaved bool   `json:"password_saved"`
}

func loadShareMail() (shareMailSettings, error) {
	config := shareMailSettings{Port: 587, Security: "starttls"}
	raw, err := readCredential("share-smtp")
	if err != nil {
		return config, err
	}
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &config); err != nil {
			return config, errors.New("saved email settings are invalid")
		}
	}
	config.PasswordSaved = config.Password != ""
	return config, nil
}

func publicShareMail() (shareMailSettings, error) {
	config, err := loadShareMail()
	config.Password = ""
	return config, err
}

func shareMailbox(value string) bool {
	addr, err := mail.ParseAddress(value)
	return err == nil && addr.Address == value && !strings.ContainsAny(value, "\r\n")
}

func saveShareMail(config shareMailSettings) (shareMailSettings, error) {
	config.Host, config.From, config.Username = strings.TrimSpace(config.Host), strings.TrimSpace(config.From), strings.TrimSpace(config.Username)
	if config.Host == "" || len(config.Host) > 253 || strings.ContainsAny(config.Host, " \r\n\t/:") ||
		config.Port < 1 || config.Port > 65535 || !shareMailbox(config.From) ||
		(config.Security != "tls" && config.Security != "starttls") || strings.ContainsAny(config.Username, "\r\n\x00") {
		return config, errors.New("enter a valid SMTP host, port, encryption mode, and sender address")
	}
	if config.Username == "" {
		config.Password = ""
	} else if config.Password == "" {
		previous, err := loadShareMail()
		if err != nil {
			return config, err
		}
		if previous.Host == config.Host && previous.Port == config.Port && previous.Security == config.Security && previous.Username == config.Username {
			config.Password = previous.Password
		}
		if config.Password == "" {
			return config, errors.New("enter the SMTP password for this account")
		}
	}
	raw, err := json.Marshal(config)
	if err != nil {
		return config, err
	}
	if err := keyring.Set(service, "share-smtp", string(raw)); err != nil {
		return config, errors.New("could not save email settings in the OS credential store")
	}
	return publicShareMail()
}

func validateShareURL(link string) error {
	u, err := url.Parse(link)
	if err != nil || len(link) > maxShareURL || u.Hostname() == "" || u.User != nil || !strings.HasPrefix(u.Fragment, "v1.") ||
		(u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1"))) ||
		strings.ContainsAny(link, "\r\n") {
		return errors.New("use a valid generated share link within the QR size limit")
	}
	_, err = base64.RawURLEncoding.DecodeString(strings.TrimPrefix(u.Fragment, "v1."))
	if err != nil {
		return errors.New("share link contains invalid data")
	}
	return nil
}

func shareQRCode(link string) (record, error) {
	if err := validateShareURL(link); err != nil {
		return nil, err
	}
	png, err := qrcode.Encode(link, qrcode.Medium, 512)
	if err != nil {
		return nil, errors.New("could not generate a QR code for this link")
	}
	return record{"png": base64.StdEncoding.EncodeToString(png)}, nil
}

func shareEmailMessage(from, to, link string) ([]byte, error) {
	png, err := qrcode.Encode(link, qrcode.Medium, 512)
	if err != nil {
		return nil, errors.New("could not generate the QR attachment")
	}
	var out bytes.Buffer
	multi := multipart.NewWriter(&out)
	fmt.Fprintf(&out, "From: %s\r\nTo: %s\r\nSubject: Database Analyzer shared snapshot\r\nDate: %s\r\nMIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=%q\r\n\r\n", from, to, time.Now().Format(time.RFC1123Z), multi.Boundary())
	parts := []struct {
		kind, disposition string
		data              []byte
	}{
		{"text/plain; charset=UTF-8", "", []byte("Open the shared database snapshot:\r\n\r\n" + link + "\r\n")},
		{"image/png", `attachment; filename="database-share.png"`, png},
	}
	for _, part := range parts {
		header := textproto.MIMEHeader{"Content-Type": {part.kind}, "Content-Transfer-Encoding": {"base64"}}
		if part.disposition != "" {
			header.Set("Content-Disposition", part.disposition)
		}
		w, err := multi.CreatePart(header)
		if err != nil {
			return nil, err
		}
		encoded := base64.StdEncoding.EncodeToString(part.data)
		for len(encoded) > 76 {
			fmt.Fprint(w, encoded[:76], "\r\n")
			encoded = encoded[76:]
		}
		fmt.Fprint(w, encoded, "\r\n")
	}
	if err := multi.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func sendShareMail(ctx context.Context, to, link string) error {
	if !shareMailbox(to) {
		return errors.New("enter one valid recipient email address")
	}
	if err := validateShareURL(link); err != nil {
		return err
	}
	config, err := loadShareMail()
	if err != nil {
		return err
	}
	if config.Host == "" {
		return errors.New("save SMTP email settings before sending")
	}
	message, err := shareEmailMessage(config.From, to, link)
	if err != nil {
		return err
	}
	return sendSMTPMessage(ctx, config, to, message)
}

func sendSMTPMessage(ctx context.Context, config shareMailSettings, to string, message []byte) error {
	address := net.JoinHostPort(config.Host, strconv.Itoa(config.Port))
	dialer := &net.Dialer{Timeout: 8 * time.Second}
	tlsConfig := &tls.Config{ServerName: config.Host, MinVersion: tls.VersionTLS12}
	var conn net.Conn
	var err error
	if config.Security == "tls" {
		conn, err = (&tls.Dialer{NetDialer: dialer, Config: tlsConfig}).DialContext(ctx, "tcp", address)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", address)
	}
	if err != nil {
		return errors.New("could not connect to the SMTP server")
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	client, err := smtp.NewClient(conn, config.Host)
	if err != nil {
		return errors.New("SMTP server did not accept the connection")
	}
	defer client.Close()
	if config.Security == "starttls" {
		if err := client.StartTLS(tlsConfig); err != nil {
			return errors.New("SMTP STARTTLS negotiation failed")
		}
	}
	if config.Username != "" {
		if err := client.Auth(smtp.PlainAuth("", config.Username, config.Password, config.Host)); err != nil {
			return errors.New("SMTP authentication failed")
		}
	}
	if client.Mail(config.From) != nil || client.Rcpt(to) != nil {
		return errors.New("SMTP rejected the sender or recipient")
	}
	writer, err := client.Data()
	if err != nil {
		return errors.New("SMTP refused the message")
	}
	if _, err = writer.Write(message); err != nil {
		return errors.New("SMTP interrupted the transfer")
	}
	if err = writer.Close(); err != nil {
		return errors.New("SMTP did not accept the message")
	}
	return nil
}
