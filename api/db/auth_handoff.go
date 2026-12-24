package db

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// HashHandoffCode hashes a plaintext handoff code for storage/comparison. The
// code is 32 bytes of CSPRNG output, so an unsalted SHA-256 is enough to keep a
// database reader from replaying one (there is no low-entropy input to
// brute-force).
func HashHandoffCode(code string) []byte {
	sum := sha256.Sum256([]byte(code))
	return sum[:]
}

// CreateHandoffCode stores the hash of a freshly issued handoff code with the
// JSON identity snapshot it redeems to. The plaintext code is never stored.
func (q *Queries) CreateHandoffCode(ctx context.Context, codeHash []byte, audience string, identityJSON []byte, expiresAt time.Time) error {
	if _, err := q.db.ExecContext(ctx, `
		INSERT INTO auth_handoff_codes (code_hash, audience, identity, expires_at)
		VALUES ($1, $2, $3::jsonb, $4)
	`, codeHash, audience, string(identityJSON), expiresAt); err != nil {
		return fmt.Errorf("CreateHandoffCode: %w", err)
	}
	return nil
}

// ConsumeHandoffCode atomically verifies and consumes a handoff code and
// returns its identity snapshot. ok is false — with a nil error — when no row
// matches: wrong code, wrong audience, expired, or already redeemed. Marking
// the row consumed in the statement that reads it is what makes the code
// single-use under concurrent redeems.
func (q *Queries) ConsumeHandoffCode(ctx context.Context, codeHash []byte, audience string) (identityJSON []byte, ok bool, err error) {
	err = q.db.QueryRowContext(ctx, `
		UPDATE auth_handoff_codes
		SET consumed_at = NOW()
		WHERE code_hash = $1
		  AND audience = $2
		  AND consumed_at IS NULL
		  AND expires_at > NOW()
		RETURNING identity
	`, codeHash, audience).Scan(&identityJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("ConsumeHandoffCode: %w", err)
	}
	return identityJSON, true, nil
}

// PurgeHandoffCodes deletes codes that expired more than `grace` ago (consumed
// ones included — an expired row is useless either way). The grace keeps very
// recent rows around briefly for debugging. Returns the number deleted.
func (q *Queries) PurgeHandoffCodes(ctx context.Context, grace time.Duration) (int64, error) {
	res, err := q.db.ExecContext(ctx, `
		DELETE FROM auth_handoff_codes WHERE expires_at < $1
	`, time.Now().Add(-grace))
	if err != nil {
		return 0, fmt.Errorf("PurgeHandoffCodes: %w", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}
