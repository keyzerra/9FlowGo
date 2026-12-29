package odysseus

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io/fs"
	"os"

	app "github.com/keyzerra/9FlowGo/internal/application/odysseus"
)

// FileStore keeps the State encrypted in one file, readable by its owner only.
type FileStore struct {
	Path   string
	Secret []byte
}

func (f FileStore) aead() (cipher.AEAD, error) {
	m := hmac.New(sha256.New, f.Secret)
	m.Write([]byte("9flow-go odysseus session"))
	block, err := aes.NewCipher(m.Sum(nil))
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// Load returns a zero State when there is no file, or when it was written
// with another secret: the user then just signs in again.
func (f FileStore) Load() (app.State, error) {
	raw, err := os.ReadFile(f.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return app.State{}, nil
	}
	if err != nil {
		return app.State{}, err
	}
	gcm, err := f.aead()
	if err != nil {
		return app.State{}, err
	}
	var st app.State
	if n := gcm.NonceSize(); len(raw) > n {
		if plain, err := gcm.Open(nil, raw[:n], raw[n:], nil); err == nil && json.Unmarshal(plain, &st) == nil {
			return st, nil
		}
	}
	return app.State{}, nil
}

func (f FileStore) Save(st app.State) error {
	if st == (app.State{}) {
		if err := os.Remove(f.Path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	plain, err := json.Marshal(st)
	if err != nil {
		return err
	}
	gcm, err := f.aead()
	if err != nil {
		return err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	tmp := f.Path + ".tmp"
	if err := os.WriteFile(tmp, gcm.Seal(nonce, nonce, plain, nil), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, f.Path)
}
