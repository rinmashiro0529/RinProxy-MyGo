package input

import (
	"bytes"
	"crypto/rand"
	"errors"
	"slices"
	"sync"
	"time"

	"cpa-quota-mygo/internal/core/chat"
	"cpa-quota-mygo/internal/core/storage"
)

const (
	MaxAttachmentPoolBytes   int64 = 64 << 20 // 64 MiB hard cap across active draft + queued attachments
	MaxAttachmentPoolEntries       = 64
	DefaultAttachmentTTL           = 2 * time.Minute
)

var (
	ErrAttachmentPoolFull    = errors.New("poolLimitExceeded")
	ErrAttachmentTooMany     = errors.New("tooMany")
	ErrAttachmentLeaseScoped = errors.New("expired")
)

type AttachmentPoolOptions struct {
	Now        func() time.Time
	MaxBytes   int64
	MaxEntries int
	TTL        time.Duration
	OnEvicted  func(evictedHandleIDs []string)
}

type StageAttachmentRequest struct {
	Owner          uintptr
	WinGen         uint64
	DraftID        string
	ConversationID string
	Epoch          string
	JPEG           []byte
	Thumbnail      string
	Width          int
	Height         int
	PinnedQueued   bool
}

type AttachmentLease struct {
	HandleID       string
	LeaseID        string
	Owner          uintptr
	WinGen         uint64
	DraftID        string
	ConversationID string
	Epoch          string
	SizeBytes      int64
	Width          int
	Height         int
	Thumbnail      string
	ExpiresAt      time.Time
	PinnedQueued   bool
}

type attachmentEntry struct {
	handleID     string
	leaseID      string
	owner        uintptr
	winGen       uint64
	draftID      string
	conversation string
	epoch        string
	sizeBytes    int64
	orderSeq     uint64
	expires      time.Time
	pinnedQueued bool
	jpeg         []byte
	thumbnail    string
	width        int
	height       int
	timer        *time.Timer
}

// AttachmentPool manages multimodal draft and send-queue attachment leases under
// a strict 64 MiB total memory ceiling. Items marked pinnedQueued (in the 5-message
// send queue or awaiting cross-server/truncation confirmation) are exempt from
// TTL expiry and LRU eviction until single-use consumption or explicit unpin/close.
type AttachmentPool struct {
	mu         sync.Mutex
	now        func() time.Time
	maxBytes   int64
	maxEntries int
	ttl        time.Duration
	onEvicted  func([]string)

	seq        uint64
	totalBytes int64
	entries    map[string]*attachmentEntry
	evictedLog []string
}

func NewAttachmentPool(opts AttachmentPoolOptions) *AttachmentPool {
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	maxBytes := opts.MaxBytes
	if maxBytes <= 0 {
		maxBytes = MaxAttachmentPoolBytes
	}
	maxEntries := opts.MaxEntries
	if maxEntries <= 0 {
		maxEntries = MaxAttachmentPoolEntries
	}
	ttl := opts.TTL
	if ttl <= 0 {
		ttl = DefaultAttachmentTTL
	}
	return &AttachmentPool{
		now:        nowFn,
		maxBytes:   maxBytes,
		maxEntries: maxEntries,
		ttl:        ttl,
		onEvicted:  opts.OnEvicted,
		entries:    make(map[string]*attachmentEntry),
	}
}

func (p *AttachmentPool) removeEntryLocked(id string, e *attachmentEntry) {
	if e == nil {
		return
	}
	if e.timer != nil {
		e.timer.Stop()
		e.timer = nil
	}
	clear(e.jpeg)
	e.jpeg = nil
	p.totalBytes -= e.sizeBytes
	if p.totalBytes < 0 {
		p.totalBytes = 0
	}
	delete(p.entries, id)
}

func (p *AttachmentPool) purgeExpiredLocked(now time.Time) {
	for id, e := range p.entries {
		if !e.pinnedQueued && !now.Before(e.expires) {
			p.removeEntryLocked(id, e)
		}
	}
}

