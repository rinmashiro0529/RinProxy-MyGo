package secret

import "cpa-quota-mygo/internal/core/ports"

// Open lazily so startup does not create a vault or hide storage errors.
type Store struct{ Dir string }

func (s Store) vault() (*Vault, error) {
	if s.Dir == "" {
		return nil, ports.ErrStorageUnavailable
	}
	return Open(s.Dir)
}
func (s Store) Get(n ports.Namespace, id string) ([]byte, error) {
	v, e := s.vault()
	if e != nil {
		return nil, e
	}
	return v.Get(string(n), id)
}
func (s Store) Put(n ports.Namespace, id string, b []byte) error {
	v, e := s.vault()
	if e != nil {
		return e
	}
	return v.Put(string(n), id, b)
}
func (s Store) Delete(n ports.Namespace, id string) error {
	v, e := s.vault()
	if e != nil {
		return e
	}
	return v.Delete(string(n), id)
}

var _ ports.SecretStore = Store{}
