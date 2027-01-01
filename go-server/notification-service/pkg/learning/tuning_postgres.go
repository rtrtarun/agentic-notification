package learning

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// PostgresAdjustments keeps adjustments in the learning_adjustments table (see pkg/db).
type PostgresAdjustments struct{ db DB }

// NewPostgresAdjustments wraps a database handle.
func NewPostgresAdjustments(db DB) *PostgresAdjustments { return &PostgresAdjustments{db: db} }

// ScopeKey is the unique key of an adjustment's scope: lower-cased source, event type and repository.
func ScopeKey(source, eventType, repository string) string {
	return strings.ToLower(source) + "\x1f" + strings.ToLower(eventType) + "\x1f" + strings.ToLower(repository)
}

const adjustmentColumns = `id, source, event_type, repository, delta, status, evidence, impact, version, created_at, updated_at, resolved_by, resolved_at`

// Save implements AdjustmentRepository.
func (p *PostgresAdjustments) Save(ctx context.Context, a Adjustment) error {
	evidence, err := json.Marshal(a.Evidence)
	if err != nil {
		return err
	}
	impact, err := json.Marshal(a.Impact)
	if err != nil {
		return err
	}
	_, err = p.db.ExecContext(ctx, `
		INSERT INTO learning_adjustments (id, scope_key, source, event_type, repository, delta, status, evidence, impact, version, created_at, updated_at, resolved_by, resolved_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)
		ON CONFLICT (id) DO UPDATE SET delta = EXCLUDED.delta, status = EXCLUDED.status, evidence = EXCLUDED.evidence, impact = EXCLUDED.impact,
			version = EXCLUDED.version, updated_at = EXCLUDED.updated_at, resolved_by = EXCLUDED.resolved_by, resolved_at = EXCLUDED.resolved_at`,
		a.ID, ScopeKey(a.Source, a.EventType, a.Repository), a.Source, a.EventType, a.Repository, a.Delta, a.Status, string(evidence), string(impact),
		a.Version, a.CreatedAt, a.UpdatedAt, a.ResolvedBy, a.ResolvedAt)
	return err
}

// Get implements AdjustmentRepository.
func (p *PostgresAdjustments) Get(ctx context.Context, id string) (Adjustment, error) {
	row := p.db.QueryRowContext(ctx, `SELECT `+adjustmentColumns+` FROM learning_adjustments WHERE id = $1 AND tenant_id = 'default'`, id)
	a, err := scanAdjustment(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Adjustment{}, ErrAdjustmentNotFound
	}
	return a, err
}

// List implements AdjustmentRepository.
func (p *PostgresAdjustments) List(ctx context.Context, status string) ([]Adjustment, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT `+adjustmentColumns+` FROM learning_adjustments
		WHERE tenant_id = 'default' AND ($1 = '' OR status = $1) ORDER BY updated_at DESC, id ASC LIMIT 500`, status)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Adjustment
	for rows.Next() {
		a, err := scanAdjustment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// MaxVersion implements AdjustmentRepository.
func (p *PostgresAdjustments) MaxVersion(ctx context.Context) (int, error) {
	var v int
	err := p.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM learning_adjustments WHERE tenant_id = 'default'`).Scan(&v)
	return v, err
}

// TenantScopeKey is the unique key of an app adjustment's scope: "t", the tenant id and the console
// key of its source and event type, joined by the record separator \x1e. The console's keys are built from
// a lower-cased source, event type and repository joined by \x1f, and a source never contains \x1e, so
// an app key can never equal one of them.
func TenantScopeKey(tenantID, source, eventType string) string {
	return "t\x1e" + tenantID + "\x1e" + ScopeKey(source, eventType, "")
}

// TenantAdjustmentID is the id of an app adjustment: "ta-" and the first 24 hex characters of
// SHA-256(tenantID, NUL, source, NUL, eventType) with the source and event type lower-cased. Console ids
// are 16 hex characters and never start with "ta-", so the upserts on id never meet an app row.
func TenantAdjustmentID(tenantID, source, eventType string) string {
	sum := sha256.Sum256([]byte(tenantID + "\x00" + strings.ToLower(source) + "\x00" + strings.ToLower(eventType)))
	return tenantIDPrefix + hex.EncodeToString(sum[:])[:tenantIDHexLen]
}

const (
	tenantIDPrefix = "ta-"
	tenantIDHexLen = 24

	tenantAdjustmentColumns = adjustmentColumns + `, tenant_id, origin, claimed_evidence`
)

