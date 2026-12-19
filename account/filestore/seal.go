package filestore

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const (
	// sealMagic starts every encrypted record file.
	sealMagic = "AICLIENC1\n"
	// keyInfoName holds the salt and KDF parameters of an encrypted store.
	keyInfoName = ".aicli-store"
	// kdfIterations is the PBKDF2-HMAC-SHA256 cost (OWASP 2023 guidance).
	kdfIterations = 600_000
	saltBytes     = 16
	maxPassphrase = 1024
	// PassphraseFileEnv names the environment variable that holds the path of the passphrase file.
	PassphraseFileEnv = "AICLI_ACCOUNT_PASSPHRASE_FILE"
)

var (
	// ErrEncrypted means a record is encrypted and the store was opened without a passphrase.
	ErrEncrypted = errors.New("account/filestore: the store is encrypted: a passphrase is required (" + PassphraseFileEnv + ")")
	// ErrWrongPassphrase means a record could not be authenticated with the given passphrase.
	ErrWrongPassphrase = errors.New("account/filestore: the passphrase does not open this record (wrong passphrase, or the record was changed or moved)")
)

// Option configures New.
type Option func(*Store)

// WithPassphrase makes the store encrypt every record it writes with a key derived from pass.
// An empty pass means no encryption. The slice is copied.
func WithPassphrase(pass []byte) Option {
	return func(s *Store) { s.pass = bytes.Clone(pass) }
}

// WithKDFIterations sets the PBKDF2 cost used when this store creates its key file, instead of
// the default (600 000). It exists so tests of many short-lived stores stay fast; a store keeps the
// cost written in its key file, and no aicli command sets it. n below 1000 is raised to 1000.
func WithKDFIterations(n int) Option {
	return func(s *Store) { s.iterations = max(n, 1000) }
}

// OptionsFromEnv returns WithPassphrase for the file named by PassphraseFileEnv, or no option
// when it is unset. The file must be a regular file (not a symbolic link) that is not accessible
// to group or others, 1 to 1024 bytes; one trailing newline is removed.
func OptionsFromEnv(getenv func(string) (string, bool)) ([]Option, error) {
	path, ok := getenv(PassphraseFileEnv)
	if !ok || path == "" {
		return nil, nil
	}
	pass, err := readPassphraseFile(path)
	if err != nil {
		return nil, err
	}
	return []Option{WithPassphrase(pass)}, nil
}

func readPassphraseFile(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	switch {
	case err != nil:
		return nil, fmt.Errorf("account/filestore: passphrase file: %w", err)
	case !info.Mode().IsRegular():
		return nil, fmt.Errorf("account/filestore: passphrase file %s is not a regular file (a symbolic link is refused)", path)
	case info.Mode().Perm()&0o077 != 0:
		return nil, fmt.Errorf("account/filestore: passphrase file %s is accessible to other users (mode %o); chmod 600 it", path, info.Mode().Perm())
	case info.Size() > maxPassphrase:
		return nil, fmt.Errorf("account/filestore: passphrase file %s is larger than %d bytes", path, maxPassphrase)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("account/filestore: passphrase file: %w", err)
	}
	b = bytes.TrimSuffix(b, []byte("\n"))
	if len(b) == 0 {
		return nil, fmt.Errorf("account/filestore: passphrase file %s is empty", path)
	}
	return b, nil
}

type keyInfo struct {
	Version    int    `json:"version"`
	KDF        string `json:"kdf"`
	Iterations int    `json:"iterations"`
	Salt       string `json:"salt"`
	// Check is a known text sealed with the key (base64 of nonce+ciphertext). It tells a wrong
	// passphrase (the store cannot be opened) from a damaged record (the key is right).
	Check string `json:"check,omitempty"`
}

const keyCheckText = "aicli-account-store-key-check"

// kdfCost is the PBKDF2 iteration count for a new key file.
func (s *Store) kdfCost() int {
	if s.iterations > 0 {
		return s.iterations
	}
	return kdfIterations
}

// loadKeyInfo reads the store's key file, or returns nil when there is none.
func (s *Store) loadKeyInfo() (*keyInfo, error) {
	b, err := os.ReadFile(filepath.Join(s.dir, keyInfoName))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("account/filestore: %w", err)
	}
	var ki keyInfo
	if json.Unmarshal(b, &ki) != nil || ki.Version != 1 || ki.KDF != "pbkdf2-sha256" || ki.Iterations < 1000 || ki.Iterations > 10_000_000 {
		return nil, fmt.Errorf("account/filestore: %s is damaged or from a newer version", keyInfoName)
	}
	if salt, err := base64.StdEncoding.DecodeString(ki.Salt); err != nil || len(salt) != saltBytes {
		return nil, fmt.Errorf("account/filestore: %s is damaged", keyInfoName)
	}
	return &ki, nil
}

