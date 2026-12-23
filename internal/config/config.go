// Package config reads the settings of agentgateway-portal from the environment. Secrets are read
// from files whose paths the environment names.
package config

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/mahauber/agentgateway-portal/internal/alerts"
	"github.com/mahauber/agentgateway-portal/internal/auth"
	"github.com/mahauber/agentgateway-portal/internal/budget"
	"github.com/mahauber/agentgateway-portal/internal/budgets"
	"github.com/mahauber/agentgateway-portal/internal/callsapi"
	"github.com/mahauber/agentgateway-portal/internal/focus"
	"github.com/mahauber/agentgateway-portal/internal/gateway"
	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/intake"
	"github.com/mahauber/agentgateway-portal/internal/journal"
	"github.com/mahauber/agentgateway-portal/internal/keys"
	"github.com/mahauber/agentgateway-portal/internal/money"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

const (
	day         = 24 * time.Hour
	hstsDefault = 365 * day
)

var currencyCode = regexp.MustCompile(`^[A-Z]{3}$`)

// Config is the configuration of agentgateway-portal.
type Config struct {
	HTTPAddr    string
	OTLPAddr    string
	MetricsAddr string
	LogFormat   string

	// DatabaseURL is the Postgres connection string, read from the file DATABASE_URL_FILE names.
	DatabaseURL string
	// MigrationTimeout bounds the database migrations at start, the wait for another instance's
	// migration included.
	MigrationTimeout time.Duration

	// PublicURL is the origin under which browsers reach the portal.
	PublicURL    *url.URL
	CookieSecure bool
	HSTSMaxAge   time.Duration

	OIDC          OIDC
	SessionMaxAge time.Duration

	// Currency is the ISO 4217 code of every gateway's price catalog, the currency of every amount
	// the portal shows, of the budgets and of BillingCurrency.
	Currency string

	// Keys and Gateway are the settings of the default gateway, the first of Gateways.
	Keys                             keys.Options
	DefaultMonthlyBudget             money.Units
	DefaultThrottleRequestsPerMinute int64
	BudgetWarnings                   budget.Thresholds

	Gateway gateway.Options

	// Gateways lists every gateway whose keys the portal manages, the default gateway in the
	// portal's own cluster first, then those of GATEWAYS_FILE in its order.
	Gateways []Gateway

	// Budgets are the budget settings of the gateways whose budgets the portal controls, from
	// BUDGETS_FILE; none without it.
	Budgets []budgets.Settings

	JournalRetention journal.Retention
	JournalIntake    journal.Limits
	IntakeAuth       IntakeAuth
	FOCUS            focus.Options
	Calls            callsapi.Options

	// Alerts are the channels of ALERT_CHANNELS_FILE and the rules; every gateway's keys may choose
	// any channel but the admin channel.
	Alerts alerts.Options

	LeaderElectionID string
}

// Gateway is one gateway whose keys the portal manages: its name in the API, the journal and the
// FOCUS tag agentgateway/gateway, the name shown in the UI, the cluster it runs in and the
// settings of its keys and of its check. An empty Kubeconfig is the portal's own cluster.
type Gateway struct {
	Name        string
	DisplayName string
	Kubeconfig  string
	Keys        keys.Options
	Check       gateway.Options
}

// IntakeAuth is the credential check of the OTLP intake: the folder of the gateways' token hashes
// (OTLP_TOKEN_HASHES_DIR), the collectors with their ServiceAccounts (OTLP_COLLECTORS_FILE) and the
// audience their tokens must carry (OTLP_TOKEN_AUDIENCE). Enforce (OTLP_AUTH_ENABLED) refuses
// requests without a known credential; without it the check only counts them.
type IntakeAuth struct {
	Enforce        bool
	TokenHashesDir string
	Collectors     []intake.Collector
	Audience       string
}

// Checked says whether the intake checks credentials at all, counting or refusing.
func (a IntakeAuth) Checked() bool {
	return a.TokenHashesDir != "" || len(a.Collectors) > 0
}

