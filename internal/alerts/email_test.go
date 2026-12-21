package alerts

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"math/big"
	"mime"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

type smtpMessage struct {
	from     string
	to       []string
	data     string
	tls      bool
	auth     bool
	authUser string
	authPass string
}

type fakeSMTP struct {
	host       string
	port       int
	cert       tls.Certificate
	pool       *x509.CertPool
	startTLS   bool
	implicit   bool
	mu         sync.Mutex
	messages   []smtpMessage
	listener   net.Listener
	acceptDone chan struct{}
}

func newFakeSMTP(t *testing.T, startTLS, implicit bool) *fakeSMTP {
	t.Helper()

	cert, pool := testCertificate(t)

	var lc net.ListenConfig

	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	tcpAddr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		_ = ln.Close()

		t.Fatal("the listener is not a TCP listener")
	}

	s := &fakeSMTP{
		host: "127.0.0.1", port: tcpAddr.Port, cert: cert, pool: pool,
		startTLS: startTLS, implicit: implicit, listener: ln, acceptDone: make(chan struct{}),
	}

	t.Cleanup(func() {
		_ = ln.Close()

		<-s.acceptDone
	})

	go s.accept()

	return s
}

func testCertificate(t *testing.T) (tls.Certificate, *x509.CertPool) {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "smtp.test"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		DNSNames:              []string{"localhost"},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
	}

	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}

	parsed, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}

	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}

	cert, err := tls.X509KeyPair(
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}),
	)
	if err != nil {
		t.Fatal(err)
	}

	pool := x509.NewCertPool()
	pool.AddCert(parsed)

	return cert, pool
}

func (s *fakeSMTP) accept() {
	defer close(s.acceptDone)

	for {
		conn, err := s.listener.Accept()
		if err != nil {
			return
		}

		go s.handle(conn)
	}
}

type smtpSession struct {
	srv           *fakeSMTP
	conn          net.Conn
	br            *bufio.Reader
	isTLS         bool
	from          string
	to            []string
	authUser      string
	authPass      string
	authenticated bool
}

func (s *fakeSMTP) handle(conn net.Conn) {
	session := &smtpSession{srv: s, conn: conn, br: bufio.NewReader(conn), isTLS: s.implicit}
	defer func() { _ = session.conn.Close() }()

	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))

	if s.implicit {
		if err := session.startTLS(); err != nil {
			return
		}
	}

	session.write("220 fake ESMTP\r\n")

	for {
		line, err := session.br.ReadString('\n')
		if err != nil {
			return
		}

		if !session.command(strings.TrimRight(line, "\r\n")) {
			return
		}
	}
}

func (s *smtpSession) write(format string, args ...any) {
	_, _ = fmt.Fprintf(s.conn, format, args...)
}

func (s *smtpSession) startTLS() error {
	tc := tls.Server(s.conn, &tls.Config{Certificates: []tls.Certificate{s.srv.cert}, MinVersion: tls.VersionTLS12})
	if err := tc.HandshakeContext(context.Background()); err != nil {
		return err
	}

	s.conn, s.br, s.isTLS = tc, bufio.NewReader(tc), true

	return nil
}

func (s *smtpSession) command(line string) bool {
	upper := strings.ToUpper(line)

	switch {
	case strings.HasPrefix(upper, "EHLO"), strings.HasPrefix(upper, "HELO"):
		s.ehlo()

		return true
	case upper == "STARTTLS":
		return s.startTLSCommand()
	case strings.HasPrefix(upper, "AUTH PLAIN"):
		return s.authPlain(line)
	case strings.HasPrefix(upper, "MAIL FROM:"):
		s.from = angleAddr(line[len("MAIL FROM:"):])
		s.write("250 ok\r\n")

		return true
	case strings.HasPrefix(upper, "RCPT TO:"):
		s.to = append(s.to, angleAddr(line[len("RCPT TO:"):]))
		s.write("250 ok\r\n")

		return true
	case upper == "DATA":
		return s.data()
	case upper == "QUIT":
		s.write("221 bye\r\n")

		return false
	default:
		s.write("500 unknown\r\n")

		return true
	}
}