func (p *AttachmentPool) oldestUnpinnedLocked() (string, *attachmentEntry) {
	var (
		bestID    string
		bestEntry *attachmentEntry
	)
	for id, e := range p.entries {
		if e.pinnedQueued {
			continue
		}
		if bestEntry == nil || e.orderSeq < bestEntry.orderSeq {
			bestID = id
			bestEntry = e
		}
	}
	return bestID, bestEntry
}

func (p *AttachmentPool) Stage(req StageAttachmentRequest) (AttachmentLease, []string, error) {
	if p == nil || req.Owner == 0 || req.Epoch == "" {
		return AttachmentLease{}, nil, ErrAttachmentLeaseScoped
	}
	size := int64(len(req.JPEG))

	p.mu.Lock()
	if size > p.maxBytes {
		p.mu.Unlock()
		return AttachmentLease{}, nil, ErrAttachmentPoolFull
	}
	now := p.now()
	p.purgeExpiredLocked(now)

	var evicted []string
	for (p.totalBytes+size > p.maxBytes && p.totalBytes > 0) || len(p.entries) >= p.maxEntries {
		// When entry count limit is hit without byte pressure and caller isn't
		// evicting older drafts by byte pressure, check if an unpinned draft can be evicted.
		if p.totalBytes+size <= p.maxBytes && len(p.entries) >= p.maxEntries {
			// Preserve legacy 64-entry ceiling behavior when all 64 slots are live.
			p.mu.Unlock()
			return AttachmentLease{}, nil, ErrAttachmentTooMany
		}
		victimID, victim := p.oldestUnpinnedLocked()
		if victim == nil {
			p.mu.Unlock()
			return AttachmentLease{}, nil, ErrAttachmentPoolFull
		}
		p.removeEntryLocked(victimID, victim)
		evicted = append(evicted, victimID)
		p.evictedLog = append(p.evictedLog, victimID)
	}

	if p.totalBytes+size > p.maxBytes {
		p.mu.Unlock()
		return AttachmentLease{}, nil, ErrAttachmentPoolFull
	}

	p.seq++
	handleID := rand.Text()
	leaseID := rand.Text()
	expires := now.Add(p.ttl)
	var ownedBytes []byte
	if req.JPEG != nil {
		ownedBytes = bytes.Clone(req.JPEG)
	}
	conv := req.ConversationID
	if conv == "new" {
		conv = ""
	}
	e := &attachmentEntry{
		handleID:     handleID,
		leaseID:      leaseID,
		owner:        req.Owner,
		winGen:       req.WinGen,
		draftID:      req.DraftID,
		conversation: conv,
		epoch:        req.Epoch,
		sizeBytes:    size,
		orderSeq:     p.seq,
		expires:      expires,
		pinnedQueued: req.PinnedQueued,
		jpeg:         ownedBytes,
		thumbnail:    req.Thumbnail,
		width:        req.Width,
		height:       req.Height,
	}
	p.entries[handleID] = e
	p.totalBytes += size
	e.timer = time.AfterFunc(p.ttl, func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		cur := p.entries[handleID]
		if cur != nil && !cur.pinnedQueued && !p.now().Before(cur.expires) {
			p.removeEntryLocked(handleID, cur)
		}
	})
	cb := p.onEvicted
	p.mu.Unlock()

	if len(evicted) > 0 && cb != nil {
		cb(slices.Clone(evicted))
	}

	return AttachmentLease{
		HandleID:       handleID,
		LeaseID:        leaseID,
		Owner:          req.Owner,
		WinGen:         req.WinGen,
		DraftID:        req.DraftID,
		ConversationID: conv,
		Epoch:          req.Epoch,
		SizeBytes:      size,
		Width:          req.Width,
		Height:         req.Height,
		Thumbnail:      req.Thumbnail,
		ExpiresAt:      expires,
		PinnedQueued:   req.PinnedQueued,
	}, evicted, nil
}

func (p *AttachmentPool) Put(owner uintptr, conversation, epoch string, jpeg []byte) (string, time.Time, error) {
	lease, _, err := p.Stage(StageAttachmentRequest{
		Owner:          owner,
		ConversationID: conversation,
		Epoch:          epoch,
		JPEG:           jpeg,
	})
	if err != nil {
		return "", time.Time{}, err
	}
	return lease.HandleID, lease.ExpiresAt, nil
}