// OIDC names the identity provider, the portal's client and the claims the portal reads.
type OIDC struct {
	Issuer       string
	ClientID     string
	ClientSecret string
	RedirectURL  string
	Scopes       []string
	// AdminClaim is a dotted path into the token's claims, such as realm_access.roles; its value,
	// a string or a list of strings, must hold AdminValue for an admin.
	AdminClaim string
	AdminValue string
	// Roles are the configured roles beside admin, those with a value.
	Roles     []auth.RoleClaim
	NameClaim string
	// GroupsClaim is a dotted path into the token's claims whose value, a string or a list of
	// strings, names the groups of the person.
	GroupsClaim string
	// PersonClaim is a dotted path into the token's claims whose string value names the person as
	// the gateway's access log does, the same in the gateway's and the portal's tokens.
	PersonClaim string
	// EmailVerifiedClaim is a dotted path into the token's claims that says whether the e-mail
	// address is verified; TrustUnverifiedEmail takes the address also when that claim is missing.
	EmailVerifiedClaim   string
	TrustUnverifiedEmail bool
	// BearerAudience is the audience a bearer token must carry; empty refuses bearer tokens. It
	// must differ from ClientID.
	BearerAudience string
}

// Load reads the configuration through getenv and readFile and checks it. Every problem is
// reported, not only the first.
func Load(getenv func(string) string, readFile func(string) ([]byte, error)) (Config, error) {
	r := &reader{getenv: getenv, readFile: readFile}

	cfg := Config{
		HTTPAddr:         r.addr("LISTEN_ADDR", ":8080"),
		OTLPAddr:         r.addr("OTLP_LISTEN_ADDR", ":4318"),
		MetricsAddr:      r.addr("METRICS_LISTEN_ADDR", ":9090"),
		LogFormat:        r.oneOf("LOG_FORMAT", "json", "json", "text"),
		DatabaseURL:      r.secret("DATABASE_URL_FILE"),
		MigrationTimeout: r.duration("DATABASE_MIGRATION_TIMEOUT", time.Hour),
		SessionMaxAge:    r.duration("SESSION_MAX_AGE", 10*time.Hour),
		LeaderElectionID: r.text("LEADER_ELECTION_ID", "agentgateway-portal"),
		JournalRetention: journal.Retention{
			EventMonths: r.integer("JOURNAL_EVENT_RETENTION_MONTHS", 1, 1, 1200),
			DailyMonths: r.integer("JOURNAL_DAILY_RETENTION_MONTHS", 13, 1, 1200),
		},
		JournalIntake: journal.Limits{
			MaxBodyBytes:  r.integer("OTLP_MAX_BODY_MIB", 4, 1, 64) << 20,
			MaxRecords:    r.integer("OTLP_MAX_RECORDS", 2048, 1, 100_000),
			MaxConcurrent: r.integer("OTLP_MAX_CONCURRENT_REQUESTS", 4, 1, 64),
		},
		Currency: r.currency(),
		FOCUS: focus.Options{
			BillingAccountID:   r.text("FOCUS_BILLING_ACCOUNT_ID", "agentgateway"),
			BillingAccountName: r.text("FOCUS_BILLING_ACCOUNT_NAME", "agentgateway"),
			ProviderName:       r.text("FOCUS_PROVIDER_NAME", "agentgateway"),
			MaxRangeDays:       r.integer("FOCUS_MAX_RANGE_DAYS", 92, 1, 3660),
			MaxConcurrent:      r.integer("FOCUS_MAX_CONCURRENT_EXPORTS", 2, 1, 16),
		},
	}

	cfg.FOCUS.Currency = cfg.Currency
	cfg.PublicURL = r.origin("PORTAL_URL")
	https := cfg.PublicURL != nil && cfg.PublicURL.Scheme == "https"
	cfg.CookieSecure = r.boolean("SESSION_COOKIE_SECURE", https)

	hsts := time.Duration(0)
	if https {
		hsts = hstsDefault
	}

	cfg.HSTSMaxAge = r.duration("HSTS_MAX_AGE", hsts)
	cfg.OIDC = r.oidc(cfg.PublicURL)
	cfg.Keys, cfg.DefaultMonthlyBudget = r.keys()
	cfg.Alerts = r.alerts()
	cfg.Alerts.Currency = cfg.Currency
	cfg.Keys.AlertChannels = cfg.Alerts.KeyChannels()
	cfg.DefaultThrottleRequestsPerMinute = int64(r.integer("KEYS_DEFAULT_THROTTLE_REQUESTS_PER_MINUTE", 2, 1, keys.MaxThrottleRequestsPerMinute))
	cfg.BudgetWarnings = r.thresholds("KEYS_BUDGET_WARNINGS", "80,100")
	cfg.Gateway = r.gateway(cfg.Keys)
	displayName := r.text("GATEWAY_DISPLAY_NAME", usage.DefaultGateway)

	for _, s := range []struct{ name, value string }{
		{"GATEWAY_DISPLAY_NAME", displayName},
		{"FOCUS_BILLING_ACCOUNT_ID", cfg.FOCUS.BillingAccountID},
		{"FOCUS_BILLING_ACCOUNT_NAME", cfg.FOCUS.BillingAccountName},
		{"FOCUS_PROVIDER_NAME", cfg.FOCUS.ProviderName},
	} {
		if !focus.ValidText(s.value) {
			r.fail(s.name, errText)
		}
	}

	cfg.Gateways = append([]Gateway{{
		Name:        usage.DefaultGateway,
		DisplayName: displayName,
		Keys:        cfg.Keys,
		Check:       cfg.Gateway,
	}}, r.gateways(cfg.Keys, cfg.Gateway)...)
	cfg.IntakeAuth = r.intakeAuth(cfg.Gateways)
	cfg.Budgets = r.budgets(cfg.Gateways, cfg.Alerts.Channels, cfg.OIDC.PersonClaim)
	cfg.FOCUS.GatewayDisplayNames = make(map[string]string, len(cfg.Gateways))

	for _, g := range cfg.Gateways {
		cfg.FOCUS.GatewayDisplayNames[g.Name] = g.DisplayName
	}

	cfg.Calls = callsapi.Options{TraceURL: r.getenv("TRACE_URL_TEMPLATE"), Retention: cfg.JournalRetention}

	if cfg.Calls.TraceURL != "" {
		if err := callsapi.CheckTraceURL(cfg.Calls.TraceURL); err != nil {
			r.fail("TRACE_URL_TEMPLATE", err)
		}
	}

	if cfg.MigrationTimeout < time.Minute {
		r.fail("DATABASE_MIGRATION_TIMEOUT", errors.New("must be at least 1m"))
	}

	if cfg.SessionMaxAge < time.Minute {
		r.fail("SESSION_MAX_AGE", errors.New("must be at least 1m"))
	}

	if cfg.HSTSMaxAge < 0 {
		r.fail("HSTS_MAX_AGE", errors.New("must not be negative"))
	}

	if err := errors.Join(r.errs...); err != nil {
		return Config{}, fmt.Errorf("config: %w", err)
	}

	return cfg, nil
}

