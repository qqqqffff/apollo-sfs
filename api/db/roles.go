package db

import (
	"context"
	"fmt"
	"log"
	"strings"
)

// Database roles created by db/migrations/067_api_db_roles.sql.
const (
	// DefaultAPILoginRole is the non-superuser role the API services log in as.
	// It has BYPASSRLS so the bare pool keeps working for cross-user work.
	DefaultAPILoginRole = "apollo_api"
	// DefaultRLSRole is the NOBYPASSRLS role ForUser transactions switch to.
	DefaultRLSRole = "apollo_api_rls"
)

// AppDSN builds the app-database connection string from the environment.
//
// With POSTGRES_API_PASSWORD set (every deploy since migration 067) the
// service logs in as POSTGRES_API_USER (default apollo_api), a non-superuser.
// Without it, it falls back to the bootstrap POSTGRES_APP_USER — the database
// superuser — and reports legacy=true so the caller can warn loudly; that
// keeps a stack whose .env predates the change booting.
func AppDSN(getenv func(string) string) (dsn, user string, legacy bool, err error) {
	need := func(k string) string {
		v := getenv(k)
		if v == "" && err == nil {
			err = fmt.Errorf("required environment variable %s is not set", k)
		}
		return v
	}
	host := need("POSTGRES_APP_HOST")
	name := need("POSTGRES_APP_DB")
	port := getenv("POSTGRES_APP_PORT")
	if port == "" {
		port = "5432"
	}
	var password string
	if pw := getenv("POSTGRES_API_PASSWORD"); pw != "" {
		user, password = getenv("POSTGRES_API_USER"), pw
		if user == "" {
			user = DefaultAPILoginRole
		}
	} else {
		user, password, legacy = need("POSTGRES_APP_USER"), need("POSTGRES_APP_PASSWORD"), true
	}
	if err != nil {
		return "", "", false, err
	}
	dsn = fmt.Sprintf("host=%s port=%s user=%s password=%s dbname=%s sslmode=disable",
		dsnQuote(host), dsnQuote(port), dsnQuote(user), dsnQuote(password), dsnQuote(name))
	return dsn, user, legacy, nil
}

// dsnQuote quotes a libpq keyword/value for any character (spaces, quotes).
func dsnQuote(v string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(v) + "'"
}

// SetupRoles logs which role the pool runs as and turns on RLS enforcement
// for ForUser transactions. strict (the normal, non-legacy login) makes any
// problem fatal to the caller: a deploy that can't enforce RLS should not
// come up looking healthy. In legacy mode problems are only logged.
func (q *Queries) SetupRoles(ctx context.Context, service, rlsRole string, strict bool) error {
	r, err := q.CurrentRole(ctx)
	if err != nil {
		return err
	}
	if r.Superuser {
		log.Printf("%s: WARNING: connected to Postgres as %q, a SUPERUSER — row-level security is not enforced on the bare pool and a SQL bug has full database reach. Set POSTGRES_API_PASSWORD and run db/apply-migrations.sh (see db/CLAUDE.md).", service, r.User)
		if strict {
			return fmt.Errorf("login role %q is a superuser", r.User)
		}
	}
	if rlsRole == "" {
		rlsRole = DefaultRLSRole
	}
	if err := q.EnableRLSRole(ctx, rlsRole); err != nil {
		if strict {
			return fmt.Errorf("enable RLS role: %w", err)
		}
		log.Printf("%s: WARNING: row-level security is NOT enforced in ForUser transactions: %v", service, err)
		return nil
	}
	log.Printf("%s: connected to Postgres as %s (superuser=%v, bypassrls=%v); ForUser transactions run as %s with row-level security enforced",
		service, r.User, r.Superuser, r.BypassRLS, rlsRole)
	return nil
}