// SaveTenant implements TenantAdjustmentRepository. The row is written with the tenant, the origin
// "app" and the app's claimed evidence; the counted evidence column stays empty for app rows.
func (p *PostgresAdjustments) SaveTenant(ctx context.Context, a Adjustment) error {
	if a.TenantID == "" {
		return errors.New("save tenant adjustment: tenant id is required")
	}
	claimed, err := json.Marshal(a.ClaimedEvidence)
	if err != nil {
		return fmt.Errorf("save tenant adjustment: %w", err)
	}
	impact, err := json.Marshal(a.Impact)
	if err != nil {
		return fmt.Errorf("save tenant adjustment: %w", err)
	}
	_, err = p.db.ExecContext(ctx, `
		INSERT INTO learning_adjustments (id, scope_key, source, event_type, repository, delta, status, evidence, impact, version, created_at, updated_at, resolved_by, resolved_at, tenant_id, origin, claimed_evidence)
		VALUES ($1,$2,$3,$4,'',$5,$6,'{}',$7,$8,$9,$10,$11,$12,$13,'app',$14)
		ON CONFLICT (id) DO UPDATE SET delta = EXCLUDED.delta, status = EXCLUDED.status, impact = EXCLUDED.impact, version = EXCLUDED.version,
			updated_at = EXCLUDED.updated_at, resolved_by = EXCLUDED.resolved_by, resolved_at = EXCLUDED.resolved_at, claimed_evidence = EXCLUDED.claimed_evidence
		WHERE learning_adjustments.tenant_id = EXCLUDED.tenant_id AND learning_adjustments.origin = 'app'`,
		a.ID, TenantScopeKey(a.TenantID, a.Source, a.EventType), a.Source, a.EventType, a.Delta, a.Status, string(impact),
		a.Version, a.CreatedAt, a.UpdatedAt, a.ResolvedBy, a.ResolvedAt, a.TenantID, string(claimed))
	if err != nil {
		return fmt.Errorf("save tenant adjustment: %w", err)
	}
	return nil
}

// SaveTenantIf implements TenantAdjustmentRepository. The update (or the insert, when prev is empty)
// is conditional in SQL, so of two writers that read the same status only one changes the row.
func (p *PostgresAdjustments) SaveTenantIf(ctx context.Context, a Adjustment, prev string) error {
	if a.TenantID == "" {
		return errors.New("save tenant adjustment: tenant id is required")
	}
	claimed, err := json.Marshal(a.ClaimedEvidence)
	if err != nil {
		return fmt.Errorf("save tenant adjustment: %w", err)
	}
	impact, err := json.Marshal(a.Impact)
	if err != nil {
		return fmt.Errorf("save tenant adjustment: %w", err)
	}
	var res sql.Result
	if prev == "" {
		res, err = p.db.ExecContext(ctx, `
			INSERT INTO learning_adjustments (id, scope_key, source, event_type, repository, delta, status, evidence, impact, version, created_at, updated_at, resolved_by, resolved_at, tenant_id, origin, claimed_evidence)
			VALUES ($1,$2,$3,$4,'',$5,$6,'{}',$7,$8,$9,$10,$11,$12,$13,'app',$14)
			ON CONFLICT DO NOTHING`,
			a.ID, TenantScopeKey(a.TenantID, a.Source, a.EventType), a.Source, a.EventType, a.Delta, a.Status, string(impact),
			a.Version, a.CreatedAt, a.UpdatedAt, a.ResolvedBy, a.ResolvedAt, a.TenantID, string(claimed))
	} else {
		res, err = p.db.ExecContext(ctx, `
			UPDATE learning_adjustments SET delta = $2, status = $3, impact = $4, version = $5, updated_at = $6,
				resolved_by = $7, resolved_at = $8, claimed_evidence = $9
			WHERE id = $1 AND tenant_id = $10 AND origin = 'app' AND status = $11`,
			a.ID, a.Delta, a.Status, string(impact), a.Version, a.UpdatedAt, a.ResolvedBy, a.ResolvedAt, string(claimed), a.TenantID, prev)
	}
	if err != nil {
		return fmt.Errorf("save tenant adjustment: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return fmt.Errorf("save tenant adjustment: %w", err)
	} else if n == 0 {
		return ErrWrongState
	}
	return nil
}

// GetTenant implements TenantAdjustmentRepository.
func (p *PostgresAdjustments) GetTenant(ctx context.Context, tenantID, id string) (Adjustment, error) {
	row := p.db.QueryRowContext(ctx, `SELECT `+tenantAdjustmentColumns+` FROM learning_adjustments
		WHERE id = $1 AND tenant_id = $2 AND origin = 'app' AND $2 <> 'default'`, id, tenantID)
	a, err := scanTenantAdjustment(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Adjustment{}, ErrAdjustmentNotFound
	}
	if err != nil {
		return Adjustment{}, fmt.Errorf("get tenant adjustment: %w", err)
	}
	return a, nil
}

// ListTenant implements TenantAdjustmentRepository.
func (p *PostgresAdjustments) ListTenant(ctx context.Context, tenantID, status string) ([]Adjustment, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT `+tenantAdjustmentColumns+` FROM learning_adjustments
		WHERE tenant_id = $1 AND origin = 'app' AND $1 <> 'default' AND ($2 = '' OR status = $2)
		ORDER BY updated_at DESC, id ASC LIMIT $3`, tenantID, status, maxAdjustmentsListed)
	if err != nil {
		return nil, fmt.Errorf("list tenant adjustments: %w", err)
	}
	return scanTenantAdjustments(rows)
}

// MaxVersionTenant implements TenantAdjustmentRepository.
func (p *PostgresAdjustments) MaxVersionTenant(ctx context.Context, tenantID string) (int, error) {
	var v int
	err := p.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM learning_adjustments
		WHERE tenant_id = $1 AND origin = 'app' AND $1 <> 'default'`, tenantID).Scan(&v)
	if err != nil {
		return 0, fmt.Errorf("read tenant adjustment version: %w", err)
	}
	return v, nil
}

