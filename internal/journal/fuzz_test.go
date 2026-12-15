package journal

import (
	"math/big"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	"google.golang.org/protobuf/proto"

	"github.com/mahauber/agentgateway-portal/internal/usage"
)

func FuzzIngestServeHTTP(f *testing.F) {
	f.Add(export(f, agentCall(), personCall(), keyCall()), false)
	f.Add(zipped(f, export(f, agentCall())), true)
	f.Add([]byte{0x0a, 0x02, 0x0a, 0x00}, false)
	f.Add([]byte{0xff, 0xff}, true)

	f.Fuzz(func(t *testing.T, body []byte, gzipped bool) {
		h := newIngest(&fakeWriter{seen: map[string]bool{}})

		headers := map[string]string{}
		if gzipped {
			headers["Content-Encoding"] = "gzip"
		}

		w := post(h, body, headers)

		allowed := []int{http.StatusOK, http.StatusBadRequest, http.StatusRequestEntityTooLarge}
		if !slices.Contains(allowed, w.Code) {
			t.Fatalf("status = %d for a body of %d bytes", w.Code, len(body))
		}

		if w.Code == http.StatusOK {
			return
		}

		if code, _ := statusMessage(t, w.Body.Bytes()); code != codeInvalidArgument {
			t.Errorf("status code = %d, want INVALID_ARGUMENT", code)
		}
	})
}

func FuzzMappingDecide(f *testing.F) {
	for _, rec := range []*logspb.LogRecord{agentCall(), personCall(str("caller_kind", "machine")), keyCall()} {
		b, err := proto.Marshal(rec)
		if err != nil {
			f.Fatal(err)
		}

		f.Add(b, "", "", int64(0))
	}

	f.Add([]byte{}, "caller_kind", "virtual_key", int64(-1))
	f.Add([]byte{}, "agw.ai.usage.cost.total", "1e-3", int64(1))
	f.Add([]byte{}, "portal.tags.project", " search\x00", int64(1))

	f.Fuzz(func(t *testing.T, raw []byte, key, value string, number int64) {
		rec := &logspb.LogRecord{}
		if err := proto.Unmarshal(raw, rec); err != nil {
			return
		}

		rec.Attributes = append(rec.Attributes,
			str(key, value),
			num(key+".n", number),
			&commonpb.KeyValue{Key: value, Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_IntValue{IntValue: number}}},
		)

		m := DefaultMapping()
		m.MetadataNames = []string{"project"}

		d := m.Decide(rec, &resourcepb.Resource{}, testWindow)
		if d.Reason != "" {
			if !slices.Contains(Reasons(), d.Reason) || !reflect.DeepEqual(d.Entry, Entry{}) {
				t.Fatalf("decision %+v carries an entry or an unknown reason", d)
			}

			return
		}

		checkEntry(t, d.Entry)
	})
}

func FuzzMappingSplit(f *testing.F) {
	f.Add("0.0342000", 0.012, 0.004, 0.003, "0.0015", 0.0002)
	f.Add("0.33345678901234567891", 0.12345678901234567891, 0.0, 0.0, "0", 0.0)
	f.Add("0.01", 0.012, 0.0, 0.0, "0", 0.0)
	f.Add("3", 2.0, 0.0, 0.0, "1", 0.0)
	f.Add("0", 0.0, 0.0, 0.0, "", -1.0)

	f.Fuzz(func(t *testing.T, total string, output, reasoning, cacheRead float64, cacheWrite string, cacheWrite1h float64) {
		rec := agentCall(
			dbl("agw.ai.usage.cost.output", output), dbl("agw.ai.usage.cost.reasoning", reasoning),
			dbl("agw.ai.usage.cost.cache_read", cacheRead), str("agw.ai.usage.cost.cache_write", cacheWrite),
			dbl("agw.ai.usage.cost.cache_write_details.1h", cacheWrite1h),
		)
		rec.Attributes = append(without(rec.Attributes, "agw.ai.usage.cost.total"), str("agw.ai.usage.cost.total", total))

		d := DefaultMapping().Decide(rec, &resourcepb.Resource{}, testWindow)
		if d.Reason != "" {
			if d.Reason != ReasonInvalid || d.Unsplit || !reflect.DeepEqual(d.Entry, Entry{}) {
				t.Fatalf("decision %+v", d)
			}

			return
		}

		if d.Unsplit != (d.Entry.Split == Split{}) {
			t.Fatalf("unsplit %t with split %+v", d.Unsplit, d.Entry.Split)
		}

		checkEntry(t, d.Entry)
	})
}

func checkSplit(t *testing.T, e Entry) {
	t.Helper()

	if e.Split == (Split{}) {
		return
	}

	sum := new(big.Rat)

	for _, part := range []string{e.Split.Input, e.Split.Output, e.Split.CacheRead, e.Split.CacheWrite} {
		r, ok := new(big.Rat).SetString(part)
		if !ok || !decimalCost.MatchString(part) {
			t.Fatalf("part %q of %+v is not a decimal", part, e.Split)
		}

		sum.Add(sum, r)
	}

	if total, ok := new(big.Rat).SetString(e.CostEUR); !ok || total.Cmp(sum) != 0 {
		t.Errorf("split %+v adds up to %s, not to the total %s", e.Split, sum.FloatString(40), e.CostEUR)
	}
}

func checkEntry(t *testing.T, e Entry) {
	t.Helper()

	if !slices.Contains([]usage.CallerKind{usage.Agent, usage.Person, usage.Machine, usage.VirtualKey}, e.CallerKind) {
		t.Errorf("caller kind %q", e.CallerKind)
	}

	for _, s := range []string{e.CallerID, e.Model, e.RealModel} {
		if s == "" {
			t.Errorf("empty caller, model or real model in %+v", e)
		}
	}

	for _, s := range []string{e.CallerID, e.CostCenter, e.Model, e.RealModel, e.Client, e.RequestID} {
		if len(s) > maxText || strings.ContainsRune(s, 0) || !utf8.ValidString(s) {
			t.Errorf("text %q is too long, holds a nul byte or is not UTF-8", s)
		}
	}

	for name, value := range e.Tags {
		if name != "project" || !usage.ValidMetadataValue(value) {
			t.Errorf("tag %q=%q is not allowed", name, value)
		}
	}

	checkAmounts(t, e)
	checkSplit(t, e)
}

func checkAmounts(t *testing.T, e Entry) {
	t.Helper()

	if !decimalCost.MatchString(e.CostEUR) {
		t.Errorf("cost %q is not a decimal", e.CostEUR)
	}

	if e.InputTokens < 0 || e.OutputTokens < 0 || e.CacheRead < 0 || e.CacheWrite < 0 || e.HTTPStatus != 0 && (e.HTTPStatus < minStatus || e.HTTPStatus > maxStatus) {
		t.Errorf("tokens or status out of range in %+v", e)
	}

	if e.OccurredAt.Before(testWindow.Start) || !e.OccurredAt.Before(testWindow.End) || e.OccurredAt.Location() != time.UTC {
		t.Errorf("time %v outside the window or not in UTC", e.OccurredAt)
	}

	if len(e.Client) > maxClient {
		t.Errorf("client %q longer than %d", e.Client, maxClient)
	}
}
