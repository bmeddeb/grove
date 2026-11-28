package service

import (
	"os"
	"path/filepath"
)

// ObjectStore abstracts binary asset storage (object storage in production).
type ObjectStore interface {
	Put(key string, data []byte) error
	Get(key string) ([]byte, error)
	Delete(key string) error
}

// DirObjectStore is a local-directory object store for dev/test.
type DirObjectStore struct{ Dir string }

func (d DirObjectStore) path(key string) string { return filepath.Join(d.Dir, key) }

func (d DirObjectStore) Put(key string, data []byte) error {
	if err := os.MkdirAll(d.Dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(d.path(key), data, 0o644)
}

func (d DirObjectStore) Get(key string) ([]byte, error) { return os.ReadFile(d.path(key)) }

func (d DirObjectStore) Delete(key string) error { return os.Remove(d.path(key)) }