package mailer

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"strings"
	"testing"
	"time"
)

func testMailContent(t *testing.T) MailContent {
	t.Helper()
	content, err := NewMailContentBuilder().
		WithFromName("Test Sender").
		WithFromAddress("sender@example.com").
		WithToName("Test Recipient").
		WithToAddress("recipient@example.com").
		WithMimeType(MimeTypeTextPlain).
		WithSubject("Basic Send Test").
		WithBody("This is a basic test.").
		Build()
	if err != nil {
		t.Fatalf("failed to build mail content: %v", err)
	}
	return content
}

func TestNewMailerSMTP_Valid(t *testing.T) {
	validConf := MailerSMTPConf{
		SMTPHost: "smtp.example.com",
		SMTPPort: 587,
		Username: "user@example.com",
		Password: "password123",
	}

	m, err := NewMailerSMTP(validConf)
	if err != nil {
		t.Fatalf("Expected no error for valid config, but got: %v", err)
	}
	if m == nil {
		t.Fatal("Expected mailer instance, but got nil")
	}

	if m.smtpHost != validConf.SMTPHost {
		t.Errorf("Expected smtpHost %q, got %q", validConf.SMTPHost, m.smtpHost)
	}
	if m.smtpPort != validConf.SMTPPort {
		t.Errorf("Expected smtpPort %d, got %d", validConf.SMTPPort, m.smtpPort)
	}
	if m.dialTimeout != DefaultSMTPDialTimeout {
		t.Errorf("Expected default dial timeout %v, got %v", DefaultSMTPDialTimeout, m.dialTimeout)
	}
	if m.localName != DefaultSMTPLocalName {
		t.Errorf("Expected default local name %q, got %q", DefaultSMTPLocalName, m.localName)
	}
}

