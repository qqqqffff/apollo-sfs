package services

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"apollo-sfs.com/api/db"
	"apollo-sfs.com/api/models"
)

func TestFormatKeyWarning(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		until time.Time
		want  string
	}{
		{now.Add(14 * 24 * time.Hour), "API Key used expires in 336:00:00."},
		{now.Add(time.Hour + 2*time.Minute + 3*time.Second), "API Key used expires in 01:02:03."},
		{now.Add(999 * time.Millisecond), "API Key used expires in 00:00:00."},
		{now.Add(-time.Minute), "API Key used expires in 00:00:00."},
	}
	for _, tc := range cases {
		if got := FormatKeyWarning(tc.until, now); got != tc.want {
			t.Errorf("FormatKeyWarning(%v) = %q, want %q", tc.until.Sub(now), got, tc.want)
		}
	}
}

func TestSecretValidUntil(t *testing.T) {
	now := time.Now()
	at := func(d time.Duration) *time.Time { t := now.Add(d); return &t }
	day := 24 * time.Hour

	cases := []struct {
		name      string
		m         db.APIKeySecretMatch
		wantErr   error
		wantUntil *time.Time
	}{
		{"current, never rotates", db.APIKeySecretMatch{Key: &models.APIKey{}, GraceDays: 14}, nil, nil},
		{"current, not yet due", db.APIKeySecretMatch{Key: &models.APIKey{NextRotationAt: at(day)}, GraceDays: 14}, nil, nil},
		{"current, due, inside grace", db.APIKeySecretMatch{Key: &models.APIKey{NextRotationAt: at(-2 * day)}, GraceDays: 14}, nil, at(12 * day)},
		{"current, due, grace over", db.APIKeySecretMatch{Key: &models.APIKey{NextRotationAt: at(-15 * day)}, GraceDays: 14}, ErrAPIKeyRotationOverdue, nil},
		{"current, due, zero grace", db.APIKeySecretMatch{Key: &models.APIKey{NextRotationAt: at(-time.Second)}, GraceDays: 0}, ErrAPIKeyRotationOverdue, nil},
		{"retired, inside window", db.APIKeySecretMatch{Key: &models.APIKey{}, Retired: true, RetiredExpiresAt: at(3 * day)}, nil, at(3 * day)},
		{"retired, window over", db.APIKeySecretMatch{Key: &models.APIKey{}, Retired: true, RetiredExpiresAt: at(-time.Second)}, ErrAPIKeyExpired, nil},
	}
	for _, tc := range cases {
		got, err := secretValidUntil(&tc.m, now)
		if !errors.Is(err, tc.wantErr) {
			t.Errorf("%s: err = %v, want %v", tc.name, err, tc.wantErr)
			continue
		}
		switch {
		case tc.wantUntil == nil && got != nil:
			t.Errorf("%s: until = %v, want none", tc.name, got)
		case tc.wantUntil != nil && (got == nil || !got.Equal(*tc.wantUntil)):
			t.Errorf("%s: until = %v, want %v", tc.name, got, tc.wantUntil)
		}
	}
}

func TestValidateSettings(t *testing.T) {
	drive := uuid.New()
	base := func() KeySettings {
		return KeySettings{Name: " k ", Scopes: []models.APIKeyScope{{Operation: "read"}}}
	}
	s := base()
	if err := validateSettings(&s, nil); err != nil {
		t.Fatalf("valid settings rejected: %v", err)
	}
	if s.Name != "k" || s.RateLimitPerMin != DefaultRateLimitPerMin {
		t.Errorf("not normalised: name=%q rate=%d", s.Name, s.RateLimitPerMin)
	}

	s = base()
	s.RotationDays = 366
	var verr *APIKeyValidationError
	if err := validateSettings(&s, nil); !errors.As(err, &verr) {
		t.Errorf("rotation_days 366: err = %v, want validation error", err)
	}

	s = base()
	s.Scopes[0].DriveID = &drive
	if err := validateSettings(&s, map[uuid.UUID]bool{}); !errors.Is(err, ErrAPIKeyDriveAccess) {
		t.Errorf("foreign drive: err = %v, want ErrAPIKeyDriveAccess", err)
	}
	s = base()
	s.Scopes[0].DriveID = &drive
	if err := validateSettings(&s, map[uuid.UUID]bool{drive: true}); err != nil {
		t.Errorf("own drive rejected: %v", err)
	}
}

func TestScopeDriveFor(t *testing.T) {
	fast, slow := uuid.New(), uuid.New()
	scopes := []models.APIKeyScope{
		{Operation: "write", PathPrefix: "", DriveID: &slow},
		{Operation: "write", PathPrefix: "photos", DriveID: &fast},
		{Operation: "write", PathPrefix: "docs"},
		{Operation: "read", PathPrefix: "photos/raw", DriveID: &slow},
	}
	cases := []struct {
		key  string
		want *uuid.UUID
	}{
		{"photos/cat.jpg", &fast},
		{"photos/raw/cat.cr3", &fast}, // the read scope doesn't grant write
		{"notes.txt", &slow},
		{"docs/a.pdf", nil}, // most specific write scope pins nothing
	}
	for _, tc := range cases {
		got := ScopeDriveFor(scopes, "write", tc.key)
		if (got == nil) != (tc.want == nil) || (got != nil && *got != *tc.want) {
			t.Errorf("ScopeDriveFor(%q) = %v, want %v", tc.key, got, tc.want)
		}
	}
}

