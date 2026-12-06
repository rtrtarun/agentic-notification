package preferences

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

// PostgresTenantStore keeps tenant preferences in the tenant_preferences table (see pkg/db).
type PostgresTenantStore struct{ db DB }

// NewPostgresTenantStore returns a store over db.
func NewPostgresTenantStore(db DB) *PostgresTenantStore { return &PostgresTenantStore{db: db} }

// Put implements TenantStore. Identical preferences leave the row untouched, so a retried
// call does not even change updated_at.
func (p *PostgresTenantStore) Put(ctx context.Context, tenantID, userID string, prefs TenantPreferences) error {
	muted := prefs.MutedEventTypes
	if muted == nil {
		muted = []string{}
	}
	mutedJSON, err := json.Marshal(muted)
	if err != nil {
		return fmt.Errorf("encode muted event types: %w", err)
	}
	var start, end, zone string
	if q := prefs.QuietHours; q != nil {
		start, end, zone = q.Start, q.End, q.Timezone
	}
	_, err = p.db.ExecContext(ctx, `
		INSERT INTO tenant_preferences (tenant_id, user_id, quiet_start, quiet_end, quiet_timezone, muted_event_types, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6::jsonb, NOW())
		ON CONFLICT (tenant_id, user_id) DO UPDATE
		SET quiet_start = EXCLUDED.quiet_start, quiet_end = EXCLUDED.quiet_end,
		    quiet_timezone = EXCLUDED.quiet_timezone, muted_event_types = EXCLUDED.muted_event_types,
		    updated_at = NOW()
		WHERE (tenant_preferences.quiet_start, tenant_preferences.quiet_end,
		       tenant_preferences.quiet_timezone, tenant_preferences.muted_event_types)
		      IS DISTINCT FROM (EXCLUDED.quiet_start, EXCLUDED.quiet_end,
		       EXCLUDED.quiet_timezone, EXCLUDED.muted_event_types)`,
		tenantID, userID, start, end, zone, string(mutedJSON))
	if err != nil {
		return fmt.Errorf("upsert tenant preferences: %w", err)
	}
	return nil
}

// Get implements TenantStore.
func (p *PostgresTenantStore) Get(ctx context.Context, tenantID, userID string) (TenantPreferences, error) {
	var (
		start, end, zone string
		mutedJSON        []byte
		out              TenantPreferences
	)
	err := p.db.QueryRowContext(ctx, `
		SELECT quiet_start, quiet_end, quiet_timezone, muted_event_types, updated_at
		FROM tenant_preferences WHERE tenant_id = $1 AND user_id = $2`, tenantID, userID).
		Scan(&start, &end, &zone, &mutedJSON, &out.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return TenantPreferences{}, ErrTenantNotFound
	}
	if err != nil {
		return TenantPreferences{}, fmt.Errorf("select tenant preferences: %w", err)
	}
	if err := json.Unmarshal(mutedJSON, &out.MutedEventTypes); err != nil {
		return TenantPreferences{}, fmt.Errorf("decode muted event types: %w", err)
	}
	if out.MutedEventTypes == nil {
		out.MutedEventTypes = []string{}
	}
	if start != "" {
		out.QuietHours = &TenantQuietHours{Start: start, End: end, Timezone: zone}
	}
	return out, nil
}

// Delete implements TenantStore.
func (p *PostgresTenantStore) Delete(ctx context.Context, tenantID, userID string) error {
	if _, err := p.db.ExecContext(ctx, `DELETE FROM tenant_preferences WHERE tenant_id = $1 AND user_id = $2`, tenantID, userID); err != nil {
		return fmt.Errorf("delete tenant preferences: %w", err)
	}
	return nil
}
