package journal

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	"google.golang.org/protobuf/proto"

	"github.com/mahauber/agentgateway-portal/internal/usage"
)

const (
	maxText   = 255
	minStatus = 100
	maxStatus = 999
	maxTokens = 1_000_000_000_000
)

// Reason tells why a log record was not written to the journal.
type Reason string

// The reasons for ignoring a record. ReasonNoCost covers records without a model, such as tool
// calls, and model calls without a cost that did not succeed. ReasonTooManyTokens covers records
// with a token count above 10^12 in any direction. ReasonGatewayMismatch covers model calls of a
// gateway that the sender of the export request may not write for (WithGateways).
const (
	ReasonNoCost          Reason = "no_cost"
	ReasonNoCaller        Reason = "no_caller"
	ReasonInvalid         Reason = "invalid"
	ReasonOutOfRange      Reason = "out_of_range"
	ReasonTooManyTokens   Reason = "too_many_tokens"
	ReasonGatewayMismatch Reason = "gateway_mismatch"
)

var reasons = [...]Reason{ReasonNoCost, ReasonNoCaller, ReasonInvalid, ReasonOutOfRange, ReasonTooManyTokens, ReasonGatewayMismatch}

// Reasons lists every Reason.
func Reasons() []Reason {
	return slices.Clone(reasons[:])
}

// Entry is one model call as the journal records it. It never holds prompt or answer content.
type Entry struct {
	OccurredAt   time.Time
	RequestID    string
	CallerKind   usage.CallerKind
	CallerID     string
	CostCenter   string
	Model        string
	RealModel    string
	InputTokens  int64
	OutputTokens int64
	CacheRead    int64
	CacheWrite   int64
	CostEUR      string
	HTTPStatus   int64
	// Duration is how long the gateway took for the call, from the request to the end of the
	// response; HasDuration says whether the record carried it.
	Duration    time.Duration
	HasDuration bool
	Client      string
	// Gateway names the gateway that served the call, usage.DefaultGateway when the record does not
	// say.
	Gateway string
	// Split is the cost per token direction. Its parts add up to CostEUR, or are all empty when
	// the record carries no usable cost per direction.
	Split Split
	// Unpriced marks a successful call that the gateway logged without a cost because the model
	// has no price in its catalog; CostEUR and every part of Split are then 0.
	Unpriced bool
	// Tags is the metadata of the call's key, nil when the record carried none.
	Tags map[string]string
	// CallerName is the name of the caller its token gave, empty when the record carried none that
	// could be a name.
	CallerName string
	// Tier is the budget tier the gateway counted a person's or application's call on, empty when
	// the record does not say.
	Tier string
}

// Split is the cost of one call per token direction, as decimal strings. Input holds what the
// other three do not: the uncached input tokens and any cost the gateway reports outside the four
// directions, such as input audio or pages.
type Split struct {
	Input      string
	Output     string
	CacheRead  string
	CacheWrite string
}

// Decision is the outcome for one log record: an entry, or the reason it is ignored. Unsplit
// reports an entry whose record carries no usable cost per direction. Seen is set for a record ignored
// as ReasonNoCost that names the budget tier of a person or application, such as a refused call.
type Decision struct {
	Entry   Entry
	Reason  Reason
	Unsplit bool
	Seen    *TierSighting
}

// Window is the time range of records the journal accepts, from Start inclusive to End exclusive.
type Window struct {
	Start time.Time
	End   time.Time
}

func (w Window) holds(at time.Time) bool { return !at.Before(w.Start) && at.Before(w.End) }

// WindowAt returns the range accepted at now: from the start of the previous month in UTC, whose
// partition always exists, to one hour after now.
func WindowAt(now time.Time) Window {
	now = now.UTC()

	return Window{
		Start: time.Date(now.Year(), now.Month()-1, 1, 0, 0, 0, 0, time.UTC),
		End:   now.Add(time.Hour),
	}
}

// The client names that are not taken from a User-Agent.
const (
	ClientAgent   = "agent"
	ClientUnknown = "unknown"
)

const maxClient = 40

var (
	decimalCost   = regexp.MustCompile(`^[0-9]{1,15}(\.[0-9]{1,30})?$`)
	errNotPresent = errors.New("not present")
)

