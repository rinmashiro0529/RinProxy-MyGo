package input

import "time"

// ImageRegistry aliases AttachmentPool so legacy callers and tests integrate
// seamlessly with the ADR-011 v2 64 MiB queue-aware draft lease pool.
type ImageRegistry = AttachmentPool

func NewImageRegistry(now func() time.Time) *AttachmentPool {
	return NewAttachmentPool(AttachmentPoolOptions{Now: now})
}
