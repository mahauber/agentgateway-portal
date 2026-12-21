package keys

import (
	"fmt"
	"maps"
	"math/big"
	"net/mail"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mahauber/agentgateway-portal/internal/budget"
	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/money"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

var (
	namePattern       = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,40}[a-z0-9])?$`)
	costCenterPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,63}$`)
	modelPattern      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@+-]{0,252}$`)
)

const (
	maxPurpose = 200
	maxReason  = 500
	maxEmail   = 254
	maxGroup   = 256
	maxSubject = 255
	maxName    = 200
	maxModels  = 64
	maxLimit   = 1_000_000_000_000

	maxIntervalDays = 3650
	// MaxThrottleRequestsPerMinute is the highest rate of a throttled key.
	MaxThrottleRequestsPerMinute = 1_000_000_000
	// AllModels in a key's models admits every model.
	AllModels = "*"
)

// Settings are the parts of a key an admin chooses. A limit of 0 is unset. BudgetMode is what
// happens once the monthly budget is used up; ThrottleRequestsPerMinute is the rate of a key in
// the mode budget.Throttle and 0 in every other mode. RotationInterval is how long a generation
// may be in use before its rotation is due, 0 for a key without scheduled rotation. Owner answers
// for the key and receives its notices; it is zero only for a key from before owners whose creator
// is unknown. Metadata holds the key's metadata pairs, nil when it has none. Alerts is where the
// key's alerts go, zero for none.
type Settings struct {
	Owner                     identity.Contact
	Metadata                  map[string]string
	Alerts                    Alerts
	Purpose                   string
	CostCenter                string
	Models                    []string
	MonthlyBudget             money.Units
	BudgetMode                budget.Mode
	ThrottleRequestsPerMinute int64
	Expires                   time.Time
	RequestsPerMinute         int64
	TokensPerMinute           int64
	RotationInterval          time.Duration
}

func (v Settings) normalized() Settings {
	if len(v.Metadata) == 0 {
		v.Metadata = nil
	}

	if v.BudgetMode == "" {
		v.BudgetMode = budget.Hard
	}

	if v.BudgetMode != budget.Throttle {
		v.ThrottleRequestsPerMinute = 0
	}

	v.Alerts = v.Alerts.normalized()

	return v
}

// ValidName reports whether name is a valid key name.
func ValidName(name string) bool {
	return namePattern.MatchString(name)
}

func (s *Service) checkSettings(v Settings) []string {
	v = v.normalized()

	var p []string

	if v.Purpose == "" {
		p = append(p, "purpose is required")
	} else if msg := checkText(v.Purpose, maxPurpose); msg != "" {
		p = append(p, "purpose "+msg)
	}

	if !costCenterPattern.MatchString(v.CostCenter) {
		p = append(p, "cost_center must be 1 to 64 letters, digits or ._/- and start with a letter or digit")
	}

	p = append(p, checkModels(v.Models)...)

	switch {
	case v.MonthlyBudget <= 0:
		p = append(p, "monthly_budget must be positive")
	case s.opts.MaxMonthlyBudget > 0 && v.MonthlyBudget > s.opts.MaxMonthlyBudget:
		p = append(p, fmt.Sprintf("monthly_budget must be at most %s", s.opts.MaxMonthlyBudget))
	default:
		if _, ok := s.budgetUnits(v.MonthlyBudget); !ok {
			p = append(p, "monthly_budget cannot be expressed in whole budget units")
		}
	}

	p = append(p, checkMode(v)...)

	p = append(p, checkOwner(v.Owner)...)

	p = append(p, checkAlerts(v.Alerts)...)

	if v.RequestsPerMinute < 0 || v.RequestsPerMinute > maxLimit {
		p = append(p, "requests_per_minute must be positive")
	}

	if v.TokensPerMinute < 0 || v.TokensPerMinute > maxLimit {
		p = append(p, "tokens_per_minute must be positive")
	}

	if v.RotationInterval < 0 {
		p = append(p, "rotation_interval_days must not be negative")
	}

	return p
}

func checkOwner(o identity.Contact) []string {
	var p []string

	switch o.Kind {
	case "":
		if o.IsZero() {
			return nil
		}

		return []string{"owner.kind must be person, group or subject"}
	case identity.ContactPerson:
		p = checkEmailOwner(o)
	case identity.ContactGroup:
		p = checkGroupOwner(o)
	case identity.ContactSubject:
		p = checkSubjectOwner(o)
	default:
		return []string{"owner.kind must be person, group or subject"}
	}

	if msg := checkText(o.Name, maxName); msg != "" {
		p = append(p, "owner.name "+msg)
	}

	return p
}

func emailProblem(email string) []string {
	if a, err := mail.ParseAddress(email); err != nil || a.Address != email || len(email) > maxEmail {
		return []string{fmt.Sprintf("owner.email must be an e-mail address of at most %d characters", maxEmail)}
	}

	return nil
}

func checkEmailOwner(o identity.Contact) []string {
	p := emailProblem(o.Email)

	if o.Group != "" {
		p = append(p, "owner of kind person takes no group")
	}

	return p
}

func checkGroupOwner(o identity.Contact) []string {
	var p []string

	switch {
	case o.Group == "" && o.Email == "":
		p = append(p, groupRequired)
	case o.Group != "" && (strings.TrimSpace(o.Group) != o.Group || checkText(o.Group, maxGroup) != ""):
		p = append(p, fmt.Sprintf("owner.group must be the group as the groups claim carries it, "+
			"1 to %d characters without control characters or space at either end", maxGroup))
	}

	if o.Email != "" {
		p = append(p, emailProblem(o.Email)...)
	}

	if o.Subject != "" || o.Issuer != "" {
		p = append(p, "owner of kind group takes no subject or issuer")
	}

	return p
}

const groupRequired = "owner.group is required for the kind group"

func checkOwnerInput(o identity.Contact) []string {
	var p []string

	if o.Kind == identity.ContactPerson && (o.Subject != "" || o.Issuer != "") {
		p = append(p, "owner of kind person takes no subject or issuer")
	}

	if !o.BoundAt.IsZero() {
		p = append(p, "owner takes no bound_at")
	}

	if !o.AmbiguousSince.IsZero() {
		p = append(p, "owner takes no ambiguous_since")
	}

	return p
}

func keptBinding(cur, next identity.Contact) identity.Contact {
	if cur.Bound() && next.Kind == identity.ContactPerson && !next.Bound() && strings.EqualFold(cur.Email, next.Email) {
		next.Subject, next.Issuer, next.BoundAt = cur.Subject, cur.Issuer, cur.BoundAt
	}

	return next
}

func checkNamedOwner(o identity.Contact) []string {
	if o.Kind == identity.ContactGroup && o.Group == "" {
		return []string{groupRequired}
	}

	return nil
}

func checkSubjectOwner(o identity.Contact) []string {
	var p []string

	if o.Subject == "" {
		p = append(p, "owner.subject is required for the kind subject")
	} else if msg := checkText(o.Subject, maxSubject); msg != "" {
		p = append(p, "owner.subject "+msg)
	}

	if msg := checkText(o.Issuer, maxSubject); msg != "" {
		p = append(p, "owner.issuer "+msg)
	}

	if o.Email != "" || o.Group != "" {
		p = append(p, "owner of kind subject takes no email or group")
	}

	return p
}

func (s *Service) checkMetadata(m, kept map[string]string) []string {
	var p []string

	for _, name := range slices.Sorted(maps.Keys(m)) {
		value := m[name]
		if old, ok := kept[name]; ok && old == value {
			continue
		}

		if !slices.Contains(s.opts.MetadataNames, name) {
			p = append(p, fmt.Sprintf("metadata %q is not allowed; allowed are %v", name, s.opts.MetadataNames))

			continue
		}

		if !usage.ValidMetadataValue(value) {
			p = append(p, fmt.Sprintf("metadata %s must be 1 to %d characters without control characters or space at either end", name, usage.MaxMetadataValue))
		}
	}

	return p
}

func checkMode(v Settings) []string {
	if !v.BudgetMode.Valid() {
		return []string{fmt.Sprintf("budget_mode must be one of %v", budget.Modes)}
	}

	if v.BudgetMode == budget.Throttle && (v.ThrottleRequestsPerMinute < 1 || v.ThrottleRequestsPerMinute > MaxThrottleRequestsPerMinute) {
		return []string{fmt.Sprintf("throttle_requests_per_minute must be 1 to %d in the budget mode throttle", MaxThrottleRequestsPerMinute)}
	}

	return nil
}

func (s *Service) checkOffered(m budget.Mode) []string {
	if m.Valid() && !slices.Contains(s.opts.BudgetModes, m) {
		return []string{fmt.Sprintf("budget_mode %s is not offered; offered are %v", m, s.opts.BudgetModes)}
	}

	return nil
}

func (s *Service) checkChanged(cur, next Settings) []string {
	var p []string

	if next.BudgetMode != cur.BudgetMode {
		p = append(p, s.checkOffered(next.BudgetMode)...)
	}

	if next.RotationInterval != cur.RotationInterval {
		p = append(p, s.checkInterval(next.RotationInterval)...)
	}

	if next.Alerts.Channel != cur.Alerts.Channel {
		p = append(p, s.checkAlertChannel(next.Alerts)...)
	}

	return p
}

func (s *Service) checkInterval(d time.Duration) []string {
	if d > 0 && !slices.Contains(s.opts.RotationIntervals, d) {
		return []string{fmt.Sprintf("rotation_interval_days must be one of %v or none", days(s.opts.RotationIntervals))}
	}

	return nil
}

func days(ds []time.Duration) []int {
	out := make([]int, 0, len(ds))
	for _, d := range ds {
		out = append(out, int(d/day))
	}

	return out
}

func (s *Service) checkExpires(t, now time.Time) []string {
	switch {
	case !t.After(now):
		return []string{"expires must lie in the future"}
	case t.After(now.Add(s.opts.MaxLifetime)):
		return []string{fmt.Sprintf("expires must lie within %s from now", s.opts.MaxLifetime)}
	}

	return nil
}

func checkModels(models []string) []string {
	if len(models) == 0 || len(models) > maxModels {
		return []string{fmt.Sprintf("models must list 1 to %d models", maxModels)}
	}

	var p []string

	for i, m := range models {
		if m != AllModels && !modelPattern.MatchString(m) {
			p = append(p, fmt.Sprintf("model %q is not a valid model name", m))
		}

		if slices.Contains(models[:i], m) {
			p = append(p, fmt.Sprintf("model %q is listed twice", m))
		}
	}

	return p
}

func checkReason(reason string) []string {
	if reason == "" {
		return []string{"reason is required"}
	}

	if msg := checkText(reason, maxReason); msg != "" {
		return []string{"reason " + msg}
	}

	return nil
}

func checkText(s string, limit int) string {
	if !utf8.ValidString(s) {
		return "must be valid UTF-8"
	}

	if utf8.RuneCountInString(s) > limit {
		return fmt.Sprintf("must be at most %d characters", limit)
	}

	if strings.IndexFunc(s, unicode.IsControl) >= 0 {
		return "must not contain control characters"
	}

	return ""
}

func (s *Service) budgetUnits(m money.Units) (int64, bool) {
	r := new(big.Rat).SetFrac(
		new(big.Int).Mul(big.NewInt(int64(m)), big.NewInt(s.opts.UnitsPerCurrencyUnit)),
		big.NewInt(int64(money.PerUnit)),
	)
	if !r.IsInt() || !r.Num().IsInt64() {
		return 0, false
	}

	return r.Num().Int64(), true
}

func (s *Service) budgetMoney(units int64) money.Units {
	m, err := money.FromRat(big.NewRat(units, s.opts.UnitsPerCurrencyUnit))
	if err != nil {
		return 0
	}

	return m
}

func invalid(problems []string) error {
	if len(problems) == 0 {
		return nil
	}

	return &ValidationError{Problems: problems}
}