func (r *reader) oidc(public *url.URL) OIDC {
	o := OIDC{
		Issuer:         r.absoluteURL("OIDC_ISSUER", ""),
		ClientID:       r.required("OIDC_CLIENT_ID"),
		ClientSecret:   r.secret("OIDC_CLIENT_SECRET_FILE"),
		Scopes:         strings.Fields(r.text("OIDC_SCOPES", "openid profile email")),
		AdminClaim:     r.required("OIDC_ADMIN_CLAIM"),
		AdminValue:     r.required("OIDC_ADMIN_VALUE"),
		NameClaim:      r.text("OIDC_NAME_CLAIM", "preferred_username"),
		GroupsClaim:    r.text("OIDC_GROUPS_CLAIM", "groups"),
		PersonClaim:    r.text("OIDC_PERSON_CLAIM", "sub"),
		BearerAudience: r.getenv("OIDC_BEARER_AUDIENCE"),

		EmailVerifiedClaim:   r.text("OIDC_EMAIL_VERIFIED_CLAIM", "email_verified"),
		TrustUnverifiedEmail: r.boolean("OIDC_TRUST_UNVERIFIED_EMAIL", false),
	}

	redirect := ""
	if public != nil {
		redirect = public.String() + "/auth/callback"
	}

	o.RedirectURL = r.absoluteURL("OIDC_REDIRECT_URL", redirect)

	if !slices.Contains(o.Scopes, "openid") {
		r.fail("OIDC_SCOPES", errors.New("must contain openid"))
	}

	if o.AdminClaim != "" && slices.Contains(strings.Split(o.AdminClaim, "."), "") {
		r.fail("OIDC_ADMIN_CLAIM", errors.New("must be a dotted path such as realm_access.roles"))
	}

	o.Roles = r.roles(o.AdminClaim)

	if slices.Contains(strings.Split(o.GroupsClaim, "."), "") {
		r.fail("OIDC_GROUPS_CLAIM", errors.New("must be a dotted path such as groups"))
	}

	if slices.Contains(strings.Split(o.PersonClaim, "."), "") {
		r.fail("OIDC_PERSON_CLAIM", errors.New("must be a dotted path such as oid"))
	}

	if slices.Contains(strings.Split(o.EmailVerifiedClaim, "."), "") {
		r.fail("OIDC_EMAIL_VERIFIED_CLAIM", errors.New("must be a dotted path such as email_verified"))
	}

	if o.BearerAudience != "" && o.BearerAudience == o.ClientID {
		r.fail("OIDC_BEARER_AUDIENCE", errors.New("must differ from OIDC_CLIENT_ID: the portal's own ID tokens would pass as bearer tokens"))
	}

	return o
}