func TestNewMailerSMTP_DefaultsOverridable(t *testing.T) {
	m, err := NewMailerSMTP(MailerSMTPConf{
		SMTPHost:    "smtp.example.com",
		SMTPPort:    465,
		DialTimeout: 3 * time.Second,
		LocalName:   "mail.example.com",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if m.dialTimeout != 3*time.Second {
		t.Errorf("expected dial timeout 3s, got %v", m.dialTimeout)
	}
	if m.localName != "mail.example.com" {
		t.Errorf("expected custom local name, got %q", m.localName)
	}
	if !m.implicitTLS {
		t.Error("expected implicit TLS to be enabled for port 465")
	}
}

func TestNewMailerSMTP_Invalid(t *testing.T) {
	validConf := func() MailerSMTPConf {
		return MailerSMTPConf{
			SMTPHost: "smtp.example.com",
			SMTPPort: 587,
			Username: "user@example.com",
			Password: "password123",
		}
	}

	testCases := []struct {
		name          string
		modifier      func(*MailerSMTPConf)
		expectedError string
	}{
		{
			name:          "SMTPHost empty",
			modifier:      func(c *MailerSMTPConf) { c.SMTPHost = "" },
			expectedError: fmt.Sprintf("SMTPHost must be between %d and %d characters", ValidMinSMTPHostLength, ValidMaxSMTPHostLength),
		},
		{
			name:          "SMTPHost too long",
			modifier:      func(c *MailerSMTPConf) { c.SMTPHost = strings.Repeat("a", ValidMaxSMTPHostLength+1) },
			expectedError: fmt.Sprintf("SMTPHost must be between %d and %d characters", ValidMinSMTPHostLength, ValidMaxSMTPHostLength),
		},
		{
			name:          "SMTPPort too low",
			modifier:      func(c *MailerSMTPConf) { c.SMTPPort = 0 },
			expectedError: fmt.Sprintf("SMTPPort must be between %d and %d", ValidMinSMTPPort, ValidMaxSMTPPort),
		},
		{
			name:          "SMTPPort too high",
			modifier:      func(c *MailerSMTPConf) { c.SMTPPort = 70000 },
			expectedError: fmt.Sprintf("SMTPPort must be between %d and %d", ValidMinSMTPPort, ValidMaxSMTPPort),
		},
		{
			name:          "Username too long",
			modifier:      func(c *MailerSMTPConf) { c.Username = strings.Repeat("a", ValidMaxUsernameLength+1) },
			expectedError: fmt.Sprintf("Username must be at most %d characters", ValidMaxUsernameLength),
		},
		{
			name:          "Password too long",
			modifier:      func(c *MailerSMTPConf) { c.Password = strings.Repeat("a", ValidMaxPasswordLength+1) },
			expectedError: fmt.Sprintf("Password must be at most %d characters", ValidMaxPasswordLength),
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			conf := validConf()
			tc.modifier(&conf)
			_, err := NewMailerSMTP(conf)

			if err == nil {
				t.Fatalf("Expected error %q, but got nil", tc.expectedError)
			}
			var mailerErr *MailerError
			if !errors.As(err, &mailerErr) {
				t.Fatalf("Expected *MailerError, but got %T", err)
			}
			if mailerErr.Message != tc.expectedError {
				t.Errorf("Expected error message %q, but got %q", tc.expectedError, mailerErr.Message)
			}
		})
	}
}

func TestMailerSMTP_Send_NoAuth(t *testing.T) {
	server := newFakeSMTPServer(t, fakeSMTPServer{})

	m, err := NewMailerSMTP(MailerSMTPConf{SMTPHost: server.host(), SMTPPort: server.port()})
	if err != nil {
		t.Fatalf("failed to create mailer: %v", err)
	}

	if err := m.Send(context.Background(), testMailContent(t)); err != nil {
		t.Fatalf("Send returned error: %v", err)
	}

	rec := waitForMail(t, server)
	if rec.usedTLS {
		t.Error("did not expect TLS on a plain server")
	}
	if !strings.Contains(rec.from, "sender@example.com") {
		t.Errorf("unexpected MAIL FROM: %q", rec.from)
	}
	if len(rec.to) != 1 || !strings.Contains(rec.to[0], "recipient@example.com") {
		t.Errorf("unexpected RCPT TO: %v", rec.to)
	}
	if !strings.Contains(rec.data, "Subject: Basic Send Test") {
		t.Errorf("message missing subject header:\n%s", rec.data)
	}
	if !strings.Contains(rec.data, "\r\n") {
		t.Error("message should use CRLF line endings")
	}
}

func TestMailerSMTP_Send_STARTTLSAndAuth(t *testing.T) {
	server := newFakeSMTPServer(t, fakeSMTPServer{offerTLS: true, offerAuth: true})

	m, err := NewMailerSMTP(MailerSMTPConf{
		SMTPHost:   server.host(),
		SMTPPort:   server.port(),
		Username:   "user",
		Password:   "secret",
		RequireTLS: true,
		TLSConfig:  &tls.Config{InsecureSkipVerify: true},
	})
	if err != nil {
		t.Fatalf("failed to create mailer: %v", err)
	}

	if err := m.Send(context.Background(), testMailContent(t)); err != nil {
		t.Fatalf("Send returned error: %v", err)
	}

	rec := waitForMail(t, server)
	if !rec.usedTLS {
		t.Error("expected STARTTLS to secure the connection")
	}
	if !rec.authed {
		t.Error("expected authentication to occur")
	}
}

func TestMailerSMTP_Send_ImplicitTLS(t *testing.T) {
	server := newFakeSMTPServer(t, fakeSMTPServer{implicit: true, offerAuth: true})

	m, err := NewMailerSMTP(MailerSMTPConf{
		SMTPHost:    server.host(),
		SMTPPort:    server.port(),
		Username:    "user",
		Password:    "secret",
		ImplicitTLS: true,
		TLSConfig:   &tls.Config{InsecureSkipVerify: true},
	})
	if err != nil {
		t.Fatalf("failed to create mailer: %v", err)
	}

	if err := m.Send(context.Background(), testMailContent(t)); err != nil {
		t.Fatalf("Send returned error: %v", err)
	}

	rec := waitForMail(t, server)
	if !rec.usedTLS {
		t.Error("expected implicit TLS connection")
	}
}

func TestMailerSMTP_Send_RequireTLSFailsWithoutSupport(t *testing.T) {
	server := newFakeSMTPServer(t, fakeSMTPServer{offerTLS: false})

	m, err := NewMailerSMTP(MailerSMTPConf{
		SMTPHost:   server.host(),
		SMTPPort:   server.port(),
		RequireTLS: true,
	})
	if err != nil {
		t.Fatalf("failed to create mailer: %v", err)
	}

	err = m.Send(context.Background(), testMailContent(t))
	if err == nil {
		t.Fatal("expected an error when TLS is required but unsupported")
	}
	if !strings.Contains(err.Error(), "STARTTLS") {
		t.Errorf("expected STARTTLS-related error, got %v", err)
	}
}

func TestMailerSMTP_Send_ContextCancelled(t *testing.T) {
	server := newFakeSMTPServer(t, fakeSMTPServer{})
	m, err := NewMailerSMTP(MailerSMTPConf{SMTPHost: server.host(), SMTPPort: server.port()})
	if err != nil {
		t.Fatalf("failed to create mailer: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err = m.Send(ctx, testMailContent(t))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestMailerSMTP_Send_ConnectionFailure(t *testing.T) {
	m, err := NewMailerSMTP(MailerSMTPConf{
		SMTPHost:    "127.0.0.1",
		SMTPPort:    1, // nothing is listening here
		DialTimeout: 500 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("failed to create mailer: %v", err)
	}

	err = m.Send(context.Background(), testMailContent(t))
	if err == nil {
		t.Fatal("expected a connection error")
	}
	var mailerErr *MailerError
	if !errors.As(err, &mailerErr) {
		t.Fatalf("expected *MailerError, got %T", err)
	}
	if !strings.Contains(mailerErr.Message, "failed to connect") {
		t.Errorf("expected connect failure message, got %q", mailerErr.Message)
	}
}

func TestBuildMessage(t *testing.T) {
	content := testMailContent(t)
	raw, err := buildMessage(content)
	if err != nil {
		t.Fatalf("buildMessage: %v", err)
	}
	msg := string(raw)

	for _, want := range []string{
		"From: Test Sender <sender@example.com>\r\n",
		"To: Test Recipient <recipient@example.com>\r\n",
		"Subject: Basic Send Test\r\n",
		"MIME-Version: 1.0\r\n",
		"Content-Type: text/plain; charset=UTF-8\r\n",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("message missing %q in:\n%s", want, msg)
		}
	}
}

// TestBuildMessage_SingleBodyIsUnchanged pins the exact bytes a single-body
// message renders to, so adding custom headers and multipart/alternative cannot
// change what a v1.1.0 caller sends.
func TestBuildMessage_SingleBodyIsUnchanged(t *testing.T) {
	plain := testMailContent(t)

	html, err := NewMailContentBuilder().
		WithFromName("Test Sender").
		WithFromAddress("sender@example.com").
		WithToName("Test Recipient").
		WithToAddress("recipient@example.com").
		WithMimeType(MimeTypeTextHTML).
		WithSubject("Html").
		WithBody("<p>line one</p>\n<p>line two</p>").
		Build()
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	tests := []struct {
		name    string
		content MailContent
		want    string
	}{
		{
			name:    "text/plain",
			content: plain,
			want: "From: Test Sender <sender@example.com>\r\n" +
				"To: Test Recipient <recipient@example.com>\r\n" +
				"Subject: Basic Send Test\r\n" +
				"MIME-Version: 1.0\r\n" +
				"Content-Type: text/plain; charset=UTF-8\r\n" +
				"\r\n" +
				"This is a basic test.",
		},
		{
			name:    "text/html",
			content: html,
			want: "From: Test Sender <sender@example.com>\r\n" +
				"To: Test Recipient <recipient@example.com>\r\n" +
				"Subject: Html\r\n" +
				"MIME-Version: 1.0\r\n" +
				"Content-Type: text/html; charset=UTF-8\r\n" +
				"\r\n" +
				"<p>line one</p>\r\n<p>line two</p>",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			msg, err := buildMessage(tc.content)
			if err != nil {
				t.Fatalf("buildMessage: %v", err)
			}
			got := string(msg)
			if got != tc.want {
				t.Errorf("buildMessage() =\n%q\nwant\n%q", got, tc.want)
			}
		})
	}
}

func waitForMail(t *testing.T, s *fakeSMTPServer) receivedMail {
	t.Helper()
	select {
	case rec := <-s.received:
		return rec
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the server to receive mail")
		return receivedMail{}
	}
}

// richContent is an HTML message with a text alternative and the RFC 8058
// one-click unsubscribe headers. Its bodies carry non-ASCII text, a line far
// longer than 76 characters, trailing spaces and a line starting with a dot.
func richContent(t *testing.T) MailContent {
	t.Helper()

	content, err := NewMailContentBuilder().
		WithFromName("Test Sender").
		WithFromAddress("sender@example.com").
		WithToName("Test Recipient").
		WithToAddress("recipient@example.com").
		WithMimeType(MimeTypeTextHTML).
		WithSubject("Campaign").
		WithBody(richHTML).
		WithTextBody(richText).
		WithHeader("List-Unsubscribe", "<https://example.com/unsubscribe?u=123>").
		WithHeader("List-Unsubscribe-Post", "List-Unsubscribe=One-Click").
		Build()
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	return content
}

var (
	richText = "Hola, señora — 10 € off.  \n" + strings.Repeat("long line ", 40) + "\n.dot line\n=_ and -- are body text"
	richHTML = "<p>Hola, señora — 10 € off.</p>\n<p>" + strings.Repeat("long line ", 40) + "</p>"
)

// parseAlternative parses a rendered multipart/alternative message and returns
// its top-level header and the decoded text and HTML parts with LF endings. It
// fails the test unless each part declares UTF-8 and quoted-printable.
func parseAlternative(t *testing.T, raw string) (mail.Header, string, string) {
	t.Helper()

	msg, err := mail.ReadMessage(strings.NewReader(raw))
	if err != nil {
		t.Fatalf("mail.ReadMessage: %v", err)
	}

	mediaType, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil {
		t.Fatalf("parse Content-Type: %v", err)
	}
	if mediaType != "multipart/alternative" {
		t.Fatalf("Content-Type = %q, want multipart/alternative", mediaType)
	}
	if !strings.HasPrefix(params["boundary"], "=_") {
		t.Errorf("boundary = %q, want a =_ prefix", params["boundary"])
	}

	mr := multipart.NewReader(msg.Body, params["boundary"])
	var bodies []string
	for _, wantType := range []string{"text/plain; charset=UTF-8", "text/html; charset=UTF-8"} {
		// NextRawPart keeps the transfer encoding, so the header can be checked.
		part, err := mr.NextRawPart()
		if err != nil {
			t.Fatalf("NextRawPart: %v", err)
		}
		if got := part.Header.Get("Content-Type"); got != wantType {
			t.Errorf("part Content-Type = %q, want %q", got, wantType)
		}
		if got := part.Header.Get("Content-Transfer-Encoding"); got != "quoted-printable" {
			t.Errorf("part Content-Transfer-Encoding = %q, want quoted-printable", got)
		}
		decoded, err := io.ReadAll(quotedprintable.NewReader(part))
		if err != nil {
			t.Fatalf("decode quoted-printable: %v", err)
		}
		bodies = append(bodies, strings.ReplaceAll(string(decoded), "\r\n", "\n"))
	}
	if _, err := mr.NextRawPart(); !errors.Is(err, io.EOF) {
		t.Errorf("expected exactly two parts, next part error = %v", err)
	}

	return msg.Header, bodies[0], bodies[1]
}

func TestBuildMessage_MultipartAlternative(t *testing.T) {
	raw, err := buildMessage(richContent(t))
	if err != nil {
		t.Fatalf("buildMessage: %v", err)
	}
	msg := string(raw)

	// Every line ends in CRLF and stays within RFC 5322's 998-character limit.
	if bare := strings.Count(msg, "\n") - strings.Count(msg, "\r\n"); bare != 0 {
		t.Errorf("found %d bare LF line endings", bare)
	}
	for _, line := range strings.Split(msg, "\r\n") {
		if len(line) > 998 {
			t.Errorf("line of %d characters exceeds 998", len(line))
		}
	}

	header, text, html := parseAlternative(t, msg)
	for name, want := range map[string]string{
		"From":                  "Test Sender <sender@example.com>",
		"To":                    "Test Recipient <recipient@example.com>",
		"Subject":               "Campaign",
		"MIME-Version":          "1.0",
		"List-Unsubscribe":      "<https://example.com/unsubscribe?u=123>",
		"List-Unsubscribe-Post": "List-Unsubscribe=One-Click",
	} {
		if got := header.Get(name); got != want {
			t.Errorf("header %s = %q, want %q", name, got, want)
		}
	}
	if text != richText {
		t.Errorf("text part = %q, want %q", text, richText)
	}
	if html != richHTML {
		t.Errorf("html part = %q, want %q", html, richHTML)
	}
}

func TestBuildMessage_CustomHeadersOnASingleBody(t *testing.T) {
	content, err := NewMailContentBuilder().
		WithFromName("Test Sender").
		WithFromAddress("sender@example.com").
		WithToName("Test Recipient").
		WithToAddress("recipient@example.com").
		WithSubject("Basic Send Test").
		WithBody("This is a basic test.").
		WithHeader("List-Unsubscribe", "<https://example.com/u>").
		WithHeader("X-Campaign", "spring").
		Build()
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	raw, err := buildMessage(content)
	if err != nil {
		t.Fatalf("buildMessage: %v", err)
	}

	want := "From: Test Sender <sender@example.com>\r\n" +
		"To: Test Recipient <recipient@example.com>\r\n" +
		"Subject: Basic Send Test\r\n" +
		"List-Unsubscribe: <https://example.com/u>\r\n" +
		"X-Campaign: spring\r\n" +
		"MIME-Version: 1.0\r\n" +
		"Content-Type: text/plain; charset=UTF-8\r\n" +
		"\r\n" +
		"This is a basic test."
	if got := string(raw); got != want {
		t.Errorf("buildMessage() =\n%q\nwant\n%q", got, want)
	}
}

func TestRenderMessage_RedrawsABoundaryFoundInTheBody(t *testing.T) {
	content, err := htmlBuilder().WithBody("<p>COLLIDE</p>").WithTextBody("text").Build()
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	draws := []string{"COLLIDE", "fresh-boundary"}
	next := func() string {
		b := draws[0]
		draws = draws[1:]
		return b
	}

	raw, err := renderMessage(content, next)
	if err != nil {
		t.Fatalf("renderMessage: %v", err)
	}

	msg, err := mail.ReadMessage(strings.NewReader(string(raw)))
	if err != nil {
		t.Fatalf("mail.ReadMessage: %v", err)
	}
	_, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil {
		t.Fatalf("parse Content-Type: %v", err)
	}
	if got := params["boundary"]; got != "fresh-boundary" {
		t.Errorf("boundary = %q, want the second draw", got)
	}
}

func TestRenderMessage_FailsWhenEveryBoundaryCollides(t *testing.T) {
	content, err := htmlBuilder().WithTextBody("COLLIDE").Build()
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	_, err = renderMessage(content, func() string { return "COLLIDE" })
	var mailerErr *MailerError
	if !errors.As(err, &mailerErr) {
		t.Fatalf("renderMessage() error = %v, want *MailerError", err)
	}
}

func TestRenderMessage_RejectsAnInvalidBoundary(t *testing.T) {
	content, err := htmlBuilder().WithTextBody("text").Build()
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	// A boundary may not end in a space (RFC 2046).
	_, err = renderMessage(content, func() string { return "bad " })
	var mailerErr *MailerError
	if !errors.As(err, &mailerErr) {
		t.Fatalf("renderMessage() error = %v, want *MailerError", err)
	}
}

func TestRandomBoundary(t *testing.T) {
	a, b := randomBoundary(), randomBoundary()
	if a == b {
		t.Errorf("two boundaries are equal: %q", a)
	}
	for _, boundary := range []string{a, b} {
		if !strings.HasPrefix(boundary, "=_") {
			t.Errorf("boundary %q lacks the =_ prefix", boundary)
		}
		if err := multipart.NewWriter(io.Discard).SetBoundary(boundary); err != nil {
			t.Errorf("boundary %q is not valid: %v", boundary, err)
		}
	}
}

func TestMailerSMTP_Send_MultipartAlternativeEndToEnd(t *testing.T) {
	server := newFakeSMTPServer(t, fakeSMTPServer{})

	m, err := NewMailerSMTP(MailerSMTPConf{SMTPHost: server.host(), SMTPPort: server.port()})
	if err != nil {
		t.Fatalf("failed to create mailer: %v", err)
	}

	if err := m.Send(context.Background(), richContent(t)); err != nil {
		t.Fatalf("Send returned error: %v", err)
	}

	rec := waitForMail(t, server)
	if len(rec.to) != 1 || !strings.Contains(rec.to[0], "recipient@example.com") {
		t.Errorf("unexpected RCPT TO: %v", rec.to)
	}

	header, text, html := parseAlternative(t, rec.data)
	if got := header.Get("List-Unsubscribe-Post"); got != "List-Unsubscribe=One-Click" {
		t.Errorf("List-Unsubscribe-Post = %q", got)
	}
	if got := header.Get("List-Unsubscribe"); got != "<https://example.com/unsubscribe?u=123>" {
		t.Errorf("List-Unsubscribe = %q", got)
	}
	if text != richText {
		t.Errorf("text part = %q, want %q", text, richText)
	}
	if html != richHTML {
		t.Errorf("html part = %q, want %q", html, richHTML)
	}
}