// PinQueuedAttachments marks handles in the 5-message send queue (or awaiting
// confirmation) as pinned_queued when pinned == true (exempting them from TTL
// expiry and 64 MiB LRU eviction across arbitrarily long delays). When pinned == false,
// the unpinned queued handles are immediately zeroed and reclaimed.
func (p *AttachmentPool) PinQueuedAttachments(owner uintptr, handleIDs []string, pinned bool) error {
	if p == nil || owner == 0 || len(handleIDs) == 0 {
		return chat.ErrInput
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	now := p.now()
	seen := make(map[string]bool, len(handleIDs))
	for _, id := range handleIDs {
		if id == "" || seen[id] {
			return chat.ErrInput
		}
		seen[id] = true
		e := p.entries[id]
		if e == nil || e.owner != owner {
			return chat.ErrInput
		}
		if !e.pinnedQueued && !now.Before(e.expires) {
			p.removeEntryLocked(id, e)
			return chat.ErrInput
		}
	}

	for _, id := range handleIDs {
		e := p.entries[id]
		if pinned {
			e.pinnedQueued = true
		} else {
			p.removeEntryLocked(id, e)
		}
	}
	return nil
}

func (p *AttachmentPool) ReleaseAttachments(owner uintptr, handleIDs []string) error {
	if p == nil || owner == 0 {
		return chat.ErrInput
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, id := range handleIDs {
		if e := p.entries[id]; e != nil && e.owner == owner {
			p.removeEntryLocked(id, e)
		}
	}
	return nil
}

func (p *AttachmentPool) InvalidateOwner(owner uintptr) {
	if p == nil || owner == 0 {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for id, e := range p.entries {
		if e.owner == owner {
			p.removeEntryLocked(id, e)
		}
	}
}

func (p *AttachmentPool) Reset() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for id, e := range p.entries {
		p.removeEntryLocked(id, e)
	}
}

// BindDraft transfers draft-scoped ("") handles for (owner, epoch) to a newly
// created native conversation ID.
func (p *AttachmentPool) BindDraft(owner uintptr, epoch, conversation string) {
	if p == nil || owner == 0 || conversation == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, e := range p.entries {
		if e.owner == owner && e.epoch == epoch && e.conversation == "" {
			e.conversation = conversation
		}
	}
}

func (p *AttachmentPool) With(owner uintptr) chat.ImageUse {
	return func(conversation, epoch string, ids []string, commit func([][]byte) error) error {
		if p == nil {
			return chat.ErrInput
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		if len(ids) == 0 || len(ids) > chat.MaxImages || owner == 0 || conversation == "" {
			return chat.ErrInput
		}
		seen := make(map[string]bool, len(ids))
		images := make([][]byte, 0, len(ids))
		now := p.now()
		for _, id := range ids {
			e := p.entries[id]
			if seen[id] || e == nil || e.owner != owner || e.epoch != epoch || e.conversation != conversation {
				return chat.ErrInput
			}
			if !e.pinnedQueued && !now.Before(e.expires) {
				p.removeEntryLocked(id, e)
				return chat.ErrInput
			}
			seen[id] = true
			if commit != nil {
				var cp []byte
				if e.jpeg != nil {
					cp = bytes.Clone(e.jpeg)
				}
				images = append(images, cp)
			}
		}
		if commit == nil {
			return nil
		}
		err := commit(images)
		var cleanup *storage.CleanupError
		if err == nil || errors.As(err, &cleanup) {
			for _, id := range ids {
				p.removeEntryLocked(id, p.entries[id])
			}
		}
		return err
	}
}

func (p *AttachmentPool) TotalBytes() int64 {
	if p == nil {
		return 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.totalBytes
}

func (p *AttachmentPool) HasHandle(handleID string) bool {
	if p == nil {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.entries[handleID] != nil
}

func (p *AttachmentPool) IsPinned(handleID string) bool {
	if p == nil {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	e := p.entries[handleID]
	return e != nil && e.pinnedQueued
}

func (p *AttachmentPool) EvictedHandles() []string {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.evictedLog)
}
