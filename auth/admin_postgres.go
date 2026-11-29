package auth

import "context"

// CountUsers implements AdminStore: the total number of registered users.
func (p *PostgresStore) CountUsers(ctx context.Context) (int, error) {
	var n int
	err := p.pool.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&n)
	return n, err
}

// UserSignupsByDay implements AdminStore: users created per UTC day, oldest first.
func (p *PostgresStore) UserSignupsByDay(ctx context.Context) ([]DayCount, error) {
	rows, err := p.pool.Query(ctx,
		`SELECT date_trunc('day', created_at AT TIME ZONE 'UTC') AS day, count(*)
		 FROM users GROUP BY day ORDER BY day`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DayCount{}
	for rows.Next() {
		var d DayCount
		if err := rows.Scan(&d.Day, &d.Count); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// ListTeamBriefs implements AdminStore: one brief per team.
func (p *PostgresStore) ListTeamBriefs(ctx context.Context) ([]TeamBrief, error) {
	rows, err := p.pool.Query(ctx,
		`SELECT id, name, personal FROM teams ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TeamBrief{}
	for rows.Next() {
		var t TeamBrief
		if err := rows.Scan(&t.ID, &t.Name, &t.Personal); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// Both stores satisfy AdminStore.
var (
	_ AdminStore = (*MemoryStore)(nil)
	_ AdminStore = (*PostgresStore)(nil)
)