// createKeyInfo writes a new key file with O_EXCL; when another process won the race, the
// winner's file is returned.
func (s *Store) createKeyInfo() (*keyInfo, cipher.AEAD, error) {
	salt := make([]byte, saltBytes)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return nil, nil, fmt.Errorf("account/filestore: %w", err)
	}
	ki := keyInfo{Version: 1, KDF: "pbkdf2-sha256", Iterations: s.kdfCost(), Salt: base64.StdEncoding.EncodeToString(salt)}
	g, err := s.deriveCipher(&ki)
	if err != nil {
		return nil, nil, err
	}
	nonce := make([]byte, g.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, nil, fmt.Errorf("account/filestore: %w", err)
	}
	ki.Check = base64.StdEncoding.EncodeToString(g.Seal(nonce, nonce, []byte(keyCheckText), []byte(keyInfoName)))
	b, _ := json.Marshal(ki)
	// Write to a temporary name and link it into place, so a reader never sees a half-written file.
	tmp, err := os.CreateTemp(s.dir, keyInfoName+".tmp*")
	if err != nil {
		return nil, nil, fmt.Errorf("account/filestore: %w", err)
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(b); err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return nil, nil, fmt.Errorf("account/filestore: %w", err)
	}
	if err := os.Chmod(tmp.Name(), 0o600); err != nil {
		return nil, nil, fmt.Errorf("account/filestore: %w", err)
	}
	if err := os.Link(tmp.Name(), filepath.Join(s.dir, keyInfoName)); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, nil, fmt.Errorf("account/filestore: %w", err)
	}
	got, err := s.loadKeyInfo()
	if err != nil || got == nil {
		return nil, nil, fmt.Errorf("account/filestore: cannot read %s after creating it: %v", keyInfoName, err)
	}
	if got.Salt != ki.Salt {
		return got, nil, nil // another process created the file first: derive from its salt
	}
	return got, g, nil
}

// aead returns the cipher for the store's key, deriving it on first use. create says whether a
// missing key file may be created (a write) or must exist (a read).
func (s *Store) aead(create bool) (cipher.AEAD, error) {
	s.keyMu.Lock()
	defer s.keyMu.Unlock()
	if s.gcm != nil {
		return s.gcm, nil
	}
	if len(s.pass) == 0 {
		return nil, ErrEncrypted
	}
	var g cipher.AEAD
	ki, err := s.loadKeyInfo()
	if err == nil && ki == nil {
		if !create {
			return nil, fmt.Errorf("account/filestore: encrypted records but no %s: the store is damaged", keyInfoName)
		}
		ki, g, err = s.createKeyInfo()
	}
	if err != nil {
		return nil, err
	}
	if g == nil {
		if g, err = s.deriveCipher(ki); err != nil {
			return nil, err
		}
	}
	if ki.Check != "" {
		raw, derr := base64.StdEncoding.DecodeString(ki.Check)
		if derr != nil || len(raw) < g.NonceSize() {
			return nil, fmt.Errorf("account/filestore: %s is damaged", keyInfoName)
		}
		if _, oerr := g.Open(nil, raw[:g.NonceSize()], raw[g.NonceSize():], []byte(keyInfoName)); oerr != nil {
			return nil, fmt.Errorf("%w: %s", ErrWrongPassphrase, "the store's key check failed")
		}
		s.verified = true
	}
	s.gcm = g
	return s.gcm, nil
}

// deriveCipher derives the AES-GCM cipher for the store's passphrase and key parameters.
func (s *Store) deriveCipher(ki *keyInfo) (cipher.AEAD, error) {
	salt, _ := base64.StdEncoding.DecodeString(ki.Salt)
	key, err := pbkdf2.Key(sha256.New, string(s.pass), salt, ki.Iterations, 32)
	if err != nil {
		return nil, fmt.Errorf("account/filestore: derive key: %w", err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("account/filestore: %w", err)
	}
	g, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("account/filestore: %w", err)
	}
	return g, nil
}

// seal encrypts plain for the record id.
func (s *Store) seal(id string, plain []byte) ([]byte, error) {
	g, err := s.aead(true)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, g.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, fmt.Errorf("account/filestore: %w", err)
	}
	out := append([]byte(sealMagic), nonce...)
	return g.Seal(out, nonce, plain, []byte(id)), nil
}

// open decrypts data (which starts with sealMagic) for the record id.
func (s *Store) open(id string, data []byte) ([]byte, error) {
	g, err := s.aead(false)
	if err != nil {
		return nil, err
	}
	body := data[len(sealMagic):]
	if len(body) < g.NonceSize()+g.Overhead() {
		return nil, fmt.Errorf("%w: %s", errCorrupt, id)
	}
	plain, err := g.Open(nil, body[:g.NonceSize()], body[g.NonceSize():], []byte(id))
	if err != nil {
		if s.verified {
			// The key is right (its check passed), so this record is damaged or was moved.
			return nil, fmt.Errorf("%w: %s", errCorrupt, id)
		}
		return nil, fmt.Errorf("%w: %s", ErrWrongPassphrase, id)
	}
	return plain, nil
}

func isSealed(data []byte) bool {
	return strings.HasPrefix(string(data[:min(len(data), len(sealMagic))]), sealMagic)
}

// Seal rewrites every record encrypted, under the record's lock, and returns how many it
// rewrote. A record that is already encrypted is left alone. It needs a passphrase.
func (s *Store) Seal(ctx context.Context) (int, error) {
	if len(s.pass) == 0 {
		return 0, errors.New("account/filestore: Seal needs a passphrase")
	}
	ids, err := s.ids()
	if err != nil {
		return 0, err
	}
	// Prove the passphrase against the store's key check first, so a fully encrypted store opened
	// with a wrong passphrase fails here instead of reporting "0 records".
	if ki, err := s.loadKeyInfo(); err != nil {
		return 0, err
	} else if ki != nil {
		if _, err := s.aead(false); err != nil {
			return 0, err
		}
	}
	n := 0
	for _, id := range ids {
		err := s.locked(ctx, id, func() error {
			data, err := os.ReadFile(s.path(id, recordExt))
			if errors.Is(err, fs.ErrNotExist) {
				return nil // removed since the listing
			}
			if err != nil || isSealed(data) {
				return err
			}
			rec, err := s.read(id)
			if err != nil || rec == nil {
				return err
			}
			n++
			return s.write(rec)
		})
		if err != nil {
			return n, fmt.Errorf("seal %s: %w", id, err)
		}
	}
	return n, nil
}