// Decide turns a log record into an entry, or says why it is ignored. A record with a model but no
// cost becomes an unpriced entry at 0 when its HTTP status is 2xx, and is ignored otherwise.
func (m Mapping) Decide(rec *logspb.LogRecord, res *resourcepb.Resource, window Window) Decision {
	attrs := make(map[string]*commonpb.AnyValue, len(rec.GetAttributes()))
	for _, kv := range rec.GetAttributes() {
		attrs[kv.GetKey()] = kv.GetValue()
	}

	model, modelErr := text(attrs, m.Model)
	cost, costErr := costOf(attrs, m.Cost)
	unpriced := errors.Is(costErr, errNotPresent)

	if errors.Is(modelErr, errNotPresent) || unpriced && !m.succeeded(attrs) {
		return Decision{Reason: ReasonNoCost, Seen: m.sighting(rec, attrs, window)}
	}

	if unpriced {
		cost, costErr = "0", nil
	}

	kind, caller, callerErr := m.caller(attrs)
	if errors.Is(callerErr, errNotPresent) {
		return Decision{Reason: ReasonNoCaller}
	}

	e, err := m.entry(rec, res, attrs)
	if reason := refusal(e, modelErr, costErr, callerErr, err); reason != "" {
		return Decision{Reason: reason}
	}

	e.Model, e.CostEUR, e.CallerKind, e.CallerID, e.Unpriced = model, cost, kind, caller, unpriced
	if e.RealModel == "" {
		e.RealModel = model
	}

	e.Client, e.Tier = m.clientAndTier(kind, attrs)

	if !window.holds(e.OccurredAt) {
		return Decision{Reason: ReasonOutOfRange}
	}

	if unpriced {
		e.Split = Split{Input: "0", Output: "0", CacheRead: "0", CacheWrite: "0"}

		return Decision{Entry: e}
	}

	split, ok := m.split(attrs, cost)
	e.Split = split

	return Decision{Entry: e, Unsplit: !ok}
}

func (m Mapping) sighting(rec *logspb.LogRecord, attrs map[string]*commonpb.AnyValue, window Window) *TierSighting {
	tier := label(attrs, m.Tier)
	if tier == "" {
		return nil
	}

	kind, caller, callerErr := m.caller(attrs)
	gateway, gatewayErr := m.gateway(attrs)
	at, atErr := occurredAt(rec)

	if errors.Join(callerErr, gatewayErr, atErr) != nil || kind != usage.Person && kind != usage.Machine || !window.holds(at) {
		return nil
	}

	return &TierSighting{At: at, Gateway: gateway, Caller: caller, Tier: tier}
}

func (m Mapping) gateway(attrs map[string]*commonpb.AnyValue) (string, error) {
	gateway, err := optional(text(attrs, m.Gateway))

	switch {
	case gateway == "":
		return usage.DefaultGateway, err
	case !usage.ValidGateway(gateway):
		return gateway, errors.New("not a gateway name")
	}

	return gateway, err
}

func (m Mapping) clientAndTier(kind usage.CallerKind, attrs map[string]*commonpb.AnyValue) (client, tier string) {
	switch kind {
	case usage.Agent:
		return ClientAgent, ""
	case usage.Person, usage.Machine:
		tier = label(attrs, m.Tier)
	case usage.VirtualKey:
	}

	return ClientName(userAgent(attrs, m.UserAgent)), tier
}

func refusal(e Entry, errs ...error) Reason {
	switch {
	case errors.Join(errs...) != nil:
		return ReasonInvalid
	case max(e.InputTokens, e.OutputTokens, e.CacheRead, e.CacheWrite) > maxTokens:
		return ReasonTooManyTokens
	default:
		return ""
	}
}

func (m Mapping) succeeded(attrs map[string]*commonpb.AnyValue) bool {
	status, err := count(attrs, m.HTTPStatus, maxStatus)

	return err == nil && status >= 200 && status < 300
}

