//go:build !windows && !darwin && !linux

package secret

import "cpa-quota-mygo/internal/core/ports"

var (
	ErrNotFound           = ports.ErrNotFound
	ErrDecryptFailed      = ports.ErrDecryptFailed
	ErrStorageUnavailable = ports.ErrStorageUnavailable
)

type Store struct {
	Dir                string
	PassphraseProvider func() ([]byte, error)
}

func (Store) Get(ports.Namespace, string) ([]byte, error) { return nil, ports.ErrStorageUnavailable }
func (Store) Put(ports.Namespace, string, []byte) error   { return ports.ErrStorageUnavailable }
func (Store) Delete(ports.Namespace, string) error        { return ports.ErrStorageUnavailable }

var _ ports.SecretStore = Store{}