func (s *smtpSession) ehlo() {
	caps := []string{"fake"}
	if s.srv.startTLS && !s.isTLS {
		caps = append(caps, "STARTTLS")
	}

	caps = append(caps, "AUTH PLAIN")

	for i, c := range caps {
		if i == len(caps)-1 {
			s.write("250 %s\r\n", c)
		} else {
			s.write("250-%s\r\n", c)
		}
	}
}

func (s *smtpSession) startTLSCommand() bool {
	if !s.srv.startTLS || s.isTLS {
		s.write("454 TLS not available\r\n")

		return true
	}

	s.write("220 Ready to start TLS\r\n")

	return s.startTLS() == nil
}

func (s *smtpSession) authPlain(line string) bool {
	rest := strings.TrimSpace(line[len("AUTH PLAIN"):])
	if rest == "" {
		s.write("334 \r\n")

		l, err := s.br.ReadString('\n')
		if err != nil {
			return false
		}

		rest = strings.TrimSpace(l)
	}

	b, err := base64.StdEncoding.DecodeString(rest)
	if err != nil {
		s.write("501 bad auth\r\n")

		return true
	}

	parts := strings.Split(string(b), "\x00")
	if len(parts) != 3 {
		s.write("501 bad auth\r\n")

		return true
	}

	s.authUser, s.authPass, s.authenticated = parts[1], parts[2], true
	s.write("235 ok\r\n")

	return true
}

func (s *smtpSession) data() bool {
	s.write("354 go ahead\r\n")

	var data strings.Builder

	for {
		dl, err := s.br.ReadString('\n')
		if err != nil {
			return false
		}

		if dl == ".\r\n" || dl == ".\n" {
			break
		}

		if strings.HasPrefix(dl, "..") {
			dl = dl[1:]
		}

		data.WriteString(dl)
	}

	s.srv.mu.Lock()
	s.srv.messages = append(s.srv.messages, smtpMessage{
		from: s.from, to: slices.Clone(s.to), data: data.String(), tls: s.isTLS,
		auth: s.authenticated, authUser: s.authUser, authPass: s.authPass,
	})
	s.srv.mu.Unlock()

	s.write("250 accepted\r\n")
	s.from, s.to = "", nil

	return true
}

func angleAddr(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "<")

	if i := strings.Index(s, ">"); i >= 0 {
		s = s[:i]
	}

	return s
}

func (s *fakeSMTP) received(t *testing.T) smtpMessage {
	t.Helper()

	s.mu.Lock()
	defer s.mu.Unlock()

	if len(s.messages) != 1 {
		t.Fatalf("messages = %d, want 1", len(s.messages))
	}

	return s.messages[0]
}

func (s *fakeSMTP) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return len(s.messages)
}

func emailSender(t *testing.T, srv *fakeSMTP) *Sender {
	t.Helper()

	s := NewSender(&http.Client{Timeout: 5 * time.Second, CheckRedirect: NoRedirects}, "https://portal.example.org")
	s.now = func() time.Time { return testNow }
	s.timeout = 5 * time.Second
	s.tlsConfig = func(host string) *tls.Config {
		return &tls.Config{RootCAs: srv.pool, ServerName: host, MinVersion: tls.VersionTLS12}
	}

	return s
}

func emailChannel(srv *fakeSMTP, mode string) Channel {
	return Channel{
		Name: "mail", Type: Email, Host: srv.host, Port: srv.port,
		From: "portal@example.org", To: []string{"team@example.org", "oncall@example.org"}, TLS: mode,
	}
}

func TestSend_email_startTLS(t *testing.T) {
	t.Parallel()

	srv := newFakeSMTP(t, true, false)

	if err := emailSender(t, srv).Send(t.Context(), emailChannel(srv, TLSStartTLS), budgetAlert); err != nil {
		t.Fatal(err)
	}

	got := srv.received(t)
	if !got.tls {
		t.Error("the message did not travel over TLS")
	}

	if got.auth {
		t.Error("the sender authenticated without credentials")
	}

	if got.from != "portal@example.org" || !slices.Equal(got.to, []string{"team@example.org", "oncall@example.org"}) {
		t.Errorf("envelope = %q -> %v", got.from, got.to)
	}

	headers, body, ok := strings.Cut(got.data, "\r\n\r\n")
	if !ok {
		t.Fatalf("message has no header separator: %q", got.data)
	}

	wantSubject := mime.QEncoding.Encode("utf-8", headerValue("Portal for agentgateway: "+budgetAlert.Text()))
	if !strings.Contains(headers, "Subject: "+wantSubject) {
		t.Errorf("headers = %q, want subject %q", headers, wantSubject)
	}

	if !strings.Contains(headers, "From: portal@example.org") || !strings.Contains(headers, "To: team@example.org, oncall@example.org") {
		t.Errorf("headers = %q", headers)
	}

	if !strings.Contains(headers, "Content-Type: text/plain; charset=utf-8") {
		t.Errorf("headers = %q", headers)
	}

	if !strings.Contains(body, budgetAlert.Text()) || !strings.Contains(body, "https://portal.example.org/keys/team-a") {
		t.Errorf("body = %q", body)
	}
}