func (r *reader) roles(adminClaim string) []auth.RoleClaim {
	var out []auth.RoleClaim

	for _, s := range []struct {
		role         identity.Role
		claim, value string
	}{
		{identity.Reader, "OIDC_READER_CLAIM", "OIDC_READER_VALUE"},
		{identity.CostReader, "OIDC_COST_READER_CLAIM", "OIDC_COST_READER_VALUE"},
	} {
		claim, value := r.getenv(s.claim), r.getenv(s.value)

		if claim != "" && slices.Contains(strings.Split(claim, "."), "") {
			r.fail(s.claim, errors.New("must be a dotted path such as realm_access.roles"))
		}

		switch {
		case value != strings.TrimSpace(value):
			r.fail(s.value, errors.New("must not start or end with white space"))
		case value != "":
			out = append(out, auth.RoleClaim{Role: s.role, Claim: cmp.Or(claim, adminClaim), Value: value})
		case claim != "":
			r.fail(s.value, fmt.Errorf("must be set with %s", s.claim))
		}
	}

	return out
}

func (r *reader) keys() (keys.Options, money.Units) {
	selKey, selValue := r.selector("KEYS_SELECTOR", keys.DefaultSelectorKey+"="+keys.DefaultSelectorValue)

	o := keys.Options{
		Namespace:            r.required("KEYS_NAMESPACE"),
		SelectorKey:          selKey,
		SelectorValue:        selValue,
		MaxLifetime:          r.duration("KEYS_MAX_LIFETIME", 8760*time.Hour),
		MaxMonthlyBudget:     r.amount("KEYS_MAX_MONTHLY_BUDGET", ""),
		RotationOverlaps:     r.days("KEYS_ROTATION_OVERLAP_DAYS", "0,1,7,14"),
		RemoveAfter:          r.duration("KEYS_REMOVE_AFTER", 720*time.Hour),
		AuditRetentionMonths: r.integer("AUDIT_RETENTION_MONTHS", 13, 1, 1200),
		UnitsPerCurrencyUnit: int64(r.integer("BUDGET_UNITS_PER_CURRENCY_UNIT", int(money.PerUnit), 1, 1_000_000_000)),
		BudgetModes:          r.modes("KEYS_BUDGET_MODES", "hard"),
		MetadataNames:        r.metadataNames("KEYS_METADATA_NAMES"),
	}

	if o.MaxLifetime < day {
		r.fail("KEYS_MAX_LIFETIME", errors.New("must be at least 24h"))
	}

	o.RotationIntervals = r.intervals("KEYS_ROTATION_INTERVAL_DAYS", o.MaxLifetime)

	if o.RemoveAfter < 0 {
		r.fail("KEYS_REMOVE_AFTER", errors.New("must not be negative"))
	}

	def := r.amount("KEYS_DEFAULT_MONTHLY_BUDGET", "500")

	switch {
	case def <= 0:
		r.fail("KEYS_DEFAULT_MONTHLY_BUDGET", errors.New("must be positive"))
	case o.MaxMonthlyBudget > 0 && def > o.MaxMonthlyBudget:
		r.fail("KEYS_DEFAULT_MONTHLY_BUDGET", errors.New("must not exceed KEYS_MAX_MONTHLY_BUDGET"))
	}

	return o, def
}

