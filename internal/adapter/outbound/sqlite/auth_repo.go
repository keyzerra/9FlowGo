package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/auth"
)

// AuthConfigRepo implements port.AuthConfigRepository.
type AuthConfigRepo struct{ DB *sql.DB }

var _ port.AuthConfigRepository = (*AuthConfigRepo)(nil)

func (r *AuthConfigRepo) Get(ctx context.Context) (auth.Config, error) {
	var data string
	err := r.DB.QueryRowContext(ctx, `SELECT data FROM auth_config WHERE id = 1`).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return auth.Default(), nil
	}
	if err != nil {
		return auth.Config{}, err
	}
	c := auth.Default()
	if err := json.Unmarshal([]byte(data), &c); err != nil {
		return auth.Config{}, fmt.Errorf("corrupt auth config: %w", err)
	}
	return c, nil
}

func (r *AuthConfigRepo) Save(ctx context.Context, c auth.Config) error {
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	_, err = r.DB.ExecContext(ctx, `INSERT INTO auth_config (id, data) VALUES (1, ?) ON CONFLICT(id) DO UPDATE SET data=excluded.data`, string(b))
	return err
}
