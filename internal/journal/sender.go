package journal

import (
	"context"
	"fmt"
	"net/http"
	"slices"

	"google.golang.org/protobuf/encoding/protowire"
)

type senderKey struct{}

type sender struct {
	name     string
	gateways []string
	observe  bool
}

// WithGateways returns a copy of ctx under which Ingest writes only the model calls of the named
// gateways and refuses every other one as ReasonGatewayMismatch; name identifies the sender in
// the log. Without it Ingest writes the calls of every gateway.
func WithGateways(ctx context.Context, name string, gateways []string) context.Context {
	return context.WithValue(ctx, senderKey{}, sender{name: name, gateways: slices.Clone(gateways)})
}

// ObserveGateways returns a copy of ctx under which Ingest writes the model calls of every gateway
// but counts those of gateways other than the named ones as observed mismatches; name identifies
// the sender in the log.
func ObserveGateways(ctx context.Context, name string, gateways []string) context.Context {
	return context.WithValue(ctx, senderKey{}, sender{name: name, gateways: slices.Clone(gateways), observe: true})
}

func senderOf(ctx context.Context) (sender, bool) {
	s, ok := ctx.Value(senderKey{}).(sender)

	return s, ok
}

func (s sender) allows(gateway string) bool {
	return slices.Contains(s.gateways, gateway)
}

func partialSuccess(w http.ResponseWriter, rejected uint64) {
	msg := fmt.Sprintf("%d log records name a gateway the sender may not write for", rejected)

	inner := protowire.AppendTag(nil, 1, protowire.VarintType)
	inner = protowire.AppendVarint(inner, rejected)
	inner = protowire.AppendTag(inner, 2, protowire.BytesType)
	inner = protowire.AppendString(inner, msg)

	b := protowire.AppendTag(nil, 1, protowire.BytesType)
	b = protowire.AppendBytes(b, inner)

	w.Header().Set("Content-Type", protobufType)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(b)
}