func (r *reader) gateway(k keys.Options) gateway.Options {
	o := gateway.Options{
		PolicyNamespace:  r.text("GATEWAY_POLICY_NAMESPACE", k.Namespace),
		PolicyName:       r.required("GATEWAY_POLICY_NAME"),
		GatewayNamespace: r.required("GATEWAY_NAMESPACE"),
		GatewayName:      r.required("GATEWAY_NAME"),
		ListenerName:     r.getenv("GATEWAY_LISTENER"),
		ModelNamespace:   r.getenv("GATEWAY_MODEL_NAMESPACE"),
		SelectorKey:      k.SelectorKey,
		SelectorValue:    k.SelectorValue,
		BudgetModes:      k.BudgetModes,
	}

	if o.PolicyNamespace != k.Namespace {
		r.fail("GATEWAY_POLICY_NAMESPACE", errors.New("must be KEYS_NAMESPACE: the policy reads keys from its own namespace only"))
	}

	if r.getenv("GATEWAY_BASE_URL") != "" {
		o.BaseURL = r.absoluteURL("GATEWAY_BASE_URL", "")
	}

	return o
}

type gatewayEntry struct {
	Name             string `json:"name"`
	DisplayName      string `json:"displayName"`
	Kubeconfig       string `json:"kubeconfig"`
	KeysNamespace    string `json:"keysNamespace"`
	PolicyName       string `json:"policyName"`
	GatewayNamespace string `json:"gatewayNamespace"`
	GatewayName      string `json:"gatewayName"`
	Listener         string `json:"listener"`
	ModelNamespace   string `json:"modelNamespace"`
	BaseURL          string `json:"baseURL"`
}

const gatewaysFile = "GATEWAYS_FILE"

var errText = fmt.Errorf("must be UTF-8 text of at most %d bytes without NUL", focus.MaxTextBytes)

func (r *reader) gateways(k keys.Options, g gateway.Options) []Gateway {
	path := r.getenv(gatewaysFile)
	if path == "" {
		return nil
	}

	b, err := r.readFile(path)
	if err != nil {
		r.fail(gatewaysFile, errors.New("cannot read the file it names"))

		return nil
	}

	var entries []gatewayEntry

	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()

	if err := dec.Decode(&entries); err != nil || dec.More() {
		r.fail(gatewaysFile, errors.New("must hold a JSON list of gateways"))

		return nil
	}

	seen := map[string]bool{usage.DefaultGateway: true}
	out := make([]Gateway, 0, len(entries))

	for i, e := range entries {
		gw, problems := gatewayOf(e, k, g)

		switch {
		case !usage.ValidGateway(e.Name):
			problems = append(problems, "name must be 1 to 32 characters of a-z, 0-9 and -, starting and ending with a letter or digit")
		case seen[e.Name]:
			problems = append(problems, fmt.Sprintf("name %q is taken", e.Name))
		}

		seen[e.Name] = true

		for _, p := range problems {
			r.fail(fmt.Sprintf("%s: gateway %d", gatewaysFile, i+1), errors.New(p))
		}

		out = append(out, gw)
	}

	return out
}

