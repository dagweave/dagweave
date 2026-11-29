package store

import (
	"context"
	"time"
)

// ConsumeWebhookNonce wins or loses on the primary key, so two instances racing
// the same replayed delivery cannot both accept it. The DO UPDATE reclaims a row
// whose window has closed, as Memory does by checking notAfter.
func (p *Postgres) ConsumeWebhookNonce(nonce string, notAfter time.Time) error {
	tag, err := p.pool.Exec(context.Background(),
		`INSERT INTO webhook_nonces (nonce, not_after)
		 VALUES ($1, $2)
		 ON CONFLICT (nonce) DO UPDATE SET not_after = EXCLUDED.not_after
		  WHERE webhook_nonces.not_after <= now()`,
		nonce, notAfter)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrReplayedNonce
	}
	return nil
}

func (p *Postgres) PruneWebhookNonces() error {
	_, err := p.pool.Exec(context.Background(),
		`DELETE FROM webhook_nonces WHERE not_after <= now()`)
	return err
}
