package analyzer

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

func validAccountDisplayName(name string) bool {
	return name != "" && utf8.ValidString(name) && utf8.RuneCountInString(name) <= 80 &&
		strings.IndexFunc(name, unicode.IsControl) == -1
}

func (s *appState) accountProfile(ctx context.Context, username string, account hostedAccount) (record, error) {
	publicUsername := strings.TrimPrefix(username, "email/")
	displayName := publicUsername
	err := s.db.QueryRowContext(ctx, "SELECT display_name FROM hosted_profile_settings WHERE username=?", username).Scan(&displayName)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, errors.New("could not load your profile")
	}
	accountType := account.Type
	if accountType == "" {
		accountType = "individual"
	}
	return record{"mode": "hosted", "username": publicUsername, "display_name": displayName,
		"type": accountType, "organization": account.Organization}, nil
}

func (s *appState) saveAccountDisplayName(ctx context.Context, username, name string) error {
	name = strings.TrimSpace(name)
	if !validAccountDisplayName(name) {
		return errors.New("enter a display name of up to 80 characters")
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO hosted_profile_settings(username,display_name)
		VALUES(?,?) ON CONFLICT(username) DO UPDATE SET display_name=excluded.display_name`, username, name)
	if err != nil {
		return errors.New("could not save your profile")
	}
	return nil
}
