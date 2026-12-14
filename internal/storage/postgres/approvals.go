package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/adnek-com/adnek/internal/approval"
	"github.com/adnek-com/adnek/internal/authz"
)

// MCP approvals and agent proposals (pending_approvals, migration 00111) and MCP write references (mcp_writes, 00112).

const approvalCols = `id, org_id, kind, status, cred_type, cred_id, COALESCE(user_id, 0), COALESCE(service_account_id, 0),
	client_id, title, rationale, evidence, changes, destructive, result, error, COALESCE(decided_by, 0), created_at, expires_at,
	decided_at`

func scanApproval(row pgx.Row) (approval.Approval, error) {
	var a approval.Approval
	var org int32
	var cred string
	var evidence, changes, result []byte
	err := row.Scan(&a.ID, &org, &a.Kind, &a.Status, &cred, &a.CredID, &a.UserID, &a.ServiceAccountID, &a.ClientID, &a.Title,
		&a.Rationale, &evidence, &changes, &a.Destructive, &result, &a.Error, &a.DecidedBy, &a.CreatedAt, &a.ExpiresAt, &a.DecidedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return a, approval.ErrNotFound
	}
	if err != nil {
		return a, err
	}
	a.OrgID, a.CredType, a.Result = uint32(org), authz.CredType(cred), result
	if err := json.Unmarshal(evidence, &a.Evidence); err != nil {
		return a, fmt.Errorf("approval evidence: %w", err)
	}
	if err := json.Unmarshal(changes, &a.Changes); err != nil {
		return a, fmt.Errorf("approval changes: %w", err)
	}
	return a, nil
}