func gatewayOf(e gatewayEntry, k keys.Options, g gateway.Options) (Gateway, []string) {
	var problems []string

	k.Namespace = e.KeysNamespace
	check := gateway.Options{
		PolicyNamespace:  e.KeysNamespace,
		PolicyName:       cmp.Or(e.PolicyName, g.PolicyName),
		GatewayNamespace: e.GatewayNamespace,
		GatewayName:      e.GatewayName,
		ListenerName:     e.Listener,
		ModelNamespace:   e.ModelNamespace,
		SelectorKey:      g.SelectorKey,
		SelectorValue:    g.SelectorValue,
		BaseURL:          e.BaseURL,
	}

	for field, v := range map[string]string{"keysNamespace": e.KeysNamespace, "gatewayNamespace": e.GatewayNamespace, "gatewayName": e.GatewayName} {
		if v == "" {
			problems = append(problems, field+" must be set")
		}
	}

	if e.Kubeconfig != "" && !filepath.IsAbs(e.Kubeconfig) {
		problems = append(problems, "kubeconfig must be an absolute path")
	}

	if e.BaseURL != "" && !absolute(e.BaseURL) {
		problems = append(problems, "baseURL must be an absolute http or https URL")
	}

	if e.DisplayName != "" && !focus.ValidText(e.DisplayName) {
		problems = append(problems, "displayName "+errText.Error())
	}

	slices.Sort(problems)

	return Gateway{
		Name:        e.Name,
		DisplayName: cmp.Or(e.DisplayName, e.Name),
		Kubeconfig:  e.Kubeconfig,
		Keys:        k,
		Check:       check,
	}, problems
}

const collectorsFile = "OTLP_COLLECTORS_FILE"

func (r *reader) intakeAuth(gateways []Gateway) IntakeAuth {
	a := IntakeAuth{
		Enforce:        r.boolean("OTLP_AUTH_ENABLED", false),
		TokenHashesDir: r.getenv("OTLP_TOKEN_HASHES_DIR"),
		Collectors:     r.collectors(gateways),
		Audience:       r.text("OTLP_TOKEN_AUDIENCE", "agentgateway-portal"),
	}

	if a.TokenHashesDir != "" && !filepath.IsAbs(a.TokenHashesDir) {
		r.fail("OTLP_TOKEN_HASHES_DIR", errors.New("must be an absolute path"))
	}

	if apiServerAudience(a.Audience) {
		r.fail("OTLP_TOKEN_AUDIENCE", errors.New("must not be an audience of the Kubernetes API server; choose one of this installation's own"))
	}

	if a.Enforce && !a.Checked() {
		r.fail("OTLP_AUTH_ENABLED", errors.New("needs OTLP_TOKEN_HASHES_DIR or OTLP_COLLECTORS_FILE: no sender could prove itself"))
	}

	return a
}

func apiServerAudience(a string) bool {
	host := strings.ToLower(strings.TrimSuffix(a, "/"))
	if u, err := url.Parse(host); err == nil && u.Host != "" {
		host = u.Hostname()
	}

	return host == "kubernetes" || host == "kubernetes.default" || strings.HasPrefix(host, "kubernetes.default.svc")
}

func (r *reader) collectors(gateways []Gateway) []intake.Collector {
	path := r.getenv(collectorsFile)
	if path == "" {
		return nil
	}

	b, err := r.readFile(path)
	if err != nil {
		r.fail(collectorsFile, errors.New("cannot read the file it names"))

		return nil
	}

	var list []intake.Collector

	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()

	if err := dec.Decode(&list); err != nil || dec.More() {
		r.fail(collectorsFile, errors.New("must hold a JSON list of collectors"))

		return nil
	}

	names := map[string]bool{}
	remote := map[string]bool{"": true}

	for _, g := range gateways {
		names[g.Name] = true
		remote[g.Name] = g.Kubeconfig != ""
	}

	seen := map[string]bool{}

	for i, c := range list {
		for _, p := range collectorProblems(c, names, remote, seen[c.Name]) {
			r.fail(fmt.Sprintf("%s: collector %d", collectorsFile, i+1), errors.New(p))
		}

		seen[c.Name] = true
	}

	return list
}

