package app

import (
	"context"
	"crypto/rand"
	"errors"
	"strconv"
	"strings"
	"sync"
)

// Limits for the in-memory M0 prototype, not persistent history or SSE budgets.
const (
	QueueDepth     = 32
	maxSubscribers = 8
	maxOperations  = 32
	maxText        = 1 << 20
	maxDelta       = 4096
)

var (
	ErrUnknown = errors.New("unknown_operation")
	ErrBusy    = errors.New("operation_capacity")
	ErrCursor  = errors.New("invalid_cursor")
	ErrLimit   = errors.New("output_limit")
)

type Receipt struct {
	Epoch       string `json:"epoch"`
	OperationID string `json:"operationId"`
}
type Frame struct {
	Version     int    `json:"version"`
	Epoch       string `json:"epoch"`
	OperationID string `json:"operationId"`
	Seq         string `json:"seq"`
	Kind        string `json:"kind"`
	Payload     string `json:"payload"`
}
type Snapshot struct {
	Epoch       string `json:"epoch"`
	OperationID string `json:"operationId"`
	Seq         string `json:"seq"`
	Text        string `json:"text"`
	State       string `json:"state"`
}
type OperationRegistry struct {
	mu       sync.Mutex
	epoch    string
	ops      map[string]*operation
	finished []string
}
type operation struct {
	key     Receipt
	seq     uint64
	state   string
	text    strings.Builder
	history [QueueDepth]Frame
	subs    map[chan Frame]struct{}
	cancel  context.CancelFunc
}
type Task func(ctx context.Context, appendText func(string) error) error

func NewOperationRegistry() *OperationRegistry {
	return &OperationRegistry{epoch: rand.Text(), ops: make(map[string]*operation)}
}

// ChangeEpoch invalidates handles and pending publishers at one linearization point.
func (r *OperationRegistry) ChangeEpoch() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, o := range r.ops {
		o.cancel()
		for q := range o.subs {
			close(q)
			delete(o.subs, q)
		}
	}
	r.epoch = rand.Text()
	r.ops = make(map[string]*operation)
	r.finished = nil
}

func (r *OperationRegistry) Start(task Task) (Receipt, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.ops) >= maxOperations {
		if len(r.finished) == 0 {
			return Receipt{}, ErrBusy
		}
		delete(r.ops, r.finished[0])
		r.finished = r.finished[1:]
	}
	ctx, cancel := context.WithCancel(context.Background())
	key := Receipt{r.epoch, rand.Text()}
	o := &operation{key: key, state: "running", subs: make(map[chan Frame]struct{}), cancel: cancel}
	r.ops[key.OperationID] = o
	go func() {
		err := task(ctx, func(s string) error {
			r.mu.Lock()
			defer r.mu.Unlock()
			if ctx.Err() != nil || o.state != "running" {
				return context.Canceled
			}
			if len(s) > maxDelta || o.text.Len()+len(s) > maxText {
				return ErrLimit
			}
			o.text.WriteString(s)
			o.publish("text", s)
			return nil
		})
		r.mu.Lock()
		defer r.mu.Unlock()
		defer cancel()
		if r.ops[key.OperationID] != o {
			return
		}
		switch {
		case ctx.Err() != nil:
			o.state = "cancelled"
		case err != nil:
			o.state = "failed"
		default:
			o.state = "completed"
		}
		o.publish("terminal", o.state)
		for q := range o.subs {
			close(q)
			delete(o.subs, q)
		}
		r.finished = append(r.finished, key.OperationID)
	}()
	return key, nil
}
func (o *operation) frame(kind, payload string) Frame {
	return Frame{1, o.key.Epoch, o.key.OperationID, strconv.FormatUint(o.seq, 10), kind, payload}
}

// Only called with the registry locked. Never wait for a subscriber or transport.
func (o *operation) publish(kind, payload string) {
	o.seq++
	f := o.frame(kind, payload)
	o.history[(o.seq-1)%QueueDepth] = f
	for q := range o.subs {
		select {
		case q <- f:
		default:
			select {
			case <-q:
			default:
			}
			q <- o.frame("resyncRequired", "")
			close(q)
			delete(o.subs, q)
		}
	}
}
func (r *OperationRegistry) GetSnapshot(id string) (Snapshot, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	o := r.ops[id]
	if o == nil {
		return Snapshot{}, ErrUnknown
	}
	return Snapshot{o.key.Epoch, id, strconv.FormatUint(o.seq, 10), o.text.String(), o.state}, nil
}
func (r *OperationRegistry) Cancel(epoch, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	o := r.ops[id]
	if o == nil || o.key.Epoch != epoch {
		return ErrUnknown
	}
	o.cancel()
	return nil
}

// Watch replays only the suffix missing from afterSeq. If history expired,
// resyncRequired is a control marker, not an increment to apply to the text.
func (r *OperationRegistry) Watch(id, afterSeq string) (<-chan Frame, func(), error) {
	n, err := strconv.ParseUint(afterSeq, 10, 64)
	if err != nil || strconv.FormatUint(n, 10) != afterSeq {
		return nil, nil, ErrCursor
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	o := r.ops[id]
	if o == nil {
		return nil, nil, ErrUnknown
	}
	if n > o.seq {
		return nil, nil, ErrCursor
	}
	if len(o.subs) >= maxSubscribers {
		return nil, nil, ErrBusy
	}
	q := make(chan Frame, QueueDepth)
	if o.seq-n > QueueDepth {
		q <- o.frame("resyncRequired", "")
		close(q)
	} else {
		for i := n; i < o.seq; i++ {
			q <- o.history[i%QueueDepth]
		}
		if o.state != "running" {
			close(q)
		} else {
			o.subs[q] = struct{}{}
		}
	}
	return q, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if _, ok := o.subs[q]; ok {
			delete(o.subs, q)
			close(q)
		}
	}, nil
}
