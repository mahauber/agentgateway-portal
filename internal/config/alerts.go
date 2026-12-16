package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/alerts"
	"github.com/mahauber/agentgateway-portal/internal/keys"
)

const alertChannelsFile = "ALERT_CHANNELS_FILE"

type channelEntry struct {
	Name           string `json:"name"`
	Type           string `json:"type"`
	URLFile        string `json:"urlFile"`
	SigningKeyFile string `json:"signingKeyFile"`
}

func (r *reader) alerts() alerts.Options {
	o := alerts.Options{
		Channels:     r.alertChannels(),
		AdminChannel: r.getenv("ALERT_ADMIN_CHANNEL"),
		Rules: alerts.Rules{
			BudgetThresholds:    r.thresholds("ALERT_BUDGET_THRESHOLDS", "80,100"),
			ExpiryWithin:        time.Duration(r.integer("ALERT_EXPIRY_DAYS", 7, 0, 3650)) * day,
			OverlapEndingWithin: time.Duration(r.integer("ALERT_ROTATION_OVERLAP_ENDING_DAYS", 1, 0, 3650)) * day,
			RotationDue:         r.boolean("ALERT_ROTATION_DUE", true),
		},
		RetentionMonths: r.integer("ALERT_RETENTION_MONTHS", 13, 1, 1200),
	}

	if len(o.Rules.BudgetThresholds) > keys.MaxAlertThresholds {
		r.fail("ALERT_BUDGET_THRESHOLDS", fmt.Errorf("must list at most %d thresholds", keys.MaxAlertThresholds))
	}

	if o.AdminChannel != "" && !slices.ContainsFunc(o.Channels, func(c alerts.Channel) bool { return c.Name == o.AdminChannel }) {
		r.fail("ALERT_ADMIN_CHANNEL", errors.New("must name a channel of "+alertChannelsFile))
	}

	return o
}

func (r *reader) alertChannels() []alerts.Channel {
	path := r.getenv(alertChannelsFile)
	if path == "" {
		return nil
	}

	b, err := r.readFile(path)
	if err != nil {
		r.fail(alertChannelsFile, errors.New("cannot read the file it names"))

		return nil
	}

	var entries []channelEntry

	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()

	if err := dec.Decode(&entries); err != nil || dec.More() {
		r.fail(alertChannelsFile, errors.New("must hold a JSON list of channels"))

		return nil
	}

	out := make([]alerts.Channel, 0, len(entries))

	for i, e := range entries {
		problems := r.channelProblems(e)

		if slices.ContainsFunc(out, func(c alerts.Channel) bool { return c.Name == e.Name }) {
			problems = append(problems, fmt.Sprintf("name %q is taken", e.Name))
		}

		for _, p := range problems {
			r.fail(fmt.Sprintf("%s: channel %d", alertChannelsFile, i+1), errors.New(p))
		}

		out = append(out, alerts.Channel{Name: e.Name, Type: alerts.Type(e.Type), URLFile: e.URLFile, SigningKeyFile: e.SigningKeyFile})
	}

	return out
}

func (r *reader) channelProblems(e channelEntry) []string {
	var problems []string

	if !alerts.ValidChannelName(e.Name) {
		problems = append(problems, "name must be 1 to 32 characters of a-z, 0-9 and -, starting and ending with a letter or digit")
	}

	if !slices.Contains(alerts.Types, alerts.Type(e.Type)) {
		problems = append(problems, fmt.Sprintf("type must be one of %v", alerts.Types))
	}

	if u, problem := r.channelFile(e.URLFile, "urlFile"); problem != "" {
		problems = append(problems, problem)
	} else if !absolute(u) {
		problems = append(problems, "the file of urlFile must hold an absolute http or https URL")
	}

	switch {
	case e.Type == string(alerts.Webhook):
		if _, problem := r.channelFile(e.SigningKeyFile, "signingKeyFile"); problem != "" {
			problems = append(problems, problem)
		}
	case e.SigningKeyFile != "":
		problems = append(problems, "signingKeyFile is for the type webhook only")
	}

	return problems
}

func (r *reader) channelFile(path, field string) (string, string) {
	if !filepath.IsAbs(path) {
		return "", field + " must be an absolute path"
	}

	b, err := r.readFile(path)
	if err != nil {
		return "", "cannot read the file of " + field
	}

	v := strings.TrimSpace(string(b))
	if v == "" {
		return "", "the file of " + field + " is empty"
	}

	return v, ""
}
