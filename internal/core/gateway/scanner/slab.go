package scanner

import (
	"errors"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
)

const (
	PageSize            = 64 * 1024
	MaxRequestBodyBytes = 16 * 1024 * 1024
	MaxNestingDepth     = 128
)

var (
	ErrRequestBodyTooLarge = errors.New("request_body_too_large")
	ErrComplexityLimit     = errors.New("complexity_limit")
	ErrInvalidJSON         = errors.New("invalid_json")
	ErrDuplicateKey        = errors.New("duplicate_routing_key")
	ErrInvalidModel        = errors.New("invalid_model")
)

func HTTPStatus(err error) int {
	switch {
	case err == nil:
		return http.StatusOK
	case errors.Is(err, ErrRequestBodyTooLarge):
		return http.StatusRequestEntityTooLarge
	case errors.Is(err, ErrComplexityLimit),
		errors.Is(err, ErrInvalidJSON),
		errors.Is(err, ErrDuplicateKey),
		errors.Is(err, ErrInvalidModel):
		return http.StatusBadRequest
	default:
		return http.StatusInternalServerError
	}
}

func ErrorCode(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrRequestBodyTooLarge):
		return "request_body_too_large"
	case errors.Is(err, ErrComplexityLimit):
		return "complexity_limit"
	case errors.Is(err, ErrInvalidJSON):
		return "invalid_json"
	case errors.Is(err, ErrDuplicateKey), errors.Is(err, ErrInvalidModel):
		return "invalid_request"
	default:
		return "internal_error"
	}
}

// PagePool manages reusable 64 KiB pages with atomic borrow/return accounting.
type PagePool struct {
	pool    sync.Pool
	inUse   atomic.Int64
	borrows atomic.Int64
	returns atomic.Int64
}

func NewPagePool() *PagePool {
	p := &PagePool{}
	p.pool.New = func() any {
		return new([PageSize]byte)
	}
	return p
}

var DefaultPagePool = NewPagePool()

func (p *PagePool) get() *[PageSize]byte {
	pg := p.pool.Get().(*[PageSize]byte)
	p.inUse.Add(1)
	p.borrows.Add(1)
	return pg
}

func (p *PagePool) put(pg *[PageSize]byte) {
	if pg == nil {
		return
	}
	p.returns.Add(1)
	p.inUse.Add(-1)
	p.pool.Put(pg)
}

func (p *PagePool) InUsePages() int64 { return p.inUse.Load() }
func (p *PagePool) Borrows() int64    { return p.borrows.Load() }
func (p *PagePool) Returns() int64    { return p.returns.Load() }

// SlabBuffer stores an admitted request body (up to 16 MiB) in a chain of
// pooled 64 KiB pages and zeroes every written byte before returning pages.
type SlabBuffer struct {
	pool      *PagePool
	pages     []*[PageSize]byte
	highWater []int
	size      int64
	released  bool
}

func NewSlabBuffer() *SlabBuffer {
	return NewSlabBufferFromPool(DefaultPagePool)
}

func NewSlabBufferFromPool(pool *PagePool) *SlabBuffer {
	if pool == nil {
		pool = DefaultPagePool
	}
	return &SlabBuffer{pool: pool}
}

func (s *SlabBuffer) Len() int64 {
	if s == nil || s.released {
		return 0
	}
	return s.size
}

func (s *SlabBuffer) PageCount() int {
	if s == nil || s.released {
		return 0
	}
	return len(s.pages)
}

// ReadFrom fills the slab up to MaxRequestBodyBytes (16 MiB). Reading even a
// single byte past 16 MiB aborts immediately with ErrRequestBodyTooLarge.
func (s *SlabBuffer) ReadFrom(r io.Reader) (int64, error) {
	if s == nil || s.released {
		return 0, errors.New("slab_buffer_released")
	}
	if r == nil {
		return 0, nil
	}

	var readTotal int64
	var emptyReads int

	for s.size < MaxRequestBodyBytes {
		pageIdx := int(s.size / PageSize)
		pageOff := int(s.size % PageSize)
		if pageIdx == len(s.pages) {
			s.pages = append(s.pages, s.pool.get())
			s.highWater = append(s.highWater, 0)
		}
		pg := s.pages[pageIdx]
		dst := pg[pageOff:PageSize]
		n, err := r.Read(dst)
		if n > 0 {
			emptyReads = 0
			endOff := pageOff + n
			if endOff > s.highWater[pageIdx] {
				s.highWater[pageIdx] = endOff
			}
			s.size += int64(n)
			readTotal += int64(n)
		} else if err == nil {
			emptyReads++
			if emptyReads > 100 {
				return readTotal, io.ErrNoProgress
			}
		}

		if err == io.EOF {
			return readTotal, nil
		}
		if err != nil {
			return readTotal, err
		}
	}

	// Exactly MaxRequestBodyBytes read so far; probe 1 byte to distinguish exact 16 MiB EOF vs 16 MiB + 1.
	var probe [1]byte
	emptyReads = 0
	for {
		n, err := r.Read(probe[:])
		probe[0] = 0
		if n > 0 {
			return readTotal + int64(n), ErrRequestBodyTooLarge
		}
		if err == io.EOF {
			return readTotal, nil
		}
		if err != nil {
			return readTotal, err
		}
		emptyReads++
		if emptyReads > 100 {
			return readTotal, io.ErrNoProgress
		}
	}
}