func TestSend_email_implicitTLSWithAuth(t *testing.T) {
	t.Parallel()

	srv := newFakeSMTP(t, false, true)
	c := emailChannel(srv, TLSImplicit)
	c.UsernameFile = writeFile(t, "username", "mailer")
	c.PasswordFile = writeFile(t, "password", "s3cr3t")

	if err := emailSender(t, srv).Send(t.Context(), c, budgetAlert); err != nil {
		t.Fatal(err)
	}

	got := srv.received(t)
	if !got.tls {
		t.Error("the message did not travel over TLS")
	}

	if !got.auth || got.authUser != "mailer" || got.authPass != "s3cr3t" {
		t.Errorf("auth = %v %q %q", got.auth, got.authUser, got.authPass)
	}

	if got.from != "portal@example.org" || !slices.Equal(got.to, []string{"team@example.org", "oncall@example.org"}) {
		t.Errorf("envelope = %q -> %v", got.from, got.to)
	}
}

func TestSend_email_refusesWithoutSTARTTLS(t *testing.T) {
	t.Parallel()

	srv := newFakeSMTP(t, false, false)

	err := emailSender(t, srv).Send(t.Context(), emailChannel(srv, TLSStartTLS), budgetAlert)
	if err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Fatalf("Send() = %v, want an error about STARTTLS", err)
	}

	if n := srv.count(); n != 0 {
		t.Errorf("messages = %d, want none", n)
	}
}

func TestSend_email_verifiesCertificate(t *testing.T) {
	t.Parallel()

	srv := newFakeSMTP(t, false, true)
	s := NewSender(&http.Client{Timeout: 5 * time.Second, CheckRedirect: NoRedirects}, "https://portal.example.org")
	s.now = func() time.Time { return testNow }
	s.timeout = 5 * time.Second

	err := s.Send(t.Context(), emailChannel(srv, TLSImplicit), budgetAlert)
	if err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Fatalf("Send() = %v, want a certificate error", err)
	}

	if n := srv.count(); n != 0 {
		t.Errorf("messages = %d, want none", n)
	}
}

func TestSend_email_asciiHeadersAndMessageID(t *testing.T) {
	t.Parallel()

	srv := newFakeSMTP(t, true, false)
	loss := Alert{
		Rule: RulePriceLoss, Gateway: "default", Subject: "modèle-größe", Month: monthOf(testNow), Channel: "admins",
		Currency: "EUR", UnpricedCalls: 2, FirstUnpriced: testNow, LastPriced: testNow.Add(-time.Hour),
	}

	if err := emailSender(t, srv).Send(t.Context(), emailChannel(srv, TLSStartTLS), loss); err != nil {
		t.Fatal(err)
	}

	headers, _, ok := strings.Cut(srv.received(t).data, "\r\n\r\n")
	if !ok {
		t.Fatal("message has no header separator")
	}

	if !strings.ContainsFunc(loss.Text(), func(r rune) bool { return r > 0x7e }) {
		t.Fatal("the alert's text has no character outside ASCII to encode")
	}

	if strings.ContainsFunc(headers, func(r rune) bool { return r > 0x7e }) {
		t.Errorf("headers = %q, want ASCII only", headers)
	}

	if !regexp.MustCompile(`(?m)^Message-ID: <[A-Z2-7]+@example\.org>$`).MatchString(strings.ReplaceAll(headers, "\r\n", "\n")) {
		t.Errorf("headers = %q, want a Message-ID in the sender's domain", headers)
	}
}