// CreateApproval stores a, unless its credential already has maxOpen open (unexpired) approvals: approval.ErrTooMany.
// One transaction per credential at a time (advisory lock), so parallel calls cannot pass the cap together.
func (db *DB) CreateApproval(ctx context.Context, a approval.Approval, maxOpen int) (approval.Approval, error) {
	evidence, err := json.Marshal(a.Evidence)
	if err != nil {
		return a, err
	}
	if a.Evidence == nil {
		evidence = []byte("[]")
	}
	changes, err := json.Marshal(a.Changes)
	if err != nil {
		return a, err
	}
	if a.Changes == nil {
		changes = []byte("[]")
	}
	var out approval.Approval
	err = pgx.BeginFunc(ctx, db.Pool, func(tx pgx.Tx) error {
		key := "approval:" + string(a.CredType) + ":" + strconv.FormatInt(a.CredID, 10)
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, key); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM pending_approvals
WHERE org_id = $1 AND cred_type = $2 AND cred_id = $3 AND status = 'open' AND expires_at > now()`,
			int32(a.OrgID), string(a.CredType), a.CredID).Scan(&n); err != nil {
			return err
		}
		if n >= maxOpen {
			return approval.ErrTooMany
		}
		out, err = scanApproval(tx.QueryRow(ctx, `INSERT INTO pending_approvals (id, org_id, kind, cred_type, cred_id, user_id,
	service_account_id, client_id, title, rationale, evidence, changes, destructive, expires_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14) RETURNING `+approvalCols,
			a.ID, int32(a.OrgID), a.Kind, string(a.CredType), a.CredID, nullID(a.UserID), nullID(a.ServiceAccountID), a.ClientID,
			a.Title, a.Rationale, evidence, changes, a.Destructive, a.ExpiresAt))
		return err
	})
	if err != nil && !errors.Is(err, approval.ErrTooMany) {
		return out, fmt.Errorf("create approval: %w", err)
	}
	return out, err
}

// Approval reads approval id of org.
func (db *DB) Approval(ctx context.Context, orgID uint32, id string) (approval.Approval, error) {
	a, err := scanApproval(db.Pool.QueryRow(authz.WithTenant(ctx, orgID),
		`SELECT `+approvalCols+` FROM pending_approvals WHERE org_id = $1 AND id = $2`, int32(orgID), id))
	if err != nil && !errors.Is(err, approval.ErrNotFound) {
		return a, fmt.Errorf("approval: %w", err)
	}
	return a, err
}

// ListApprovals lists org's approvals, newest first: the open ones, or all of them (at most limit).
func (db *DB) ListApprovals(ctx context.Context, orgID uint32, open bool, limit int) ([]approval.Approval, error) {
	rows, err := db.Pool.Query(authz.WithTenant(ctx, orgID), `SELECT `+approvalCols+` FROM pending_approvals
WHERE org_id = $1 AND (NOT $2 OR status = 'open') ORDER BY created_at DESC, id LIMIT $3`, int32(orgID), open, limit)
	if err != nil {
		return nil, fmt.Errorf("list approvals: %w", err)
	}
	defer rows.Close()
	var out []approval.Approval
	for rows.Next() {
		a, err := scanApproval(rows)
		if err != nil {
			return nil, fmt.Errorf("list approvals: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// DecideApproval moves an open, unexpired approval to status; approval.ErrDecided when it is not open (any more).
func (db *DB) DecideApproval(ctx context.Context, orgID uint32, id, status string, decidedBy int64) (approval.Approval, error) {
	a, err := scanApproval(db.Pool.QueryRow(authz.WithTenant(ctx, orgID), `UPDATE pending_approvals
SET status = $3, decided_by = $4, decided_at = now()
WHERE org_id = $1 AND id = $2 AND status = 'open' AND expires_at > now() RETURNING `+approvalCols,
		int32(orgID), id, status, nullID(decidedBy)))
	if errors.Is(err, approval.ErrNotFound) {
		return a, approval.ErrDecided
	}
	if err != nil {
		return a, fmt.Errorf("decide approval: %w", err)
	}
	return a, nil
}

// FinishApproval records the outcome of an approved approval.
func (db *DB) FinishApproval(ctx context.Context, orgID uint32, id, status string, result json.RawMessage, errText string) error {
	_, err := db.Pool.Exec(authz.WithTenant(ctx, orgID), `UPDATE pending_approvals SET status = $3, result = $4, error = $5
WHERE org_id = $1 AND id = $2`, int32(orgID), id, status, []byte(result), errText)
	if err != nil {
		return fmt.Errorf("finish approval: %w", err)
	}
	return nil
}

// ExpireApprovals marks org's overdue open approvals expired and returns them.
func (db *DB) ExpireApprovals(ctx context.Context, orgID uint32) ([]approval.Approval, error) {
	rows, err := db.Pool.Query(authz.WithTenant(ctx, orgID), `UPDATE pending_approvals SET status = 'expired'
WHERE org_id = $1 AND status = 'open' AND expires_at <= now() RETURNING `+approvalCols, int32(orgID))
	if err != nil {
		return nil, fmt.Errorf("expire approvals: %w", err)
	}
	defer rows.Close()
	var out []approval.Approval
	for rows.Next() {
		a, err := scanApproval(rows)
		if err != nil {
			return nil, fmt.Errorf("expire approvals: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ClaimMCPWrite records w; when the credential already used w.Ref it returns the stored row and false. Rows of the
// credential older than 7 days are removed first.
func (db *DB) ClaimMCPWrite(ctx context.Context, w approval.WriteRef) (approval.WriteRef, bool, error) {
	ctx = authz.WithTenant(ctx, w.OrgID)
	if _, err := db.Pool.Exec(ctx, `DELETE FROM mcp_writes WHERE org_id = $1 AND cred_type = $2 AND cred_id = $3
AND created_at < now() - interval '7 days'`, int32(w.OrgID), w.CredType, w.CredID); err != nil {
		return w, false, fmt.Errorf("claim mcp write: %w", err)
	}
	_, err := db.Pool.Exec(ctx, `INSERT INTO mcp_writes (org_id, cred_type, cred_id, ref, tool, args_hash) VALUES ($1, $2, $3, $4, $5, $6)`,
		int32(w.OrgID), w.CredType, w.CredID, w.Ref, w.Tool, w.ArgsHash)
	if pgErr := (*pgconn.PgError)(nil); errors.As(err, &pgErr) && pgErr.Code == "23505" {
		var old approval.WriteRef
		var result []byte
		err := db.Pool.QueryRow(ctx, `SELECT tool, args_hash, result FROM mcp_writes
WHERE org_id = $1 AND cred_type = $2 AND cred_id = $3 AND ref = $4`, int32(w.OrgID), w.CredType, w.CredID, w.Ref).
			Scan(&old.Tool, &old.ArgsHash, &result)
		if err != nil {
			return w, false, fmt.Errorf("claim mcp write: %w", err)
		}
		old.OrgID, old.CredType, old.CredID, old.Ref, old.Result = w.OrgID, w.CredType, w.CredID, w.Ref, result
		return old, false, nil
	}
	if err != nil {
		return w, false, fmt.Errorf("claim mcp write: %w", err)
	}
	return w, true, nil
}

// FinishMCPWrite stores the result of a claimed write; ReleaseMCPWrite removes the claim (the call failed and may be
// retried with the same reference).
func (db *DB) FinishMCPWrite(ctx context.Context, w approval.WriteRef) error {
	_, err := db.Pool.Exec(authz.WithTenant(ctx, w.OrgID), `UPDATE mcp_writes SET result = $5
WHERE org_id = $1 AND cred_type = $2 AND cred_id = $3 AND ref = $4`, int32(w.OrgID), w.CredType, w.CredID, w.Ref, []byte(w.Result))
	if err != nil {
		return fmt.Errorf("finish mcp write: %w", err)
	}
	return nil
}

func (db *DB) ReleaseMCPWrite(ctx context.Context, w approval.WriteRef) error {
	_, err := db.Pool.Exec(authz.WithTenant(ctx, w.OrgID), `DELETE FROM mcp_writes
WHERE org_id = $1 AND cred_type = $2 AND cred_id = $3 AND ref = $4 AND result IS NULL`, int32(w.OrgID), w.CredType, w.CredID, w.Ref)
	if err != nil {
		return fmt.Errorf("release mcp write: %w", err)
	}
	return nil
}
