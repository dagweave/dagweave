package store

import (
	"context"
	"crypto/rand"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// Where one dagweave login stands. Spent is an approval the CLI has already collected.
const (
	DeviceAuthPending   = "pending"
	DeviceAuthApproved  = "approved"
	DeviceAuthDenied    = "denied"
	DeviceAuthNoAccount = "no_account"
	DeviceAuthSpent     = "spent"
)

// DeviceAuth is one dagweave login in flight, in the shape of RFC 8628. Only the
// device code's hash is kept, because the device code is what collects the machine.
type DeviceAuth struct {
	DeviceCodeHash string
	UserCode       string
	MachineName    string
	Status         string
	UserID         string
	TeamID         string
	CreatedAt      time.Time
	ExpiresAt      time.Time
}

// Expired reports whether the flow has run out of time, whatever its status.
func (d DeviceAuth) Expired(now time.Time) bool {
	return !now.Before(d.ExpiresAt)
}

// DeviceAuthStore keeps dagweave login flows. The connector store carries it, so it needs no wiring of its own.
type DeviceAuthStore interface {
	// CreateDeviceAuth starts a flow and returns the plaintext device code and user code.
	CreateDeviceAuth(machineName string, ttl time.Duration) (deviceCode, userCode string, err error)
	// DeviceAuthByUserCode reads a flow by the code a person typed. ErrNotFound if there is none.
	DeviceAuthByUserCode(userCode string) (DeviceAuth, error)
	// DecideDeviceAuth moves a pending, unexpired flow to status for userID in teamID. ErrNotFound for anything else, so a decision lands once.
	DecideDeviceAuth(userCode, status, userID, teamID string) error
	// ClaimDeviceAuth reads a flow by its device code hash, and spends it in the same step when it is approved and unexpired. ErrNotFound if there is none.
	ClaimDeviceAuth(deviceCodeHash string) (DeviceAuth, error)
}

// userCodeAlphabet has no vowels, so a code never spells a word, and nothing that reads like a digit.
const userCodeAlphabet = "BCDFGHJKLMNPQRSTVWXZ"

// UserCodeLength is eight letters from twenty, about 2.5e10 codes, against a throttled guesser and a ten minute window.
const UserCodeLength = 8

func newUserCode() (string, error) {
	b := make([]byte, UserCodeLength)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	// 256 is not a multiple of 20, and the bias this leaves is a fraction of a percent.
	for i := range b {
		b[i] = userCodeAlphabet[int(b[i])%len(userCodeAlphabet)]
	}
	return string(b), nil
}

func newDeviceAuth(machineName string, ttl time.Duration) (DeviceAuth, string, error) {
	code, err := newEnrollmentToken()
	if err != nil {
		return DeviceAuth{}, "", err
	}
	user, err := newUserCode()
	if err != nil {
		return DeviceAuth{}, "", err
	}
	now := time.Now()
	return DeviceAuth{
		DeviceCodeHash: HashToken(code),
		UserCode:       user,
		MachineName:    machineName,
		Status:         DeviceAuthPending,
		CreatedAt:      now,
		ExpiresAt:      now.Add(ttl),
	}, code, nil
}

// --- Memory implementation ---

func (m *Memory) CreateDeviceAuth(machineName string, ttl time.Duration) (string, string, error) {
	d, code, err := newDeviceAuth(machineName, ttl)
	if err != nil {
		return "", "", err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, other := range m.deviceAuths {
		if other.UserCode == d.UserCode {
			return "", "", errors.New("user code collision, try again")
		}
	}
	m.deviceAuths[d.DeviceCodeHash] = d
	return code, d.UserCode, nil
}

func (m *Memory) DeviceAuthByUserCode(userCode string) (DeviceAuth, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, d := range m.deviceAuths {
		if d.UserCode == userCode {
			return d, nil
		}
	}
	return DeviceAuth{}, ErrNotFound
}

func (m *Memory) DecideDeviceAuth(userCode, status, userID, teamID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for h, d := range m.deviceAuths {
		if d.UserCode != userCode {
			continue
		}
		if d.Status != DeviceAuthPending || d.Expired(time.Now()) {
			return ErrNotFound
		}
		d.Status, d.UserID, d.TeamID = status, userID, teamID
		m.deviceAuths[h] = d
		return nil
	}
	return ErrNotFound
}

func (m *Memory) ClaimDeviceAuth(deviceCodeHash string) (DeviceAuth, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.deviceAuths[deviceCodeHash]
	if !ok {
		return DeviceAuth{}, ErrNotFound
	}
	if d.Status == DeviceAuthApproved && !d.Expired(time.Now()) {
		spent := d
		spent.Status = DeviceAuthSpent
		m.deviceAuths[deviceCodeHash] = spent
	}
	return d, nil
}

// --- Postgres implementation ---

const deviceAuthColumns = `device_code_hash, user_code, machine_name, status, user_id, team_id, created_at, expires_at`

func scanDeviceAuth(row scannable) (DeviceAuth, error) {
	var d DeviceAuth
	err := row.Scan(&d.DeviceCodeHash, &d.UserCode, &d.MachineName, &d.Status, &d.UserID, &d.TeamID, &d.CreatedAt, &d.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return DeviceAuth{}, ErrNotFound
	}
	return d, err
}

func (p *Postgres) CreateDeviceAuth(machineName string, ttl time.Duration) (string, string, error) {
	d, code, err := newDeviceAuth(machineName, ttl)
	if err != nil {
		return "", "", err
	}
	ctx := context.Background()
	// Nothing reads a flow an hour after it ended, so each new one clears those out.
	if _, err := p.pool.Exec(ctx, `DELETE FROM device_authorizations WHERE expires_at < now() - interval '1 hour'`); err != nil {
		return "", "", err
	}
	_, err = p.pool.Exec(ctx,
		`INSERT INTO device_authorizations (device_code_hash, user_code, machine_name, status, created_at, expires_at)
		 VALUES ($1, $2, $3, $4, $5, $6)`,
		d.DeviceCodeHash, d.UserCode, d.MachineName, d.Status, d.CreatedAt, d.ExpiresAt)
	if err != nil {
		return "", "", err
	}
	return code, d.UserCode, nil
}

func (p *Postgres) DeviceAuthByUserCode(userCode string) (DeviceAuth, error) {
	return scanDeviceAuth(p.pool.QueryRow(context.Background(),
		`SELECT `+deviceAuthColumns+` FROM device_authorizations WHERE user_code = $1`, userCode))
}

func (p *Postgres) DecideDeviceAuth(userCode, status, userID, teamID string) error {
	tag, err := p.pool.Exec(context.Background(),
		`UPDATE device_authorizations SET status = $2, user_id = $3, team_id = $4
		 WHERE user_code = $1 AND status = $5 AND expires_at > now()`,
		userCode, status, userID, teamID, DeviceAuthPending)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) ClaimDeviceAuth(deviceCodeHash string) (DeviceAuth, error) {
	ctx := context.Background()
	// The row as it was before this call, so the one poll that spends it is the one that sees approved.
	d, err := scanDeviceAuth(p.pool.QueryRow(ctx,
		`UPDATE device_authorizations SET status = $2
		 WHERE device_code_hash = $1 AND status = $3 AND expires_at > now()
		 RETURNING device_code_hash, user_code, machine_name, $3, user_id, team_id, created_at, expires_at`,
		deviceCodeHash, DeviceAuthSpent, DeviceAuthApproved))
	if !errors.Is(err, ErrNotFound) {
		return d, err
	}
	return scanDeviceAuth(p.pool.QueryRow(ctx,
		`SELECT `+deviceAuthColumns+` FROM device_authorizations WHERE device_code_hash = $1`, deviceCodeHash))
}