func (m Mapping) entry(rec *logspb.LogRecord, res *resourcepb.Resource, attrs map[string]*commonpb.AnyValue) (Entry, error) {
	realModel, realErr := optional(text(attrs, m.RealModel))
	gateway, gatewayErr := m.gateway(attrs)
	costCenter, ccErr := optional(text(attrs, m.CostCenter))
	in, inErr := count(attrs, m.InputTokens, math.MaxInt64)
	out, outErr := count(attrs, m.OutputTokens, math.MaxInt64)
	cacheRead, readErr := count(attrs, m.CacheRead, math.MaxInt64)
	cacheWrite, writeErr := count(attrs, m.CacheWrite, math.MaxInt64)

	status, statusErr := count(attrs, m.HTTPStatus, maxStatus)
	if status != 0 && status < minStatus {
		statusErr = errors.New("not an http status")
	}

	at, atErr := occurredAt(rec)
	id, idErr := requestID(rec, res)
	took, timed := duration(attrs, m.Duration)

	return Entry{
		Tags:         m.tags(attrs),
		CallerName:   label(attrs, m.CallerName),
		Duration:     took,
		HasDuration:  timed,
		OccurredAt:   at,
		RequestID:    id,
		CostCenter:   costCenter,
		RealModel:    realModel,
		InputTokens:  in,
		OutputTokens: out,
		CacheRead:    cacheRead,
		CacheWrite:   cacheWrite,
		HTTPStatus:   status,
		Gateway:      gateway,
	}, errors.Join(realErr, gatewayErr, ccErr, inErr, outErr, readErr, writeErr, statusErr, atErr, idErr)
}

func (m Mapping) caller(attrs map[string]*commonpb.AnyValue) (usage.CallerKind, string, error) {
	ns, err := text(attrs, m.AgentNamespace)
	if !errors.Is(err, errNotPresent) {
		return usage.Agent, ns, err
	}

	kind, err := text(attrs, m.CallerKind)
	if errors.Is(err, errNotPresent) {
		kind, err = string(usage.Person), nil
	}

	if err != nil {
		return "", "", err
	}

	switch k := usage.CallerKind(kind); k {
	case usage.Person, usage.Machine:
		id, err := text(attrs, m.Person)
		if err != nil {
			id, err = text(attrs, m.Subject)
		}

		return k, id, err
	case usage.VirtualKey:
		id, err := text(attrs, m.VirtualKey)

		return k, id, err
	case usage.Agent:
	}

	return "", "", fmt.Errorf("caller kind %q is not person, machine or virtual_key", kind)
}

func (m Mapping) tags(attrs map[string]*commonpb.AnyValue) map[string]string {
	var out map[string]string

	for _, name := range m.MetadataNames {
		v := attrs[usage.MetadataAttributePrefix+name].GetStringValue()
		if !usage.ValidMetadataValue(v) {
			continue
		}

		if out == nil {
			out = map[string]string{}
		}

		out[name] = v
	}

	return out
}

func label(attrs map[string]*commonpb.AnyValue, names []string) string {
	s, err := text(attrs, names)
	if err != nil || strings.IndexFunc(s, unicode.IsControl) >= 0 || strings.TrimSpace(s) == "" {
		return ""
	}

	return s
}

func occurredAt(rec *logspb.LogRecord) (time.Time, error) {
	nanos := rec.GetTimeUnixNano()
	if nanos == 0 {
		nanos = rec.GetObservedTimeUnixNano()
	}

	if nanos == 0 || nanos > math.MaxInt64 {
		return time.Time{}, errors.New("no time")
	}

	return time.Unix(0, int64(nanos)).UTC().Truncate(time.Microsecond), nil
}

func requestID(rec *logspb.LogRecord, res *resourcepb.Resource) (string, error) {
	trace, span := rec.GetTraceId(), rec.GetSpanId()
	if len(trace) == 16 && len(span) == 8 && !zero(trace) && !zero(span) {
		return hex.EncodeToString(trace) + "-" + hex.EncodeToString(span), nil
	}

	opts := proto.MarshalOptions{Deterministic: true}

	recBytes, err := opts.Marshal(rec)
	if err != nil {
		return "", fmt.Errorf("marshal record: %w", err)
	}

	resBytes, err := opts.Marshal(res)
	if err != nil {
		return "", fmt.Errorf("marshal resource: %w", err)
	}

	sum := sha256.Sum256(append(recBytes, resBytes...))

	return "sha256-" + hex.EncodeToString(sum[:16]), nil
}