// ListActiveApp implements TenantAdjustmentRepository. It reads every tenant's active app
// adjustments, by design: the result only feeds the in-memory snapshot.
func (p *PostgresAdjustments) ListActiveApp(ctx context.Context) ([]Adjustment, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT `+tenantAdjustmentColumns+` FROM learning_adjustments
		WHERE origin = 'app' AND tenant_id <> 'default' AND status = 'active' ORDER BY tenant_id, updated_at DESC, id ASC`)
	if err != nil {
		return nil, fmt.Errorf("list active app adjustments: %w", err)
	}
	return scanTenantAdjustments(rows)
}

func scanTenantAdjustments(rows *sql.Rows) ([]Adjustment, error) {
	defer rows.Close()
	var out []Adjustment
	for rows.Next() {
		a, err := scanTenantAdjustment(rows)
		if err != nil {
			return nil, fmt.Errorf("scan tenant adjustment: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

type rowScanner interface{ Scan(dest ...any) error }

func scanAdjustment(r rowScanner) (Adjustment, error) { return scanAdjustmentRow(r, false) }

func scanTenantAdjustment(r rowScanner) (Adjustment, error) { return scanAdjustmentRow(r, true) }

func scanAdjustmentRow(r rowScanner, withTenant bool) (Adjustment, error) {
	var (
		a                Adjustment
		evidence, impact []byte
		claimed          []byte
		resolved         sql.NullTime
	)
	dest := []any{&a.ID, &a.Source, &a.EventType, &a.Repository, &a.Delta, &a.Status, &evidence, &impact, &a.Version, &a.CreatedAt, &a.UpdatedAt, &a.ResolvedBy, &resolved}
	if withTenant {
		dest = append(dest, &a.TenantID, &a.Origin, &claimed)
	}
	if err := r.Scan(dest...); err != nil {
		return Adjustment{}, err
	}
	if withTenant {
		if err := json.Unmarshal(claimed, &a.ClaimedEvidence); err != nil {
			return Adjustment{}, err
		}
	}
	if err := json.Unmarshal(evidence, &a.Evidence); err != nil {
		return Adjustment{}, err
	}
	if err := json.Unmarshal(impact, &a.Impact); err != nil {
		return Adjustment{}, err
	}
	if resolved.Valid {
		t := resolved.Time
		a.ResolvedAt = &t
	}
	return a, nil
}

// PostgresRuns keeps the run log in the learning_runs table. A partial unique index allows one running run at a time.
type PostgresRuns struct{ db DB }

// NewPostgresRuns wraps a database handle.
func NewPostgresRuns(db DB) *PostgresRuns { return &PostgresRuns{db: db} }

// Start implements RunRepository.
func (p *PostgresRuns) Start(ctx context.Context, r Run, staleBefore time.Time) error {
	if _, err := p.db.ExecContext(ctx, `UPDATE learning_runs SET status = 'failed', finished_at = $2, error = $3
		WHERE status = 'running' AND started_at < $1`, staleBefore, r.StartedAt, abandonedRun); err != nil {
		return err
	}
	res, err := p.db.ExecContext(ctx, `INSERT INTO learning_runs (id, status, started_at) VALUES ($1, 'running', $2)
		ON CONFLICT (status) WHERE status = 'running' DO NOTHING`, r.ID, r.StartedAt)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return ErrRunInProgress
	}
	return nil
}

// Finish implements RunRepository.
func (p *PostgresRuns) Finish(ctx context.Context, r Run) error {
	_, err := p.db.ExecContext(ctx, `UPDATE learning_runs SET status = $2, finished_at = $3, feedback_read = $4, events_read = $5, proposals_made = $6, error = $7
		WHERE id = $1`, r.ID, r.Status, r.FinishedAt, r.FeedbackRead, r.EventsRead, r.ProposalsMade, r.Error)
	return err
}

// List implements RunRepository.
func (p *PostgresRuns) List(ctx context.Context, limit int) ([]Run, error) {
	if limit <= 0 || limit > 200 {
		limit = 20
	}
	rows, err := p.db.QueryContext(ctx, `SELECT id, status, started_at, finished_at, feedback_read, events_read, proposals_made, error
		FROM learning_runs ORDER BY started_at DESC, id ASC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Run
	for rows.Next() {
		var (
			r        Run
			finished sql.NullTime
		)
		if err := rows.Scan(&r.ID, &r.Status, &r.StartedAt, &finished, &r.FeedbackRead, &r.EventsRead, &r.ProposalsMade, &r.Error); err != nil {
			return nil, err
		}
		if finished.Valid {
			t := finished.Time
			r.FinishedAt = &t
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
