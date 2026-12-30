package chat

import (
	"context"
	"errors"

	"cpa-quota-mygo/internal/core/connection"
	"cpa-quota-mygo/internal/core/ports"
)

// Recover once per accepted lifetime, independent of renderer mounts or watchers.
func (o *Orchestrator) watchRemembered(ctx context.Context) {
	defer o.wg.Done()
	var last string
	for ctx.Err() == nil {
		s, changed := o.sessions.Watch()
		if s.IsRememberedInVault && s.Epoch != last {
			last = s.Epoch
			if c, ok := o.sessions.InferenceLease(last); ok {
				o.mu.Lock()
				if !o.closed && c.Lifetime.Err() == nil && o.credentials.Lifetime != c.Lifetime {
					o.adopt(c)
					o.inferenceStatus = "restoring"
					o.wg.Add(1)
					go o.recoverInference(ctx, c)
				}
				o.mu.Unlock()
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-changed:
		}
	}
}

func (o *Orchestrator) recoverInference(ctx context.Context, c connection.InferenceCredentials) {
	defer o.wg.Done()
	k, err := o.sessions.SavedInferenceKey(c)
	o.mu.Lock()
	if !o.current() || o.credentials.Lifetime != c.Lifetime || o.b != nil || o.inferenceStatus != "restoring" {
		o.mu.Unlock()
		return
	}
	if err != nil {
		switch {
		case errors.Is(err, ports.ErrNotFound):
			o.inferenceStatus = "needsKey"
		case errors.Is(err, ports.ErrDecryptFailed):
			o.inferenceStatus = "vaultCorrupt"
		default:
			o.inferenceStatus = "vaultUnavailable"
		}
		o.inferenceChanged()
		o.mu.Unlock()
		return
	}
	if err = o.bind(k); err != nil {
		o.inferenceStatus = "vaultCorrupt"
		o.inferenceChanged()
		o.mu.Unlock()
		return
	}
	f := o.beginCatalog(o.b)
	o.inferenceStatus = "restoring"
	o.mu.Unlock()
	_, _ = o.readCatalog(ctx, f)
}
