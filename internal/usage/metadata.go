package usage

import (
	"errors"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxMetadataNames is the most names the allow list of key metadata holds.
const MaxMetadataNames = 16

// MaxMetadataValue is the most characters of one value of key metadata.
const MaxMetadataValue = 128

// MetadataAttributePrefix starts the names of the access log attributes that carry a key's
// metadata, one attribute per name: portal.tags.<name>.
const MetadataAttributePrefix = "portal.tags."

var metadataName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)

var reservedMetadataNames = []string{"caller", "caller_kind", "client", "cost_center", "gateway", "unpriced"}

// ValidMetadataName reports whether name can be a name of key metadata: 1 to 32 characters of
// a-z, 0-9 and "_", starting with a letter, and none of the FOCUS tags the journal writes itself
// (agentgateway/caller, …/caller_kind, …/client, …/cost_center, …/gateway and …/unpriced).
func ValidMetadataName(name string) bool {
	return metadataName.MatchString(name) && !slices.Contains(reservedMetadataNames, name)
}

// ValidMetadataValue reports whether v can be a value of key metadata: 1 to MaxMetadataValue
// characters of valid UTF-8 without control characters and without space at either end.
func ValidMetadataValue(v string) bool {
	return v != "" && utf8.ValidString(v) && utf8.RuneCountInString(v) <= MaxMetadataValue &&
		strings.IndexFunc(v, unicode.IsControl) < 0 && strings.TrimSpace(v) == v
}

// MetadataParameterPrefix starts the query parameters that filter by key metadata, one per name:
// metadata.<name>=<value>.
const MetadataParameterPrefix = "metadata."

// MetadataFilter returns the pairs of key metadata that the query parameters metadata.<name>
// select, nil when there are none, or an error for a name or value that cannot be metadata or a
// name given twice.
func MetadataFilter(q url.Values) (map[string]string, error) {
	var (
		out  map[string]string
		errs []error
	)

	for _, param := range slices.Sorted(maps.Keys(q)) {
		name, ok := strings.CutPrefix(param, MetadataParameterPrefix)
		if !ok {
			continue
		}

		values := q[param]

		switch {
		case !ValidMetadataName(name):
			errs = append(errs, fmt.Errorf("%s: %q is not a metadata name", param, name))
		case len(values) != 1:
			errs = append(errs, fmt.Errorf("%s must be given once", param))
		case !ValidMetadataValue(values[0]):
			errs = append(errs, fmt.Errorf("%s must be 1 to %d characters without control characters or space at either end", param, MaxMetadataValue))
		default:
			if out == nil {
				out = map[string]string{}
			}

			out[name] = values[0]
		}
	}

	return out, errors.Join(errs...)
}
