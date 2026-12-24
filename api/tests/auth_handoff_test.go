package tests

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"

	"apollo-sfs.com/api/db"
	"apollo-sfs.com/api/routes/auth"
	"apollo-sfs.com/api/routes/middleware"
	"apollo-sfs.com/api/routes/services"
)

const (
	testHandoffSecret = "s3cret-for-budjit-0123456789abcdef"
	testAppURL        = "https://app.example.com"
)

// fakeHandoffStore is an in-memory services.HandoffStore with the same
// semantics as db.Queries' (atomic single-use consume, audience-bound, expiry).
type fakeHandoffStore struct {
	mu     sync.Mutex
	now    func() time.Time
	rows   map[string]*fakeHandoffRow // key: hex-ish of hash
	audits []db.AuditInput
}

type fakeHandoffRow struct {
	audience string
	identity []byte
	expires  time.Time
	consumed bool
}

func newFakeHandoffStore() *fakeHandoffStore {
	return &fakeHandoffStore{now: time.Now, rows: map[string]*fakeHandoffRow{}}
}

func (f *fakeHandoffStore) CreateHandoffCode(_ context.Context, hash []byte, aud string, identity []byte, exp time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rows[string(hash)] = &fakeHandoffRow{audience: aud, identity: identity, expires: exp}
	return nil
}

func (f *fakeHandoffStore) ConsumeHandoffCode(_ context.Context, hash []byte, aud string) ([]byte, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.rows[string(hash)]
	if !ok || r.consumed || r.audience != aud || !r.expires.After(f.now()) {
		return nil, false, nil
	}
	r.consumed = true
	return r.identity, true, nil
}

func (f *fakeHandoffStore) PurgeHandoffCodes(context.Context, time.Duration) (int64, error) {
	return 0, nil
}

func (f *fakeHandoffStore) InsertAuditLog(_ context.Context, in db.AuditInput) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.audits = append(f.audits, in)
	return nil
}

// handoffEngine wires both endpoints. `signedIn` injects an authenticated
// identity the way RequireAuth would; false mounts the real RequireAuth, which
// must refuse a request with no credentials.
func handoffEngine(t *testing.T, store *fakeHandoffStore, secrets map[string]string, signedIn bool) http.Handler {
	t.Helper()
	svc := services.NewHandoffService(store, secrets)
	h := auth.NewHandoffHandler(svc, testAppURL)

	r := gin.New()
	r.Use(sessions.SessionsMany([]string{middleware.SessionName}, cookie.NewStore([]byte("test-session-key-0123456789abcdef"))))
	if signedIn {
		r.Use(func(c *gin.Context) {
			c.Set("userID", "kc-sub-123")
			c.Set("username", "alice")
			c.Set("roles", []string{"premium", "offline_access", "uma_authorization", "default-roles-apollo-sfs-realm"})
			c.Next()
		})
	} else {
		mw := middleware.New(nil, nil, "http://keycloak:8180", "realm", "client", "secret", "example.com", true)
		r.Use(mw.RequireAuth())
	}
	r.POST("/api/v1/auth/handoff", h.Create)
	r.POST("/api/v1/auth/handoff/redeem", h.Redeem)
	return r
}

func post(t *testing.T, h http.Handler, path string, body any, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	b, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return doRequest(h, req)
}

func secretHeader() map[string]string {
	return map[string]string{"X-Handoff-Secret": testHandoffSecret}
}

func issue(t *testing.T, h http.Handler, aud string) string {
	t.Helper()
	w := post(t, h, "/api/v1/auth/handoff", map[string]string{"audience": aud}, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("create: status %d body %s", w.Code, w.Body)
	}
	var out struct{ Code string }
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || out.Code == "" {
		t.Fatalf("create: no code in %s", w.Body)
	}
	return out.Code
}