func collectorProblems(c intake.Collector, gateways, clusters map[string]bool, taken bool) []string {
	var problems []string

	switch {
	case !usage.ValidGateway(c.Name):
		problems = append(problems, "name must be 1 to 32 characters of a-z, 0-9 and -, starting and ending with a letter or digit")
	case taken:
		problems = append(problems, fmt.Sprintf("name %q is taken", c.Name))
	}

	if !clusters[c.Cluster] {
		problems = append(problems, fmt.Sprintf("cluster %q must be empty or a gateway with a kubeconfig", c.Cluster))
	}

	if len(validation.IsDNS1123Label(c.Namespace)) > 0 {
		problems = append(problems, "namespace must be a namespace name")
	}

	if len(validation.IsDNS1123Subdomain(c.ServiceAccount)) > 0 {
		problems = append(problems, "serviceAccount must be a ServiceAccount name")
	}

	if len(c.Gateways) == 0 {
		problems = append(problems, "gateways must name at least one gateway")
	}

	for _, g := range c.Gateways {
		if !gateways[g] {
			problems = append(problems, fmt.Sprintf("gateway %q is not configured", g))
		}
	}

	return problems
}

type reader struct {
	getenv   func(string) string
	readFile func(string) ([]byte, error)
	errs     []error
}

func (r *reader) fail(name string, err error) {
	r.errs = append(r.errs, fmt.Errorf("%s: %w", name, err))
}

func (r *reader) text(name, fallback string) string {
	if v := r.getenv(name); v != "" {
		return v
	}

	return fallback
}

func (r *reader) required(name string) string {
	v := r.getenv(name)
	if v == "" {
		r.fail(name, errors.New("must be set"))
	}

	return v
}

func (r *reader) oneOf(name, fallback string, allowed ...string) string {
	v := r.text(name, fallback)
	if !slices.Contains(allowed, v) {
		r.fail(name, fmt.Errorf("must be one of %s", strings.Join(allowed, ", ")))
	}

	return v
}

func (r *reader) secret(name string) string {
	path := r.required(name)
	if path == "" {
		return ""
	}

	b, err := r.readFile(path)
	if err != nil {
		r.fail(name, errors.New("cannot read the file it names"))

		return ""
	}

	v := strings.TrimSpace(string(b))
	if v == "" {
		r.fail(name, errors.New("the file it names is empty"))
	}

	return v
}

func (r *reader) addr(name, fallback string) string {
	v := r.text(name, fallback)

	_, port, err := net.SplitHostPort(v)
	if err != nil {
		r.fail(name, errors.New("must be host:port"))

		return v
	}

	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		r.fail(name, errors.New("port must be a number from 1 to 65535"))
	}

	return v
}

func (r *reader) integer(name string, fallback, lo, hi int) int {
	v := r.getenv(name)
	if v == "" {
		return fallback
	}

	n, err := strconv.Atoi(v)
	if err != nil || n < lo || n > hi {
		r.fail(name, fmt.Errorf("must be a whole number from %d to %d", lo, hi))

		return fallback
	}

	return n
}

func (r *reader) boolean(name string, fallback bool) bool {
	v := r.getenv(name)
	if v == "" {
		return fallback
	}

	b, err := strconv.ParseBool(v)
	if err != nil {
		r.fail(name, errors.New("must be true or false"))

		return fallback
	}

	return b
}

func (r *reader) duration(name string, fallback time.Duration) time.Duration {
	v := r.getenv(name)
	if v == "" {
		return fallback
	}

	d, err := time.ParseDuration(v)
	if err != nil {
		r.fail(name, errors.New("must be a duration such as 90m or 720h"))

		return fallback
	}

	return d
}

