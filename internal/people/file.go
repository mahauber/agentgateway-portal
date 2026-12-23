package people

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"sync"
)

// MaxFileBytes is the largest document an export may give, compressed with gzip.
const MaxFileBytes = 16 << 20

// ErrTooLarge is returned by an export whose document would exceed MaxFileBytes.
var ErrTooLarge = errors.New("people: the document is larger than an export may be")

const (
	chunkBytes   = 32 << 10
	waitingFiles = 2
)

type file struct {
	chunks [][]byte
	size   int
	limit  int
}

func (f *file) Write(b []byte) (int, error) {
	if f.size+len(b) > f.limit {
		return 0, ErrTooLarge
	}

	for rest := b; len(rest) > 0; {
		last := len(f.chunks) - 1
		if last < 0 || len(f.chunks[last]) == chunkBytes {
			f.chunks = append(f.chunks, make([]byte, 0, chunkBytes))
			last++
		}

		n := min(len(rest), chunkBytes-len(f.chunks[last]))
		f.chunks[last] = append(f.chunks[last], rest[:n]...)
		rest = rest[n:]
	}

	f.size += len(b)

	return len(b), nil
}

func (f *file) send(w io.Writer, compressed bool) error {
	readers := make([]io.Reader, 0, len(f.chunks))
	for _, c := range f.chunks {
		readers = append(readers, bytes.NewReader(c))
	}

	stored := io.MultiReader(readers...)
	if compressed {
		_, err := io.Copy(w, stored)

		return err
	}

	z, err := gzip.NewReader(stored)
	if err != nil {
		return err
	}

	_, err = io.Copy(w, z) //nolint:gosec // the portal compressed the document itself, below MaxFileBytes

	return err
}

func (f *file) held() int { return len(f.chunks) * chunkBytes }

type lane struct {
	slot    chan struct{}
	mu      sync.Mutex
	waiting int
}

func newLane() *lane { return &lane{slot: make(chan struct{}, 1)} }

func (l *lane) build(limit int, write func(io.Writer) error) (*file, error) {
	select {
	case l.slot <- struct{}{}:
		defer func() { <-l.slot }()
	default:
		return nil, ErrBusy
	}

	f := &file{limit: limit}
	z := gzip.NewWriter(f)

	if err := errors.Join(write(z), z.Close()); err != nil {
		return nil, err
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if l.waiting+f.held() > waitingFiles*max(limit, chunkBytes) {
		return nil, ErrBusy
	}

	l.waiting += f.held()

	return f, nil
}

func (l *lane) release(f *file) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.waiting -= f.held()
}
