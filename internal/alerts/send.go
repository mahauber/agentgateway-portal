package alerts

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Type is the kind of endpoint a channel posts to.
type Type string

// The channel types: a JSON webhook signed with HMAC-SHA256, a Slack incoming webhook, a
// Microsoft Teams webhook of the Workflows app, and e-mail through SMTP.
const (
	Webhook Type = "webhook"
	Slack   Type = "slack"
	Teams   Type = "teams"
	Email   Type = "email"
)

// Types lists every channel type.
var Types = []Type{Webhook, Slack, Teams, Email}

// The TLS modes of an email channel.
const (
	TLSStartTLS = "starttls"
	TLSImplicit = "implicit"
)

// SignatureHeader carries the signature of a webhook: "sha256=" and the hex HMAC-SHA256 of the
// body with the channel's signing key.
const SignatureHeader = "X-Portal-Signature-256"

const (
	maxErrorBody = 200
	userAgent    = "agentgateway-portal"
	smtpTimeout  = 15 * time.Second
)

var channelName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,30}[a-z0-9])?$`)

// ValidChannelName reports whether name can name a channel: 1 to 32 characters of a-z, 0-9 and
// "-", starting and ending with a letter or digit.
func ValidChannelName(name string) bool {
	return channelName.MatchString(name)
}

// Channel is where alerts go: its name in the values, the API and the key's settings, its type,
// the files that hold its URL and, for a webhook, its signing key, or for email its SMTP server,
// addresses, TLS mode and optional credential files. The files are read at every send, so that a
// changed Secret takes effect without a restart.
type Channel struct {
	Name           string
	Type           Type
	URLFile        string
	SigningKeyFile string
	Host           string
	Port           int
	From           string
	To             []string
	TLS            string
	UsernameFile   string
	PasswordFile   string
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
	Currency      string     `json:"currency,omitempty"`
	MonthlyBudget string     `json:"monthly_budget,omitempty"`
	Expires       *time.Time `json:"expires,omitempty"`
	DueAt         *time.Time `json:"due_at,omitempty"`
	IntervalDays  int        `json:"rotation_interval_days,omitempty"`
	LastPriced    *time.Time `json:"last_priced,omitempty"`
	FirstUnpriced *time.Time `json:"first_unpriced,omitempty"`
	UnpricedCalls int64      `json:"unpriced_calls,omitempty"`
	Budget        string     `json:"budget,omitempty"`
	Value         string     `json:"value,omitempty"`
	Amount        string     `json:"amount,omitempty"`
	Used          string     `json:"used,omitempty"`
	RequestID     int64      `json:"request_id,omitempty"`
	Requester     string     `json:"requester,omitempty"`
	Reason        string     `json:"reason,omitempty"`
	Values        []string   `json:"values,omitempty"`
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
		p.Key, p.Threshold, p.Spend, p.Currency, p.MonthlyBudget = a.Subject, a.Threshold, a.Spend.String(), a.Currency, a.Budget.String()
	case RuleExpiry:
		p.Key = a.Subject
	case RuleRotationOverlap:
		p.Key, p.Generation = a.Subject, a.Threshold
	case RuleRotationDue:
		p.Key, p.IntervalDays = a.Subject, a.IntervalDays
	case RulePriceLoss:
		p.Model, p.RealModel = a.Subject, a.RealModel
	case RuleOrganisationBudget, RuleCostCenterBudget, RuleModelBudget:
		p.Threshold, p.Budget, p.Amount, p.Used, p.Currency = a.Threshold, a.Dimension, a.Amount.String(), a.Used.String(), a.Currency
		if a.Rule != RuleOrganisationBudget {
			p.Value = a.Value
		}
	case RuleBudgetRequest:
		if r := a.Request; r != nil {
			p.RequestID, p.Requester, p.Amount, p.Currency, p.Reason = r.ID, r.Requester.Name, r.Amount.String(), a.Currency, r.Reason
			p.Key, p.Budget, p.Values = r.Target.Key, r.Target.Dimension, r.Target.Values
		}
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
	timeout   time.Duration
	tlsConfig func(host string) *tls.Config
}

// NewSender returns a sender that posts through client, which must not follow redirects, and
// links to the portal at publicURL.
func NewSender(client *http.Client, publicURL string) *Sender {
	return &Sender{client: client, publicURL: publicURL, readFile: os.ReadFile, now: time.Now, timeout: smtpTimeout}
}

// NoRedirects is the CheckRedirect of a client for NewSender: a channel's answer is taken as it
// is, so a signed body never goes anywhere but the configured URL.
func NoRedirects(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

// Send posts a to c. Its error never holds the channel's URL, signing key or credentials.
func (s *Sender) Send(ctx context.Context, c Channel, a Alert) error {
	if c.Type == Email {
		return s.sendEmail(ctx, c, a)
	}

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
	case Email:
		return nil, fmt.Errorf("channel type %q does not send JSON", c.Type)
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
	Body    []cardRichText   `json:"body"`
	Actions []cardOpenAction `json:"actions"`
}

type cardRichText struct {
	Type    string        `json:"type"`
	Inlines []cardTextRun `json:"inlines"`
}

type cardTextRun struct {
	Type string `json:"type"`
	Text string `json:"text"`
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
				Body:    []cardRichText{{Type: "RichTextBlock", Inlines: []cardTextRun{{Type: "TextRun", Text: text}}}},
				Actions: []cardOpenAction{{Type: "Action.OpenUrl", Title: "Open in the portal", URL: link}},
			},
		}},
	}
}

// ValidEmailAddress reports whether v can name an e-mail address of a header or an envelope.
func ValidEmailAddress(v string) bool {
	return validEmailAddress(v)
}

func validEmailAddress(v string) bool {
	if strings.ContainsAny(v, "\r\n") {
		return false
	}

	addr, err := mail.ParseAddress(v)

	return err == nil && addr.Address != "" && strings.Contains(addr.Address, "@")
}

func headerValue(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r < 0x20 || r == 0x7f {
			return ' '
		}

		return r
	}, s)

	return strings.TrimSpace(s)
}

func crlf(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")

	return strings.ReplaceAll(s, "\n", "\r\n")
}

func (s *Sender) emailTLS(host string) *tls.Config {
	if s.tlsConfig != nil {
		return s.tlsConfig(host)
	}

	return &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
}

func (s *Sender) sendEmail(ctx context.Context, c Channel, a Alert) error {
	addr, err := emailServer(c.Host, c.Port)
	if err != nil {
		return err
	}

	from, to, recipients, err := emailAddresses(c)
	if err != nil {
		return err
	}

	mode, err := emailMode(c.TLS)
	if err != nil {
		return err
	}

	username, password, err := s.emailCredentials(c)
	if err != nil {
		return err
	}

	timeout := s.timeout
	if timeout <= 0 {
		timeout = smtpTimeout
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	client, cleanup, err := s.emailClient(ctx, addr, c.Host, mode, timeout)
	if err != nil {
		return err
	}
	defer cleanup()

	if err := emailHello(client, mode, s.emailTLS(c.Host)); err != nil {
		return err
	}

	if err := emailAuth(client, c.Host, username, password); err != nil {
		return err
	}

	message := emailMessage(c, a, from, recipients, s.now(), s.publicURL)
	if err := emailSubmit(client, from, to, message); err != nil {
		return err
	}

	if err := client.Quit(); err != nil {
		return fmt.Errorf("quit: %w", err)
	}

	return nil
}

func emailServer(host string, port int) (string, error) {
	if strings.TrimSpace(host) == "" || strings.ContainsAny(host, " \t\r\n") {
		return "", errors.New("the channel's SMTP host is not valid")
	}

	if port < 1 || port > 65535 {
		return "", errors.New("the channel's SMTP port is not valid")
	}

	return net.JoinHostPort(host, strconv.Itoa(port)), nil
}

func emailAddresses(c Channel) (string, []string, []string, error) {
	if !validEmailAddress(c.From) {
		return "", nil, nil, errors.New("the channel's from address is not valid")
	}

	from, err := mail.ParseAddress(c.From)
	if err != nil {
		return "", nil, nil, errors.New("the channel's from address is not valid")
	}

	if len(c.To) == 0 {
		return "", nil, nil, errors.New("the channel has no recipient")
	}

	to := make([]string, 0, len(c.To))
	recipients := make([]string, 0, len(c.To))

	for _, raw := range c.To {
		if !validEmailAddress(raw) {
			return "", nil, nil, errors.New("the channel's recipient address is not valid")
		}

		addr, err := mail.ParseAddress(raw)
		if err != nil {
			return "", nil, nil, errors.New("the channel's recipient address is not valid")
		}

		to = append(to, addr.Address)
		recipients = append(recipients, headerValue(raw))
	}

	return from.Address, to, recipients, nil
}

func emailMode(mode string) (string, error) {
	if mode == "" {
		return TLSStartTLS, nil
	}

	if mode != TLSStartTLS && mode != TLSImplicit {
		return "", fmt.Errorf("unknown TLS mode %q", mode)
	}

	return mode, nil
}

func (s *Sender) emailCredentials(c Channel) ([]byte, []byte, error) {
	switch {
	case c.UsernameFile == "" && c.PasswordFile == "":
		return nil, nil, nil
	case c.UsernameFile == "" || c.PasswordFile == "":
		return nil, nil, errors.New("the channel's username and password must be set together")
	}

	username, err := s.secret(c.UsernameFile, "username")
	if err != nil {
		return nil, nil, err
	}

	password, err := s.secret(c.PasswordFile, "password")
	if err != nil {
		return nil, nil, err
	}

	return username, password, nil
}

func emailMessage(c Channel, a Alert, from string, recipients []string, now time.Time, publicURL string) string {
	subject := mime.QEncoding.Encode("utf-8", headerValue("Portal for agentgateway: "+a.Text()))
	_, domain, _ := strings.Cut(from, "@")

	return strings.Join([]string{
		"From: " + headerValue(c.From),
		"To: " + strings.Join(recipients, ", "),
		"Subject: " + subject,
		"Date: " + now.UTC().Format(time.RFC1123Z),
		"Message-ID: <" + rand.Text() + "@" + domain + ">",
		"MIME-Version: 1.0",
		"Content-Type: text/plain; charset=utf-8",
		"Content-Transfer-Encoding: 8bit",
	}, "\r\n") + "\r\n\r\n" +
		crlf(a.Text()+"\n\nOpen in the portal: "+a.Link(publicURL)+"\n")
}

func (s *Sender) emailClient(ctx context.Context, addr, host, mode string, timeout time.Duration) (*smtp.Client, func(), error) {
	conn, err := (&net.Dialer{Timeout: timeout}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, nil, fmt.Errorf("connect: %w", err)
	}

	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(timeout)
	}

	if err := conn.SetDeadline(deadline); err != nil {
		_ = conn.Close()

		return nil, nil, fmt.Errorf("connect: %w", err)
	}

	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	tlsConfig := s.emailTLS(host)

	var client *smtp.Client

	if mode == TLSImplicit {
		tlsConn := tls.Client(conn, tlsConfig)
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			stop()

			_ = conn.Close()

			return nil, nil, fmt.Errorf("tls: %w", err)
		}

		client, err = smtp.NewClient(tlsConn, host)
	} else {
		client, err = smtp.NewClient(conn, host)
	}

	if err != nil {
		stop()

		_ = conn.Close()

		return nil, nil, fmt.Errorf("connect: %w", err)
	}

	return client, func() {
		stop()

		_ = client.Close()
	}, nil
}

func emailHello(client *smtp.Client, mode string, tlsConfig *tls.Config) error {
	if err := client.Hello("localhost"); err != nil {
		return fmt.Errorf("hello: %w", err)
	}

	if mode != TLSStartTLS {
		return nil
	}

	if supported, _ := client.Extension("STARTTLS"); !supported {
		return errors.New("the SMTP server does not offer STARTTLS")
	}

	if err := client.StartTLS(tlsConfig); err != nil {
		return fmt.Errorf("starttls: %w", err)
	}

	return nil
}

func emailAuth(client *smtp.Client, host string, username, password []byte) error {
	if username == nil {
		return nil
	}

	if err := client.Auth(smtp.PlainAuth("", string(username), string(password), host)); err != nil {
		return fmt.Errorf("authenticate: %w", err)
	}

	return nil
}

func emailSubmit(client *smtp.Client, from string, to []string, message string) error {
	if err := client.Mail(from); err != nil {
		return fmt.Errorf("mail from: %w", err)
	}

	for i, addr := range to {
		if err := client.Rcpt(addr); err != nil {
			return fmt.Errorf("recipient %d: %w", i+1, err)
		}
	}

	w, err := client.Data()
	if err != nil {
		return fmt.Errorf("data: %w", err)
	}

	if _, err := io.WriteString(w, message); err != nil {
		_ = w.Close()

		return fmt.Errorf("data: %w", err)
	}

	if err := w.Close(); err != nil {
		return fmt.Errorf("data: %w", err)
	}

	return nil
}