// Release zeroes all written page bytes to prevent cross-request data residue
// and returns every page back to its pool. Safe to call multiple times.
func (s *SlabBuffer) Release() {
	if s == nil || s.released {
		return
	}
	for i, pg := range s.pages {
		if pg != nil {
			hw := s.highWater[i]
			if hw > 0 {
				clear(pg[:hw])
			}
			s.pages[i] = nil
			s.pool.put(pg)
		}
	}
	s.pages = nil
	s.highWater = nil
	s.size = 0
	s.released = true
}

// Reader returns a zero-copy reader over the entire buffered payload [0, Len()).
func (s *SlabBuffer) Reader() *SlabReader {
	if s == nil || s.released {
		return &SlabReader{}
	}
	return &SlabReader{
		slab:  s,
		start: 0,
		pos:   0,
		end:   s.size,
	}
}

// SectionReader returns a zero-copy reader over the sub-interval [start, end).
func (s *SlabBuffer) SectionReader(start, end int64) (*SlabReader, error) {
	if s == nil || s.released {
		return nil, errors.New("slab_buffer_released")
	}
	if start < 0 || end < start || end > s.size {
		return nil, errors.New("invalid_slab_section")
	}
	return &SlabReader{
		slab:  s,
		start: start,
		pos:   start,
		end:   end,
	}, nil
}

// CopyRange copies [start, end) into a fresh byte slice.
func (s *SlabBuffer) CopyRange(start, end int64) ([]byte, error) {
	sr, err := s.SectionReader(start, end)
	if err != nil {
		return nil, err
	}
	out := make([]byte, end-start)
	_, err = io.ReadFull(sr, out)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return out, nil
}

// SlabReader provides zero-copy full or segmented reading and seeking over a SlabBuffer.
type SlabReader struct {
	slab  *SlabBuffer
	start int64
	pos   int64
	end   int64
}

func (r *SlabReader) Len() int {
	rem := r.Size() - (r.pos - r.start)
	if rem <= 0 {
		return 0
	}
	return int(rem)
}

func (r *SlabReader) Size() int64 {
	if r == nil || r.end < r.start {
		return 0
	}
	return r.end - r.start
}

func (r *SlabReader) Reset() {
	if r != nil {
		r.pos = r.start
	}
}

func (r *SlabReader) Read(p []byte) (int, error) {
	if r == nil || r.slab == nil || r.slab.released || r.pos >= r.end {
		return 0, io.EOF
	}
	if len(p) == 0 {
		return 0, nil
	}
	var total int
	for len(p) > 0 && r.pos < r.end {
		pageIdx := int(r.pos / PageSize)
		pageOff := int(r.pos % PageSize)
		pageAvail := PageSize - pageOff
		rem := r.end - r.pos
		if int64(pageAvail) > rem {
			pageAvail = int(rem)
		}
		n := copy(p, r.slab.pages[pageIdx][pageOff:pageOff+pageAvail])
		p = p[n:]
		r.pos += int64(n)
		total += n
	}
	if total == 0 && r.pos >= r.end {
		return 0, io.EOF
	}
	return total, nil
}

func (r *SlabReader) ReadByte() (byte, error) {
	if r == nil || r.slab == nil || r.slab.released || r.pos >= r.end {
		return 0, io.EOF
	}
	pageIdx := int(r.pos / PageSize)
	pageOff := int(r.pos % PageSize)
	b := r.slab.pages[pageIdx][pageOff]
	r.pos++
	return b, nil
}

func (r *SlabReader) Seek(offset int64, whence int) (int64, error) {
	if r == nil || r.slab == nil || r.slab.released {
		return 0, errors.New("slab_buffer_released")
	}
	var abs int64
	switch whence {
	case io.SeekStart:
		abs = r.start + offset
	case io.SeekCurrent:
		abs = r.pos + offset
	case io.SeekEnd:
		abs = r.end + offset
	default:
		return 0, errors.New("invalid_whence")
	}
	if abs < r.start {
		return 0, errors.New("negative_position")
	}
	r.pos = abs
	return abs - r.start, nil
}

func (r *SlabReader) WriteTo(w io.Writer) (int64, error) {
	if r == nil || r.slab == nil || r.slab.released || r.pos >= r.end {
		return 0, nil
	}
	var written int64
	for r.pos < r.end {
		pageIdx := int(r.pos / PageSize)
		pageOff := int(r.pos % PageSize)
		pageAvail := PageSize - pageOff
		rem := r.end - r.pos
		if int64(pageAvail) > rem {
			pageAvail = int(rem)
		}
		chunk := r.slab.pages[pageIdx][pageOff : pageOff+pageAvail]
		n, err := w.Write(chunk)
		r.pos += int64(n)
		written += int64(n)
		if err != nil {
			return written, err
		}
		if n != len(chunk) {
			return written, io.ErrShortWrite
		}
	}
	return written, nil
}
