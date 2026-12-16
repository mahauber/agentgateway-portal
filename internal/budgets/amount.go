package budgets

// Source says where an amount comes from.
type Source string

// The sources of amounts: set in the portal, or a default from the chart's values in Git, which the
// portal only reads. A portal amount of the same descriptor and values takes precedence.
const (
	SourcePortal  Source = "portal"
	SourceDefault Source = "default"
)

// Amount is the monthly amount of one value of a budget dimension: the values of the dimension's
// first entries, the rest open, and the amount in budget units. No values is the dimension's
// default.
type Amount struct {
	Descriptor []string `json:"descriptor"`
	Values     []string `json:"values"`
	Units      int64    `json:"units"`
}

// Key identifies what the amount sizes.
func (a Amount) Key() string { return Key(a.Descriptor, a.Values) }
