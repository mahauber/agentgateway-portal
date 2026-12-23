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

// MaxFiles is the most documents of one kind, of people for themselves or of admins, that are built
// or sent at once.
const MaxFiles = 32

// ErrTooLarge is returned by an export whose document would exceed MaxFileBytes.
var ErrTooLarge = errors.New("people: the document is larger than an export may be")

const (
	chunkBytes   = 32 << 10
	largestFiles = 3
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

type lane struct {
	mu       sync.Mutex
	building bool
	people   map[string]int
	reserved int
}

func newLane() *lane { return &lane{people: map[string]int{}} }

func (l *lane) run(who string, limit int, build func(io.Writer) error, send func(*file) error) error {
	if !l.enter(who, limit) {
		return ErrBusy
	}
	defer l.leave(who)

	f, err := l.build(who, limit, build)
	if err != nil {
		return err
	}

	return send(f)
}

func (l *lane) enter(who string, limit int) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	if _, active := l.people[who]; active || l.building || len(l.people) == MaxFiles || l.reserved+limit > largestFiles*limit {
		return false
	}

	l.building = true
	l.people[who] = limit
	l.reserved += limit

	return true
}

func (l *lane) build(who string, limit int, write func(io.Writer) error) (*file, error) {
	f := &file{limit: limit}

	defer func() {
		l.mu.Lock()
		defer l.mu.Unlock()

		used := min(limit, len(f.chunks)*chunkBytes)

		l.building = false
		l.reserved -= l.people[who] - used
		l.people[who] = used
	}()

	z := gzip.NewWriter(f)

	return f, errors.Join(write(z), z.Close())
}

func (l *lane) leave(who string) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.reserved -= l.people[who]
	delete(l.people, who)
}
