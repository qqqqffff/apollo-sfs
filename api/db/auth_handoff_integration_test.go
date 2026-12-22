package db

import (
	"context"
	"testing"
	"time"
)

// TestIntegrationHandoffCodes pins the SQL behind the sign-in handoff: a code
// redeems once, only for its audience, only before it expires, and the
// plaintext is never stored. Skips without APOLLO_TEST_PG (see integrationDB).
func TestIntegrationHandoffCodes(t *testing.T) {
	q, pool := integrationDB(t)
	ctx := context.Background()
	identity := []byte(`{"user_id":"sub-1","username":"alice","roles":["premium"]}`)

	hash := HashHandoffCode("code-one")
	if err := q.CreateHandoffCode(ctx, hash, "budjit", identity, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}

	// Wrong audience neither redeems nor burns the code.
	if _, ok, err := q.ConsumeHandoffCode(ctx, hash, "other"); err != nil || ok {
		t.Fatalf("wrong audience: ok=%v err=%v", ok, err)
	}
	// Wrong code.
	if _, ok, _ := q.ConsumeHandoffCode(ctx, HashHandoffCode("nope"), "budjit"); ok {
		t.Fatal("unknown code redeemed")
	}
	got, ok, err := q.ConsumeHandoffCode(ctx, hash, "budjit")
	if err != nil || !ok {
		t.Fatalf("first redeem: ok=%v err=%v", ok, err)
	}
	if string(got) == "" {
		t.Fatal("no identity returned")
	}
	if _, ok, _ := q.ConsumeHandoffCode(ctx, hash, "budjit"); ok {
		t.Fatal("code redeemed twice")
	}

	// Expired.
	exp := HashHandoffCode("code-two")
	if err := q.CreateHandoffCode(ctx, exp, "budjit", identity, time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := q.ConsumeHandoffCode(ctx, exp, "budjit"); ok {
		t.Fatal("expired code redeemed")
	}

	// Concurrent redeems of one code: exactly one wins.
	race := HashHandoffCode("code-three")
	if err := q.CreateHandoffCode(ctx, race, "budjit", identity, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	wins := make(chan bool, 8)
	for i := 0; i < 8; i++ {
		go func() {
			_, ok, _ := q.ConsumeHandoffCode(ctx, race, "budjit")
			wins <- ok
		}()
	}
	n := 0
	for i := 0; i < 8; i++ {
		if <-wins {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d concurrent redeems succeeded, want exactly 1", n)
	}

	// Purge removes rows expired longer than the grace, keeps live ones.
	if _, err := q.PurgeHandoffCodes(ctx, 0); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := pool.QueryRow(`SELECT COUNT(*) FROM auth_handoff_codes`).Scan(&left); err != nil {
		t.Fatal(err)
	}
	if left != 2 { // code-one and code-three: unexpired (consumed) rows stay until they expire
		t.Fatalf("after purge %d rows remain, want 2", left)
	}
}