func TestSend_email_headerInjection(t *testing.T) {
	t.Parallel()

	t.Run("subject", func(t *testing.T) {
		t.Parallel()

		srv := newFakeSMTP(t, true, false)
		a := budgetAlert
		a.Subject = "team-a\r\nBcc: evil@example.org"

		if err := emailSender(t, srv).Send(t.Context(), emailChannel(srv, TLSStartTLS), a); err != nil {
			t.Fatal(err)
		}

		got := srv.received(t)

		headers, _, ok := strings.Cut(got.data, "\r\n\r\n")
		if !ok {
			t.Fatalf("message has no header separator: %q", got.data)
		}

		for line := range strings.SplitSeq(headers, "\r\n") {
			if strings.HasPrefix(strings.ToLower(line), "bcc:") || strings.HasPrefix(strings.ToLower(line), "evil:") {
				t.Errorf("injected header line %q", line)
			}
		}

		wantSubject := mime.QEncoding.Encode("utf-8", headerValue("Portal for agentgateway: "+a.Text()))
		if !strings.Contains(headers, "Subject: "+wantSubject) {
			t.Errorf("headers = %q, want subject %q", headers, wantSubject)
		}

		if strings.Contains(headers, "evil@example.org\r\n") {
			t.Errorf("headers = %q", headers)
		}
	})

	for _, tt := range []struct {
		name string
		set  func(*Channel)
	}{
		{"from", func(c *Channel) { c.From = "portal@example.org\r\nBcc: evil@example.org" }},
		{"to", func(c *Channel) { c.To[0] = "team@example.org\r\nBcc: evil@example.org" }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv := newFakeSMTP(t, true, false)
			c := emailChannel(srv, TLSStartTLS)
			tt.set(&c)

			err := emailSender(t, srv).Send(t.Context(), c, budgetAlert)
			if err == nil {
				t.Fatal("Send() accepted an address with CR or LF")
			}

			if n := srv.count(); n != 0 {
				t.Errorf("messages = %d, want none", n)
			}
		})
	}
}

func TestSend_email_rejectsBadChannel(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		mutate  func(*testing.T, *Channel)
		wantErr string
	}{
		{"port", func(_ *testing.T, c *Channel) { c.Port = 70000 }, "port"},
		{"from", func(_ *testing.T, c *Channel) { c.From = "nope" }, "from"},
		{"to", func(_ *testing.T, c *Channel) { c.To = nil }, "recipient"},
		{"to address", func(_ *testing.T, c *Channel) { c.To = []string{"nope"} }, "recipient"},
		{"tls", func(_ *testing.T, c *Channel) { c.TLS = "plain" }, "TLS"},
		{"username without password", func(t *testing.T, c *Channel) {
			t.Helper()

			c.UsernameFile = writeFile(t, "u", "mailer")
		}, "together"},
		{"missing password file", func(t *testing.T, c *Channel) {
			t.Helper()

			c.UsernameFile = writeFile(t, "u", "mailer")
			c.PasswordFile = "/does/not/exist"
		}, "password cannot be read"},
		{"empty password file", func(t *testing.T, c *Channel) {
			t.Helper()

			c.UsernameFile = writeFile(t, "u", "mailer")
			c.PasswordFile = writeFile(t, "p", " ")
		}, "password is empty"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv := newFakeSMTP(t, true, false)
			c := emailChannel(srv, TLSStartTLS)
			tt.mutate(t, &c)

			err := emailSender(t, srv).Send(t.Context(), c, budgetAlert)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("Send() = %v, want an error with %q", err, tt.wantErr)
			}

			if n := srv.count(); n != 0 {
				t.Errorf("messages = %d, want none", n)
			}
		})
	}
}

func TestSend_email_testAlert(t *testing.T) {
	t.Parallel()

	srv := newFakeSMTP(t, true, false)
	a := Alert{Rule: RuleTest, Subject: "mail", Channel: "mail", Month: monthOf(testNow)}

	if err := emailSender(t, srv).Send(t.Context(), emailChannel(srv, TLSStartTLS), a); err != nil {
		t.Fatal(err)
	}

	got := srv.received(t)

	_, body, ok := strings.Cut(got.data, "\r\n\r\n")
	if !ok {
		t.Fatalf("message has no header separator: %q", got.data)
	}

	if !strings.Contains(body, "Test message from the Portal for agentgateway to the channel mail.") || !strings.Contains(body, "https://portal.example.org/alerts") {
		t.Errorf("body = %q", body)
	}
}
