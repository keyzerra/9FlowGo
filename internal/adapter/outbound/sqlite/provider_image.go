package sqlite

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"

	"github.com/keyzerra/9FlowGo/internal/application/port"
)

// ProviderImageRepo stores the pictures of custom providers. They have a table
// of their own because the providers are read with every request. The bytes are
// kept as base64, which a backup file can hold.
type ProviderImageRepo struct{ DB *sql.DB }

var _ port.ProviderImageRepository = (*ProviderImageRepo)(nil)

func (r *ProviderImageRepo) Image(ctx context.Context, id string) ([]byte, error) {
	var data string
	err := r.DB.QueryRowContext(ctx, `SELECT data FROM provider_images WHERE id = ?`, id).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, notFound("provider image", id)
	}
	if err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(data)
}

func (r *ProviderImageRepo) ImageIDs(ctx context.Context) (map[string]bool, error) {
	rows, err := r.DB.QueryContext(ctx, `SELECT id FROM provider_images`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

func (r *ProviderImageRepo) SetImage(ctx context.Context, id string, image []byte) error {
	if len(image) == 0 {
		_, err := r.DB.ExecContext(ctx, `DELETE FROM provider_images WHERE id = ?`, id)
		return err
	}
	_, err := r.DB.ExecContext(ctx, `INSERT INTO provider_images (id, data) VALUES (?,?) ON CONFLICT(id) DO UPDATE SET data = excluded.data`,
		id, base64.StdEncoding.EncodeToString(image))
	return err
}