func (r *reader) currency() string {
	for _, renamed := range [][2]string{
		{"FOCUS_BILLING_CURRENCY", "CURRENCY"},
		{"BUDGET_UNITS_PER_EURO", "BUDGET_UNITS_PER_CURRENCY_UNIT"},
	} {
		if r.getenv(renamed[0]) != "" {
			r.fail(renamed[0], fmt.Errorf("was renamed to %s; set that instead", renamed[1]))
		}
	}

	c := r.text("CURRENCY", "USD")
	if !currencyCode.MatchString(c) {
		r.fail("CURRENCY", errors.New("must be an ISO 4217 code of three capital letters such as USD or EUR"))
	}

	return c
}

func (r *reader) amount(name, fallback string) money.Units {
	v := r.text(name, fallback)
	if v == "" {
		return 0
	}

	m, err := money.Parse(v)
	if err != nil {
		r.fail(name, errors.New("must be a decimal amount such as 500 or 12.50"))
	}

	return m
}

func (r *reader) days(name, fallback string) []time.Duration {
	var out []time.Duration

	for f := range strings.SplitSeq(r.text(name, fallback), ",") {
		n, err := strconv.Atoi(strings.TrimSpace(f))
		if err != nil || n < 0 || n > 3650 {
			r.fail(name, errors.New("must list whole days from 0 to 3650, separated by commas"))

			return nil
		}

		if d := time.Duration(n) * day; !slices.Contains(out, d) {
			out = append(out, d)
		}
	}

	return out
}

func (r *reader) intervals(name string, maxLifetime time.Duration) []time.Duration {
	if r.getenv(name) == "" {
		return keys.DefaultRotationIntervals(maxLifetime)
	}

	out := r.days(name, "")

	switch {
	case slices.Contains(out, 0):
		r.fail(name, errors.New("must list whole days from 1 to 3650"))
	case slices.ContainsFunc(out, func(d time.Duration) bool { return d > maxLifetime }):
		r.fail(name, errors.New("must not exceed KEYS_MAX_LIFETIME: a key would expire before its rotation falls due"))
	}

	return out
}

func (r *reader) list(name, fallback string) []string {
	var out []string

	for f := range strings.SplitSeq(r.text(name, fallback), ",") {
		out = append(out, strings.TrimSpace(f))
	}

	return out
}

func (r *reader) metadataNames(name string) []string {
	if r.getenv(name) == "" {
		return nil
	}

	names := r.list(name, "")
	if err := keys.CheckMetadataNames(names); err != nil {
		r.fail(name, err)
	}

	return names
}

func (r *reader) modes(name, fallback string) []budget.Mode {
	m, err := budget.ParseModes(r.list(name, fallback))
	if err != nil {
		r.fail(name, err)
	}

	return m
}

func (r *reader) thresholds(name, fallback string) budget.Thresholds {
	var values []int

	for _, f := range r.list(name, fallback) {
		n, err := strconv.Atoi(f)
		if err != nil {
			r.fail(name, errors.New("must list whole percentages, separated by commas"))

			return nil
		}

		values = append(values, n)
	}

	t, err := budget.ParseThresholds(values)
	if err != nil {
		r.fail(name, err)
	}

	return t
}

func (r *reader) selector(name, fallback string) (string, string) {
	k, v, ok := strings.Cut(r.text(name, fallback), "=")
	if !ok || k == "" || v == "" {
		r.fail(name, errors.New("must be label=value"))
	}

	return k, v
}

func (r *reader) absoluteURL(name, fallback string) string {
	v := r.text(name, fallback)
	if v == "" {
		r.fail(name, errors.New("must be set"))

		return ""
	}

	if !absolute(v) {
		r.fail(name, errors.New("must be an absolute http or https URL"))
	}

	return v
}

func absolute(v string) bool {
	u, err := url.Parse(v)

	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" && u.User == nil
}

func (r *reader) origin(name string) *url.URL {
	v := r.required(name)
	if v == "" {
		return nil
	}

	u, err := url.Parse(strings.TrimSuffix(v, "/"))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Path != "" ||
		u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		r.fail(name, errors.New("must be an http or https origin such as https://portal.example.org"))

		return nil
	}

	return u
}
