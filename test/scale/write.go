package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	mrand "math/rand/v2"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mahauber/agentgateway-portal/internal/journal"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

type caller struct {
	n          int
	kind       usage.CallerKind
	id         string
	costCenter string
	maxCombos  int
}

func loadCallers(ctx context.Context, pool *pgxpool.Pool) (map[usage.CallerKind][]caller, error) {
	rows, err := pool.Query(ctx, "SELECT n, kind, id, cost_center, max_combos FROM scale_caller ORDER BY n")
	if err != nil {
		return nil, err
	}

	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (caller, error) {
		var c caller

		return c, r.Scan(&c.n, &c.kind, &c.id, &c.costCenter, &c.maxCombos)
	})
	if err != nil {
		return nil, err
	}

	out := map[usage.CallerKind][]caller{}
	for _, c := range list {
		out[c.kind] = append(out[c.kind], c)
	}

	return out, nil
}

func nanoEUR(n int64) string {
	return fmt.Sprintf("%d.%09d", n/1_000_000_000, n%1_000_000_000)
}

func entryFor(r *mrand.Rand, callers map[usage.CallerKind][]caller, day time.Time) journal.Entry {
	kind := usage.Person

	switch p := r.IntN(100); {
	case p >= 98:
		kind = usage.Agent
	case p >= 90:
		kind = usage.Machine
	case p >= 70:
		kind = usage.VirtualKey
	}

	c := callers[kind][r.IntN(len(callers[kind]))]
	j := 1 + r.IntN(c.maxCombos)

	m := (c.n + j) % pricedModels
	if c.n%97 == 0 && r.IntN(5) == 0 {
		j, m = 0, pricedModels
	}

	client := "unknown"
	if kind == usage.Person {
		client = clients[(c.n+2*j)%len(clients)]
	}

	mod := models[m]
	in, out := int64(200+r.IntN(3000)), int64(50+r.IntN(800))
	cacheRead, cacheWrite := in*int64(r.IntN(4))/10, in*int64(r.IntN(3))/100
	id := make([]byte, 16)
	_, _ = rand.Read(id)

	e := journal.Entry{
		OccurredAt: day.Add(time.Duration(r.IntN(86400)) * time.Second), RequestID: hex.EncodeToString(id),
		CallerKind: kind, CallerID: c.id, CostCenter: c.costCenter, Model: mod.model, RealModel: mod.realModel,
		InputTokens: in, OutputTokens: out, CacheRead: cacheRead, CacheWrite: cacheWrite,
		HTTPStatus: 200, Client: client, CostEUR: "0", Unpriced: mod.unpriced,
	}

	if kind == usage.Person {
		e.CallerName, e.Tier = personName(c.n), personTier(c.n)
	}

	if kind == usage.VirtualKey {
		e.Tags = map[string]string{"project": fmt.Sprintf("p-%d", c.n%7), "environment": "production"}
	}

	if !mod.unpriced {
		ci, co := (in-cacheRead-cacheWrite)*mod.input, out*mod.output
		cr, cw := cacheRead*mod.cacheRead, cacheWrite*mod.cacheW
		e.CostEUR = nanoEUR(ci + co + cr + cw)
		e.Split = journal.Split{Input: nanoEUR(ci), Output: nanoEUR(co), CacheRead: nanoEUR(cr), CacheWrite: nanoEUR(cw)}
	}

	return e
}

type writeLoad struct {
	entries int64
	batches []time.Duration
	reads   map[string][]time.Duration
	took    time.Duration
}

type reader struct {
	name string
	run  func(context.Context) (int64, error)
}

// load writes batches of entries for today with writers goroutines for the duration d, while
// each of len(readers) goroutines runs its reader again and again.
func load(ctx context.Context, store *journal.Store, callers map[usage.CallerKind][]caller, c config, readers []reader) (writeLoad, error) {
	ctx, cancel := context.WithTimeout(ctx, c.writeFor)
	defer cancel()

	var (
		mu   sync.Mutex
		wg   sync.WaitGroup
		res  = writeLoad{reads: map[string][]time.Duration{}}
		errs []error
	)

	fail := func(err error) {
		mu.Lock()

		errs = append(errs, err)
		mu.Unlock()
		cancel()
	}

	began := time.Now()

	for w := range c.writers {
		wg.Go(func() {
			r := mrand.New(mrand.NewPCG(uint64(w), uint64(began.UnixNano())))

			for ctx.Err() == nil {
				batch := make([]journal.Entry, c.batch)
				for i := range batch {
					batch[i] = entryFor(r, callers, c.today)
				}

				t := time.Now()

				n, err := store.Write(ctx, batch)
				if ctx.Err() != nil {
					return
				}

				if err != nil {
					fail(err)

					return
				}

				mu.Lock()
				res.entries += int64(n)
				res.batches = append(res.batches, time.Since(t))
				mu.Unlock()
			}
		})
	}

	for _, rd := range readers {
		wg.Go(func() {
			for ctx.Err() == nil {
				t := time.Now()

				_, err := rd.run(ctx)

				took := time.Since(t)
				if timedOut(err) {
					took, err = c.timeout, nil
				}

				if err != nil {
					if ctx.Err() == nil {
						fail(fmt.Errorf("%s: %w", rd.name, err))
					}

					return
				}

				mu.Lock()

				res.reads[rd.name] = append(res.reads[rd.name], took)
				mu.Unlock()
			}
		})
	}

	wg.Wait()

	res.took = time.Since(began)

	if len(errs) > 0 {
		return res, errs[0]
	}

	return res, nil
}