func TestHandoffCreateAndRedeemReturnsTheSignedInUser(t *testing.T) {
	store := newFakeHandoffStore()
	h := handoffEngine(t, store, map[string]string{"budjit": testHandoffSecret}, true)
	code := issue(t, h, "budjit")

	// Only the hash is at rest.
	for k := range store.rows {
		if strings.Contains(k, code) {
			t.Fatal("plaintext code found in the store")
		}
	}

	w := post(t, h, "/api/v1/auth/handoff/redeem", map[string]string{"code": code, "audience": "budjit"}, secretHeader())
	if w.Code != http.StatusOK {
		t.Fatalf("redeem: status %d body %s", w.Code, w.Body)
	}
	var got struct {
		UserID   string   `json:"user_id"`
		Username string   `json:"username"`
		Roles    []string `json:"roles"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.UserID != "kc-sub-123" || got.Username != "alice" {
		t.Fatalf("wrong identity: %+v", got)
	}
	if len(got.Roles) != 1 || got.Roles[0] != "premium" {
		t.Fatalf("Keycloak built-in roles must be dropped, got %v", got.Roles)
	}
	if strings.Contains(w.Body.String(), "token") || w.Header().Get("Set-Cookie") != "" {
		t.Fatal("redeem must return identity only — no tokens or cookies")
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q", cc)
	}
}

func TestHandoffCodeIsSingleUse(t *testing.T) {
	h := handoffEngine(t, newFakeHandoffStore(), map[string]string{"budjit": testHandoffSecret}, true)
	code := issue(t, h, "budjit")
	body := map[string]string{"code": code, "audience": "budjit"}
	if w := post(t, h, "/api/v1/auth/handoff/redeem", body, secretHeader()); w.Code != http.StatusOK {
		t.Fatalf("first redeem: %d", w.Code)
	}
	if w := post(t, h, "/api/v1/auth/handoff/redeem", body, secretHeader()); w.Code != http.StatusUnauthorized {
		t.Fatalf("second redeem should be 401, got %d", w.Code)
	}
}

func TestHandoffCodeExpires(t *testing.T) {
	store := newFakeHandoffStore()
	h := handoffEngine(t, store, map[string]string{"budjit": testHandoffSecret}, true)
	code := issue(t, h, "budjit")
	// The service stamps now+60s; move the store's clock past it.
	store.now = func() time.Time { return time.Now().Add(services.HandoffCodeTTL + time.Second) }
	w := post(t, h, "/api/v1/auth/handoff/redeem", map[string]string{"code": code, "audience": "budjit"}, secretHeader())
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expired code should be 401, got %d", w.Code)
	}
}

func TestHandoffCodeIsBoundToItsAudience(t *testing.T) {
	secrets := map[string]string{"budjit": testHandoffSecret, "other": "other-secret-0123456789abcdef0123"}
	h := handoffEngine(t, newFakeHandoffStore(), secrets, true)
	code := issue(t, h, "other")
	w := post(t, h, "/api/v1/auth/handoff/redeem", map[string]string{"code": code, "audience": "budjit"}, secretHeader())
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("code for another audience should be 401, got %d", w.Code)
	}
}

func TestHandoffRedeemRejectsMissingOrWrongSecret(t *testing.T) {
	h := handoffEngine(t, newFakeHandoffStore(), map[string]string{"budjit": testHandoffSecret}, true)
	code := issue(t, h, "budjit")
	body := map[string]string{"code": code, "audience": "budjit"}

	if w := post(t, h, "/api/v1/auth/handoff/redeem", body, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("missing secret: want 401, got %d", w.Code)
	}
	wrong := map[string]string{"X-Handoff-Secret": testHandoffSecret + "x"}
	if w := post(t, h, "/api/v1/auth/handoff/redeem", body, wrong); w.Code != http.StatusUnauthorized {
		t.Fatalf("wrong secret: want 401, got %d", w.Code)
	}
	// The failed attempts must not have burned the code.
	if w := post(t, h, "/api/v1/auth/handoff/redeem", body, secretHeader()); w.Code != http.StatusOK {
		t.Fatalf("valid redeem after failures: want 200, got %d", w.Code)
	}
}

func TestHandoffRedeemFailuresAreIndistinguishable(t *testing.T) {
	h := handoffEngine(t, newFakeHandoffStore(), map[string]string{"budjit": testHandoffSecret}, true)
	badSecret := post(t, h, "/api/v1/auth/handoff/redeem", map[string]string{"code": "x", "audience": "budjit"}, map[string]string{"X-Handoff-Secret": "nope"})
	badCode := post(t, h, "/api/v1/auth/handoff/redeem", map[string]string{"code": "nope", "audience": "budjit"}, secretHeader())
	unknownAud := post(t, h, "/api/v1/auth/handoff/redeem", map[string]string{"code": "nope", "audience": "nobody"}, secretHeader())
	for name, w := range map[string]*httptest.ResponseRecorder{"badSecret": badSecret, "badCode": badCode, "unknownAudience": unknownAud} {
		if w.Code != http.StatusUnauthorized || w.Body.String() != badSecret.Body.String() {
			t.Fatalf("%s: got %d %q — every refusal must look the same", name, w.Code, w.Body)
		}
	}
}

func TestHandoffRedeemRejectsMalformedBody(t *testing.T) {
	h := handoffEngine(t, newFakeHandoffStore(), map[string]string{"budjit": testHandoffSecret}, true)
	w := post(t, h, "/api/v1/auth/handoff/redeem", map[string]string{"audience": "budjit"}, secretHeader())
	if w.Code != http.StatusBadRequest {
		t.Fatalf("missing code: want 400, got %d", w.Code)
	}
}

func TestHandoffCreateRequiresAuthentication(t *testing.T) {
	h := handoffEngine(t, newFakeHandoffStore(), map[string]string{"budjit": testHandoffSecret}, false)
	w := post(t, h, "/api/v1/auth/handoff", map[string]string{"audience": "budjit"}, nil)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated create: want 401, got %d", w.Code)
	}
}

func TestHandoffCreateRejectsUnknownAudience(t *testing.T) {
	h := handoffEngine(t, newFakeHandoffStore(), map[string]string{"budjit": testHandoffSecret}, true)
	for _, aud := range []string{"nobody", "", "BUDJIT", "budjit "} {
		if w := post(t, h, "/api/v1/auth/handoff", map[string]string{"audience": aud}, nil); w.Code != http.StatusBadRequest {
			t.Fatalf("audience %q: want 400, got %d", aud, w.Code)
		}
	}
}

func TestHandoffCreateRejectsForeignOrigin(t *testing.T) {
	h := handoffEngine(t, newFakeHandoffStore(), map[string]string{"budjit": testHandoffSecret}, true)
	for origin, want := range map[string]int{
		"https://budjit.example.com": http.StatusForbidden, // same site, wrong origin
		"https://evil.example":       http.StatusForbidden,
		testAppURL:                   http.StatusOK,
	} {
		w := post(t, h, "/api/v1/auth/handoff", map[string]string{"audience": "budjit"}, map[string]string{"Origin": origin})
		if w.Code != want {
			t.Fatalf("Origin %q: want %d, got %d", origin, want, w.Code)
		}
	}
}

func TestHandoffDisabledWhenSecretUnset(t *testing.T) {
	h := handoffEngine(t, newFakeHandoffStore(), map[string]string{"budjit": ""}, true)
	w := post(t, h, "/api/v1/auth/handoff/redeem", map[string]string{"code": "x", "audience": "budjit"}, secretHeader())
	if w.Code != http.StatusNotFound {
		t.Fatalf("redeem with no secret configured: want 404, got %d", w.Code)
	}
	if w := post(t, h, "/api/v1/auth/handoff", map[string]string{"audience": "budjit"}, nil); w.Code != http.StatusBadRequest {
		t.Fatalf("create with no secret configured: want 400, got %d", w.Code)
	}
}

func TestHandoffIsAudited(t *testing.T) {
	store := newFakeHandoffStore()
	h := handoffEngine(t, store, map[string]string{"budjit": testHandoffSecret}, true)
	code := issue(t, h, "budjit")
	post(t, h, "/api/v1/auth/handoff/redeem", map[string]string{"code": code, "audience": "budjit"}, secretHeader())
	if len(store.audits) != 2 || store.audits[0].Action != "auth.handoff_issued" || store.audits[1].Action != "auth.handoff_redeemed" {
		t.Fatalf("audit trail = %+v", store.audits)
	}
	for _, a := range store.audits {
		if a.TargetUsername != "alice" || len(a.Details) != 0 {
			t.Fatalf("audit entry should name alice and carry no details: %+v", a)
		}
	}
}