func zero(b []byte) bool {
	for _, c := range b {
		if c != 0 {
			return false
		}
	}

	return true
}

func lookup(attrs map[string]*commonpb.AnyValue, names []string) (*commonpb.AnyValue, bool) {
	for _, name := range names {
		if v, ok := attrs[name]; ok && v.GetValue() != nil {
			return v, true
		}
	}

	return nil, false
}

func optional(s string, err error) (string, error) {
	if errors.Is(err, errNotPresent) {
		return "", nil
	}

	return s, err
}

func text(attrs map[string]*commonpb.AnyValue, names []string) (string, error) {
	v, ok := lookup(attrs, names)
	if !ok {
		return "", errNotPresent
	}

	s, isString := v.GetValue().(*commonpb.AnyValue_StringValue)

	switch {
	case !isString:
		return "", errors.New("not a string")
	case s.StringValue == "":
		return "", errNotPresent
	case len(s.StringValue) > maxText || strings.ContainsRune(s.StringValue, 0) || !utf8.ValidString(s.StringValue):
		return "", errors.New("not a short text")
	}

	return s.StringValue, nil
}

func count(attrs map[string]*commonpb.AnyValue, names []string, highest int64) (int64, error) {
	v, ok := lookup(attrs, names)
	if !ok {
		return 0, nil
	}

	var n int64

	switch x := v.GetValue().(type) {
	case *commonpb.AnyValue_IntValue:
		n = x.IntValue
	case *commonpb.AnyValue_StringValue:
		parsed, err := strconv.ParseInt(x.StringValue, 10, 64)
		if err != nil {
			return 0, errors.New("not a whole number")
		}

		n = parsed
	default:
		return 0, errors.New("not a whole number")
	}

	if n < 0 || n > highest {
		return 0, errors.New("out of range")
	}

	return n, nil
}

var milliseconds = regexp.MustCompile(`^[0-9]{1,9}ms$`)

func duration(attrs map[string]*commonpb.AnyValue, names []string) (time.Duration, bool) {
	v, ok := lookup(attrs, names)
	if !ok {
		return 0, false
	}

	s := v.GetStringValue()
	if !milliseconds.MatchString(s) {
		return 0, false
	}

	n, err := strconv.ParseInt(strings.TrimSuffix(s, "ms"), 10, 64)

	return time.Duration(n) * time.Millisecond, err == nil
}

func costOf(attrs map[string]*commonpb.AnyValue, names []string) (string, error) {
	v, ok := lookup(attrs, names)
	if !ok {
		return "", errNotPresent
	}

	return amount(v)
}

func amount(v *commonpb.AnyValue) (string, error) {
	var s string

	switch x := v.GetValue().(type) {
	case *commonpb.AnyValue_StringValue:
		s = x.StringValue
	case *commonpb.AnyValue_DoubleValue:
		s = strconv.FormatFloat(x.DoubleValue, 'f', -1, 64)
	case *commonpb.AnyValue_IntValue:
		s = strconv.FormatInt(x.IntValue, 10)
	}

	if !decimalCost.MatchString(s) {
		return "", errors.New("not a decimal")
	}

	return s, nil
}

// ClientName returns the product token of a User-Agent header: the text before the first "/" or
// space, lower-cased, without any character but a-z, 0-9, ".", "_" and "-", cut to 40 characters.
// It returns "unknown" when nothing is left.
func ClientName(userAgent string) string {
	token, _, _ := strings.Cut(strings.TrimSpace(userAgent), "/")
	token, _, _ = strings.Cut(token, " ")

	var b strings.Builder

	for _, r := range strings.ToLower(token) {
		if b.Len() == maxClient {
			break
		}

		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-' {
			b.WriteRune(r)
		}
	}

	if b.Len() == 0 {
		return ClientUnknown
	}

	return b.String()
}

func userAgent(attrs map[string]*commonpb.AnyValue, names []string) string {
	v, ok := lookup(attrs, names)
	if !ok {
		return ""
	}

	return v.GetStringValue()
}
