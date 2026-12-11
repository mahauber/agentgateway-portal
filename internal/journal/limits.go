package journal

import (
	"errors"
	"fmt"

	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/reflect/protoreflect"
)

const (
	defaultMaxBodyBytes  = 4 << 20
	defaultMaxRecords    = 2048
	defaultMaxConcurrent = 4
	messagesPerRecord    = 128
	maxDepth             = 32
)

// Limits bound what the intake takes. Zero fields take their defaults.
type Limits struct {
	// MaxBodyBytes is the largest body of one request, compressed and decoded, 4 MiB by default.
	MaxBodyBytes int
	// MaxRecords is the most log records in one request, 2048 by default. A request may also hold
	// at most 128 protobuf messages per allowed record: records, attributes and their values.
	MaxRecords int
	// MaxConcurrent is the most requests the intake reads and writes at once, 4 by default; a
	// request beyond it is answered 503, which the sender retries.
	MaxConcurrent int
}

func (l Limits) withDefaults() Limits {
	if l.MaxBodyBytes <= 0 {
		l.MaxBodyBytes = defaultMaxBodyBytes
	}

	if l.MaxRecords <= 0 {
		l.MaxRecords = defaultMaxRecords
	}

	if l.MaxConcurrent <= 0 {
		l.MaxConcurrent = defaultMaxConcurrent
	}

	return l
}

var (
	errMalformed = errors.New("body is not an OTLP logs export request")
	errTooDeep   = errors.New("values are nested too deeply")
	errTooMany   = errors.New("too many records or values")
)

var (
	logsDataDesc  = (&logspb.LogsData{}).ProtoReflect().Descriptor()
	logRecordName = (&logspb.LogRecord{}).ProtoReflect().Descriptor().FullName()
)

type census struct {
	records, messages       int
	maxRecords, maxMessages int
}

func (l Limits) count(b []byte) error {
	c := census{maxRecords: l.MaxRecords, maxMessages: l.MaxRecords * messagesPerRecord}

	return c.walk(b, logsDataDesc, 0)
}

func (c *census) walk(b []byte, md protoreflect.MessageDescriptor, depth int) error {
	if depth > maxDepth {
		return errTooDeep
	}

	c.messages++
	if md.FullName() == logRecordName {
		c.records++
	}

	if c.records > c.maxRecords || c.messages > c.maxMessages {
		return fmt.Errorf("%w: at most %d log records and %d messages", errTooMany, c.maxRecords, c.maxMessages)
	}

	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return errMalformed
		}

		b = b[n:]

		if typ != protowire.BytesType {
			if n = protowire.ConsumeFieldValue(num, typ, b); n < 0 {
				return errMalformed
			}

			b = b[n:]

			continue
		}

		v, n := protowire.ConsumeBytes(b)
		if n < 0 {
			return errMalformed
		}

		b = b[n:]

		if fd := md.Fields().ByNumber(num); fd != nil && fd.Kind() == protoreflect.MessageKind {
			if err := c.walk(v, fd.Message(), depth+1); err != nil {
				return err
			}
		}
	}

	return nil
}