func TestRotationResponseWindow(t *testing.T) {
	rotated := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	until := rotated.Add(14 * 24 * time.Hour)
	r := NewRotationResponse(&RotatedKey{
		Key: &models.APIKey{RotatedAt: rotated}, PreviousPrefix: "old", PreviousValidUntil: &until, GraceDays: 14,
	})
	if !r.PreviousKey.ValidUntil.Equal(until) || r.PreviousKey.GraceSeconds != 14*24*3600 {
		t.Errorf("window = %+v", r.PreviousKey)
	}
	r = NewRotationResponse(&RotatedKey{Key: &models.APIKey{RotatedAt: rotated}, PreviousPrefix: "old"})
	if !r.PreviousKey.ValidUntil.Equal(rotated) || r.PreviousKey.GraceSeconds != 0 {
		t.Errorf("immediate window = %+v", r.PreviousKey)
	}
}

// The API key emails are rendered from email_queue's JSONB copy of their
// data, so round-trip it through JSON exactly as dispatchOne does.
func TestAPIKeyEmailsRender(t *testing.T) {
	svc, err := NewEmailService(nil, EmailConfig{
		SMTPAddr:     "postfix:587",
		MailFrom:     "noreply@example.com",
		AppName:      "Apollo SFS",
		AppURL:       "https://app.example.com",
		TemplatesDir: "../../templates",
	})
	if err != nil {
		t.Fatalf("new email service: %v", err)
	}
	now := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	later := now.Add(14 * 24 * time.Hour)
	const disableURL = "https://app.example.com/settings/api-keys?disable=abc"

	cases := []struct {
		tmpl string
		data map[string]any
		want []string
	}{
		{"api_key_rotated", svc.apiKeyRotatedData("u@example.com", APIKeyRotatedEmail{
			KeyName: "backup", NewPrefix: "NEW", OldPrefix: "OLD", RotatedAt: now, Via: "the API",
			OldValidUntil: &later, DisableURL: disableURL,
		}), []string{disableURL, "12-15-2026 09:30 UTC", "sfs_NEW_", "sfs_OLD_", "the API", "never (automatic rotation is off)"}},
		{"api_key_rotated", svc.apiKeyRotatedData("u@example.com", APIKeyRotatedEmail{
			KeyName: "backup", NewPrefix: "NEW", OldPrefix: "OLD", RotatedAt: now, Via: "the website", DisableURL: disableURL,
		}), []string{"stopped working", "immediately"}},
		{"api_key_rotation_due", svc.apiKeyRotationDueData("u@example.com", APIKeyRotationDueEmail{
			KeyName: "backup", KeyPrefix: "P", DueAt: now, StopsAt: later, Overdue: true, ManageURL: "https://app.example.com/settings/api-keys",
		}), []string{"overdue", "12-15-2026 09:30 UTC", "/api/v1/sfs/api-key/rotate"}},
		{"api_key_rate_limited", svc.apiKeyRateLimitedData("u@example.com", APIKeyRateLimitedEmail{
			KeyName: "backup", KeyPrefix: "P", LimitPerMin: 300, At: now, ManageURL: "https://app.example.com/settings/api-keys",
		}), []string{"300 requests per minute", "12-01-2026 09:30 UTC"}},
		{"api_key_weekly_usage", svc.apiKeyWeeklyUsageData("u@example.com", APIKeyWeeklyUsageEmail{
			From: now.Add(-7 * 24 * time.Hour), To: now, ManageURL: "https://app.example.com/settings/api-keys",
			Keys: []APIKeyWeeklyUsageRow{{Name: "backup", Prefix: "P", Reads: 1234, Writes: 56, Deletes: 7, Throttled: 8, Disabled: true}},
		}), []string{"backup", ">1234<", ">56<", ">7<", ">8<", "(disabled)", "11-24-2026", "never"}},
	}
	for _, tc := range cases {
		raw, err := json.Marshal(tc.data)
		if err != nil {
			t.Fatal(err)
		}
		var data map[string]any
		if err := json.Unmarshal(raw, &data); err != nil {
			t.Fatal(err)
		}
		html, err := svc.render(tc.tmpl, data)
		if err != nil {
			t.Fatalf("render %s: %v", tc.tmpl, err)
		}
		if strings.Contains(html, "<no value>") {
			t.Errorf("%s has an unfilled field:\n%s", tc.tmpl, html)
		}
		for _, w := range tc.want {
			if !strings.Contains(html, w) {
				t.Errorf("%s is missing %q", tc.tmpl, w)
			}
		}
	}
}
