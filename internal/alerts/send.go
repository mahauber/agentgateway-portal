package alerts

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

// Type is the kind of endpoint a channel posts to.
type Type string

// The channel types: a JSON webhook signed with HMAC-SHA256, a Slack incoming webhook, and a
// Microsoft Teams webhook of the Workflows app.
const (
	Webhook Type = "webhook"
	Slack   Type = "slack"
	Teams   Type = "teams"
)

// Types lists every channel type.
var Types = []Type{Webhook, Slack, Teams}

// SignatureHeader carries the signature of a webhook: "sha256=" and the hex HMAC-SHA256 of the
// body with the channel's signing key.
const SignatureHeader = "X-Portal-Signature-256"

const (
	maxErrorBody = 200
	userAgent    = "agentgateway-portal"
)

var channelName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,30}[a-z0-9])?$`)

// ValidChannelName reports whether name can name a channel: 1 to 32 characters of a-z, 0-9 and
// "-", starting and ending with a letter or digit.
func ValidChannelName(name string) bool {
	return channelName.MatchString(name)
}

// Channel is where alerts go: its name in the values, the API and the key's settings, its type,
// and the files that hold its URL and, for a webhook, its signing key. The files are read at every
// send, so that a changed Secret takes effect without a restart.
type Channel struct {
	Name           string
	Type           Type
	URLFile        string
	SigningKeyFile string
}

// Payload is the JSON body of a webhook.
type Payload struct {
	Rule          Rule       `json:"rule"`
	Gateway       string     `json:"gateway,omitempty"`
	Key           string     `json:"key,omitempty"`
	Model         string     `json:"model,omitempty"`
	RealModel     string     `json:"real_model,omitempty"`
	Channel       string     `json:"channel"`
	Threshold     int        `json:"threshold,omitempty"`
	Generation    int        `json:"generation,omitempty"`
	Month         string     `json:"month"`
	Text          string     `json:"text"`
	URL           string     `json:"url"`
	Spend         string     `json:"spend,omitempty"`
	MonthlyBudget string     `json:"monthly_budget,omitempty"`
	Expires       *time.Time `json:"expires,omitempty"`
	DueAt         *time.Time `json:"due_at,omitempty"`
	IntervalDays  int        `json:"rotation_interval_days,omitempty"`
	LastPriced    *time.Time `json:"last_priced,omitempty"`
	FirstUnpriced *time.Time `json:"first_unpriced,omitempty"`
	UnpricedCalls int64      `json:"unpriced_calls,omitempty"`
	SentAt        time.Time  `json:"sent_at"`
}

func timeOrNil(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}

	u := t.UTC()

	return &u
}

// PayloadOf is the webhook body of a, sent at now, linking to the portal at publicURL.
func PayloadOf(a Alert, publicURL string, now time.Time) Payload {
	p := Payload{
		Rule: a.Rule, Gateway: a.Gateway, Channel: a.Channel, Month: a.Month.Format("2006-01"),
		Text: a.Text(), URL: a.Link(publicURL), Expires: timeOrNil(a.Expires), DueAt: timeOrNil(a.DueAt),
		LastPriced: timeOrNil(a.LastPriced), FirstUnpriced: timeOrNil(a.FirstUnpriced),
		UnpricedCalls: a.UnpricedCalls, SentAt: now.UTC(),
	}

	switch a.Rule {
	case RuleBudget:
		p.Key, p.Threshold, p.Spend, p.MonthlyBudget = a.Subject, a.Threshold, a.Spend.String(), a.Budget.String()
	case RuleExpiry:
		p.Key = a.Subject
	case RuleRotationOverlap:
		p.Key, p.Generation = a.Subject, a.Threshold
	case RuleRotationDue:
		p.Key, p.IntervalDays = a.Subject, a.IntervalDays
	case RulePriceLoss:
		p.Model, p.RealModel = a.Subject, a.RealModel
	case RuleTest:
	}

	return p
}

// Sign returns the value of SignatureHeader for body.
func Sign(key, body []byte) string {
	mac := hmac.New(sha256.New, key)
	mac.Write(body)

	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// Verify reports whether signature is the value of SignatureHeader for body and key.
func Verify(key, body []byte, signature string) bool {
	return hmac.Equal([]byte(signature), []byte(Sign(key, body)))
}

// Sender posts alerts to channels.
type Sender struct {
	client    *http.Client
	publicURL string
	readFile  func(string) ([]byte, error)
	now       func() time.Time
}

// NewSender returns a sender that posts through client, which must not follow redirects, and
// links to the portal at publicURL.
func NewSender(client *http.Client, publicURL string) *Sender {
	return &Sender{client: client, publicURL: publicURL, readFile: os.ReadFile, now: time.Now}
}

// NoRedirects is the CheckRedirect of a client for NewSender: a channel's answer is taken as it
// is, so a signed body never goes anywhere but the configured URL.
func NoRedirects(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

// Send posts a to c. Its error never holds the channel's URL or signing key.
func (s *Sender) Send(ctx context.Context, c Channel, a Alert) error {
	target, err := s.secret(c.URLFile, "url")
	if err != nil {
		return err
	}

	body, err := s.body(c, a)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, string(target), bytes.NewReader(body))
	if err != nil {
		return errors.New("the channel's url is not a valid URL")
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", userAgent)

	if c.Type == Webhook {
		key, err := s.secret(c.SigningKeyFile, "signing key")
		if err != nil {
			return err
		}

		req.Header.Set(SignatureHeader, Sign(key, body))
	}

	resp, err := s.client.Do(req)
	if err != nil {
		if urlErr, ok := errors.AsType[*url.Error](err); ok {
			err = urlErr.Err
		}

		return fmt.Errorf("post: %w", err)
	}

	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))

		return nil
	}

	return fmt.Errorf("the channel answered %d%s", resp.StatusCode, answer(resp.Body))
}

func answer(r io.Reader) string {
	b, _ := io.ReadAll(io.LimitReader(r, maxErrorBody))

	text := strings.Join(strings.Fields(strings.ToValidUTF8(string(b), "")), " ")
	if text == "" {
		return ""
	}

	return ": " + text
}

func (s *Sender) secret(path, what string) ([]byte, error) {
	b, err := s.readFile(path)
	if err != nil {
		return nil, fmt.Errorf("the channel's %s cannot be read", what)
	}

	b = bytes.TrimSpace(b)
	if len(b) == 0 {
		return nil, fmt.Errorf("the channel's %s is empty", what)
	}

	return b, nil
}

func (s *Sender) body(c Channel, a Alert) ([]byte, error) {
	var v any

	switch c.Type {
	case Webhook:
		v = PayloadOf(a, s.publicURL, s.now())
	case Slack:
		v = map[string]string{"text": slackEscape(a.Text()) + " <" + a.Link(s.publicURL) + "|Open in the portal>"}
	case Teams:
		v = teamsCard(a.Text(), a.Link(s.publicURL))
	default:
		return nil, fmt.Errorf("unknown channel type %q", c.Type)
	}

	b, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("encode: %w", err)
	}

	return b, nil
}

var slackEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

func slackEscape(s string) string {
	return slackEscaper.Replace(s)
}

type teamsMessage struct {
	Type        string            `json:"type"`
	Attachments []teamsAttachment `json:"attachments"`
}

type teamsAttachment struct {
	ContentType string       `json:"contentType"`
	Content     adaptiveCard `json:"content"`
}

type adaptiveCard struct {
	Schema  string           `json:"$schema"`
	Type    string           `json:"type"`
	Version string           `json:"version"`
	Body    []cardTextBlock  `json:"body"`
	Actions []cardOpenAction `json:"actions"`
}

type cardTextBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
	Wrap bool   `json:"wrap"`
}

type cardOpenAction struct {
	Type  string `json:"type"`
	Title string `json:"title"`
	URL   string `json:"url"`
}

func teamsCard(text, link string) teamsMessage {
	return teamsMessage{
		Type: "message",
		Attachments: []teamsAttachment{{
			ContentType: "application/vnd.microsoft.card.adaptive",
			Content: adaptiveCard{
				Schema:  "http://adaptivecards.io/schemas/adaptive-card.json",
				Type:    "AdaptiveCard",
				Version: "1.4",
				Body:    []cardTextBlock{{Type: "TextBlock", Text: text, Wrap: true}},
				Actions: []cardOpenAction{{Type: "Action.OpenUrl", Title: "Open in the portal", URL: link}},
			},
		}},
	}
}
