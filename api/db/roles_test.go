package db

import (
	"strings"
	"testing"
)

func envMap(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestAppDSNUsesAPIRole(t *testing.T) {
	dsn, user, legacy, err := AppDSN(envMap(map[string]string{
		"POSTGRES_APP_HOST": "db-app", "POSTGRES_APP_DB": "apollo_sfs",
		"POSTGRES_APP_USER": "apollo", "POSTGRES_APP_PASSWORD": "superpw",
		"POSTGRES_API_PASSWORD": "apipw",
	}))
	if err != nil || legacy || user != DefaultAPILoginRole {
		t.Fatalf("user=%q legacy=%v err=%v", user, legacy, err)
	}
	if strings.Contains(dsn, "superpw") || !strings.Contains(dsn, "user='apollo_api'") || !strings.Contains(dsn, "port='5432'") {
		t.Errorf("dsn = %s", dsn)
	}
}

func TestAppDSNLegacyFallback(t *testing.T) {
	_, user, legacy, err := AppDSN(envMap(map[string]string{
		"POSTGRES_APP_HOST": "db-app", "POSTGRES_APP_DB": "apollo_sfs",
		"POSTGRES_APP_USER": "apollo", "POSTGRES_APP_PASSWORD": "superpw",
	}))
	if err != nil || !legacy || user != "apollo" {
		t.Fatalf("user=%q legacy=%v err=%v", user, legacy, err)
	}
	if _, _, _, err := AppDSN(envMap(map[string]string{"POSTGRES_APP_HOST": "h", "POSTGRES_APP_DB": "d"})); err == nil {
		t.Error("no credentials at all should be an error")
	}
}

func TestAppDSNQuotesValues(t *testing.T) {
	dsn, _, _, err := AppDSN(envMap(map[string]string{
		"POSTGRES_APP_HOST": "h", "POSTGRES_APP_DB": "d",
		"POSTGRES_API_USER": "custom", "POSTGRES_API_PASSWORD": `it's a \pw x=1`,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(dsn, `password='it\'s a \\pw x=1'`) || !strings.Contains(dsn, "user='custom'") {
		t.Errorf("dsn = %s", dsn)
	}
}
