package usage

import (
	"net/url"
	"reflect"
	"strings"
	"testing"
)

func TestValidMetadata(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name, value string
		expected    bool
	}{
		{"project", "Search relaunch 2027", true},
		{"cost_owner_2", "ä", true},
		{"project", strings.Repeat("ä", 128), true},
		{"Project", "a", false},
		{"2fa", "a", false},
		{"cost-owner", "a", false},
		{strings.Repeat("a", 33), "a", false},
		{"cost_center", "a", false},
		{"gateway", "a", false},
		{"project", "", false},
		{"project", " a", false},
		{"project", "a\nb", false},
		{"project", strings.Repeat("a", 129), false},
		{"project", "\xff", false},
	} {
		if got := ValidMetadataName(tt.name) && ValidMetadataValue(tt.value); got != tt.expected {
			t.Errorf("%q=%q valid = %v, want %v", tt.name, tt.value, got, tt.expected)
		}
	}
}

func TestMetadataFilter(t *testing.T) {
	t.Parallel()

	got, err := MetadataFilter(url.Values{"metadata.project": {"search"}, "metadata.environment": {"prod"}, "gateway": {"x"}})
	if err != nil || !reflect.DeepEqual(got, map[string]string{"project": "search", "environment": "prod"}) {
		t.Errorf("MetadataFilter() = %v, %v", got, err)
	}

	if got, err := MetadataFilter(url.Values{"model": {"low"}}); got != nil || err != nil {
		t.Errorf("MetadataFilter() without metadata = %v, %v; want nil", got, err)
	}

	for _, q := range []url.Values{
		{"metadata.Project": {"a"}},
		{"metadata.unpriced": {"true"}},
		{"metadata.project": {""}},
		{"metadata.project": {"a", "b"}},
	} {
		if _, err := MetadataFilter(q); err == nil {
			t.Errorf("MetadataFilter(%v) passed", q)
		}
	}
}
