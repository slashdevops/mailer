package mailer

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"strings"
	"testing"
)

// replyToContent is the basic text/plain test message with a Reply-To.
func replyToContent(t *testing.T, name, address string) MailContent {
	t.Helper()

	content, err := NewMailContentBuilder().
		WithFromName("Test Sender").
		WithFromAddress("sender@example.com").
		WithToName("Test Recipient").
		WithToAddress("recipient@example.com").
		WithReplyTo(name, address).
		WithSubject("Basic Send Test").
		WithBody("This is a basic test.").
		Build()
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	return content
}

// replyToHeaderLine returns the raw "Reply-To:" line of a rendered message
// header, without its CRLF, or "" when there is none.
func replyToHeaderLine(raw string) string {
	head, _, _ := strings.Cut(raw, "\r\n\r\n")
	for _, line := range strings.Split(head, "\r\n") {
		if strings.HasPrefix(line, "Reply-To:") {
			return line
		}
	}
	return ""
}

func TestMailContentBuilder_ReplyTo_Valid(t *testing.T) {
	tests := []struct {
		name        string
		replyName   string
		replyAddr   string
		wantName    string
		wantAddress string
		wantHeader  string
	}{
		{name: "not set", wantHeader: ""},
		{name: "address only", replyAddr: "support@example.com", wantAddress: "support@example.com", wantHeader: "<support@example.com>"},
		{name: "ASCII name", replyName: "Support Team", replyAddr: "support@example.com", wantName: "Support Team", wantAddress: "support@example.com", wantHeader: `"Support Team" <support@example.com>`},
		{name: "name with comma and quote", replyName: `Doe, "JD"`, replyAddr: "jd@example.com", wantName: `Doe, "JD"`, wantAddress: "jd@example.com", wantHeader: `"Doe, \"JD\"" <jd@example.com>`},
		{name: "non-ASCII name", replyName: "Atención al Cliente", replyAddr: "soporte@example.com", wantName: "Atención al Cliente", wantAddress: "soporte@example.com", wantHeader: "=?utf-8?q?Atenci=C3=B3n_al_Cliente?= <soporte@example.com>"},
		{name: "minimum address length", replyAddr: "a@b", wantAddress: "a@b", wantHeader: "<a@b>"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			content := replyToContent(t, tc.replyName, tc.replyAddr)

			if got := content.ReplyToName(); got != tc.wantName {
				t.Errorf("ReplyToName() = %q, want %q", got, tc.wantName)
			}
			if got := content.ReplyToAddress(); got != tc.wantAddress {
				t.Errorf("ReplyToAddress() = %q, want %q", got, tc.wantAddress)
			}
			if got := formatReplyTo(content); got != tc.wantHeader {
				t.Errorf("formatReplyTo() = %q, want %q", got, tc.wantHeader)
			}
			// Reply-To is not a custom header.
			if got := content.Headers(); got != nil {
				t.Errorf("Headers() = %q, want nil", got)
			}
		})
	}
}

func TestMailContentBuilder_ReplyTo_Invalid(t *testing.T) {
	nameLenErr := fmt.Sprintf("replyToName must be between %d and %d characters", ValidMinReplyToNameLength, ValidMaxReplyToNameLength)
	addrLenErr := fmt.Sprintf("replyToAddress must be between %d and %d characters", ValidMinReplyToAddressLength, ValidMaxReplyToAddressLength)
	const (
		nameUnsafe = "replyToName must not contain line breaks or null bytes"
		addrUnsafe = "replyToAddress must not contain line breaks or null bytes"
		addrBad    = "replyToAddress must be a valid email address"
		addrNotBar = "replyToAddress must be a bare email address, without a display name or angle brackets"
		addrASCII  = "replyToAddress must contain only printable ASCII characters"
	)

	tests := []struct {
		name     string
		modifier func(*MailContentBuilder)
		wantErr  string
	}{
		{name: "name without address", modifier: func(b *MailContentBuilder) { b.WithReplyTo("Support", "") }, wantErr: "replyToAddress is required when replyToName is set"},
		{name: "name too long", modifier: func(b *MailContentBuilder) {
			b.WithReplyTo(strings.Repeat("n", ValidMaxReplyToNameLength+1), "s@example.com")
		}, wantErr: nameLenErr},
		{name: "name with CRLF injection", modifier: func(b *MailContentBuilder) { b.WithReplyTo("Evil\r\nBcc: victim@example.com", "s@example.com") }, wantErr: nameUnsafe},
		{name: "name with LF", modifier: func(b *MailContentBuilder) { b.WithReplyTo("a\nb", "s@example.com") }, wantErr: nameUnsafe},
		{name: "name with NUL", modifier: func(b *MailContentBuilder) { b.WithReplyTo("a\x00b", "s@example.com") }, wantErr: nameUnsafe},
		{name: "address too short", modifier: func(b *MailContentBuilder) { b.WithReplyTo("", "a@") }, wantErr: addrLenErr},
		{name: "address too long", modifier: func(b *MailContentBuilder) {
			b.WithReplyTo("", strings.Repeat("a", ValidMaxReplyToAddressLength-11)+"@example.com")
		}, wantErr: addrLenErr},
		{name: "address with CRLF injection", modifier: func(b *MailContentBuilder) { b.WithReplyTo("", "s@example.com\r\nBcc: victim@example.com") }, wantErr: addrUnsafe},
		{name: "address with NUL", modifier: func(b *MailContentBuilder) { b.WithReplyTo("", "s@exa\x00mple.com") }, wantErr: addrUnsafe},
		{name: "address with non-ASCII local part", modifier: func(b *MailContentBuilder) { b.WithReplyTo("", "josé@example.com") }, wantErr: addrASCII},
		{name: "address with non-ASCII domain", modifier: func(b *MailContentBuilder) { b.WithReplyTo("", "s@exämple.com") }, wantErr: addrASCII},
		{name: "address with tab", modifier: func(b *MailContentBuilder) { b.WithReplyTo("", "s@example.com\t") }, wantErr: addrASCII},
		{name: "address invalid", modifier: func(b *MailContentBuilder) { b.WithReplyTo("Support", "not-an-email") }, wantErr: addrBad},
		{name: "address list", modifier: func(b *MailContentBuilder) { b.WithReplyTo("", "a@example.com, b@example.com") }, wantErr: addrBad},
		{name: "address with display name", modifier: func(b *MailContentBuilder) { b.WithReplyTo("", "Support <s@example.com>") }, wantErr: addrNotBar},
		{name: "address in angle brackets", modifier: func(b *MailContentBuilder) { b.WithReplyTo("", "<s@example.com>") }, wantErr: addrNotBar},
		{name: "address with surrounding space", modifier: func(b *MailContentBuilder) { b.WithReplyTo("", " s@example.com") }, wantErr: addrNotBar},
		{
			name: "custom Reply-To header beside WithReplyTo",
			modifier: func(b *MailContentBuilder) {
				b.WithReplyTo("", "s@example.com").WithHeader("reply-to", "<x@example.com>")
			},
			wantErr: `header "reply-to" is set by the mailer and cannot be overridden`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			b := htmlBuilder()
			tc.modifier(b)

			_, err := b.Build()
			var mailerErr *MailerError
			if !errors.As(err, &mailerErr) {
				t.Fatalf("Build() error = %v (%T), want *MailerError %q", err, err, tc.wantErr)
			}
			if mailerErr.Message != tc.wantErr {
				t.Errorf("Build() error = %q, want %q", mailerErr.Message, tc.wantErr)
			}
		})
	}
}

func TestMailContent_ReplyToKeepsItComparable(t *testing.T) {
	b := htmlBuilder().WithReplyTo("Support", "support@example.com")
	first, err := b.Build()
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	// Reusing the builder must not change a message already built.
	second, err := b.WithReplyTo("", "other@example.com").Build()
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if got := first.ReplyToAddress(); got != "support@example.com" {
		t.Errorf("first.ReplyToAddress() = %q after builder reuse", got)
	}

	again, err := htmlBuilder().WithReplyTo("Support", "support@example.com").Build()
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if first != again {
		t.Error("equal messages compare unequal")
	}
	if first == second {
		t.Error("messages with different Reply-To compare equal")
	}
}

// The header line is ASCII, within RFC 5322's line limit at the maximum
// lengths, and parses back to the same name and address.
func TestBuildMessage_ReplyToIsEncodedAndParsesBack(t *testing.T) {
	longLocal := strings.Repeat("a", 64)
	longDomain := strings.Repeat("d", ValidMaxReplyToAddressLength-len(longLocal)-1-4) + ".com"

	tests := []struct {
		name    string
		reply   string
		address string
	}{
		{name: "non-ASCII", reply: "Atención al Cliente", address: "soporte@example.com"},
		{name: "specials", reply: `Doe, "JD" <x>`, address: "jd@example.com"},
		{name: "maximum lengths", reply: strings.Repeat("ñ", ValidMaxReplyToNameLength/2), address: longLocal + "@" + longDomain},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := buildMessage(replyToContent(t, tc.reply, tc.address))
			if err != nil {
				t.Fatalf("buildMessage: %v", err)
			}

			line := replyToHeaderLine(string(raw))
			if line == "" {
				t.Fatalf("no Reply-To header in %q", raw)
			}
			if len(line) > 998 {
				t.Errorf("Reply-To line has %d characters, more than 998", len(line))
			}
			for i := 0; i < len(line); i++ {
				if c := line[i]; c < ' ' || c > '~' {
					t.Fatalf("Reply-To line has non-ASCII byte %#x: %q", c, line)
				}
			}

			msg, err := mail.ReadMessage(strings.NewReader(string(raw)))
			if err != nil {
				t.Fatalf("mail.ReadMessage: %v", err)
			}
			addr, err := msg.Header.AddressList("Reply-To")
			if err != nil || len(addr) != 1 {
				t.Fatalf("Reply-To = %v (err %v), want one address", addr, err)
			}
			if addr[0].Name != tc.reply || addr[0].Address != tc.address {
				t.Errorf("Reply-To parses to (%q, %q), want (%q, %q)", addr[0].Name, addr[0].Address, tc.reply, tc.address)
			}
		})
	}
}

// Reply-To goes right after To; the rest of the message is unchanged.
func TestBuildMessage_ReplyToPosition(t *testing.T) {
	raw, err := buildMessage(replyToContent(t, "", "support@example.com"))
	if err != nil {
		t.Fatalf("buildMessage: %v", err)
	}

	want := "From: Test Sender <sender@example.com>\r\n" +
		"To: Test Recipient <recipient@example.com>\r\n" +
		"Reply-To: <support@example.com>\r\n" +
		"Subject: Basic Send Test\r\n" +
		"MIME-Version: 1.0\r\n" +
		"Content-Type: text/plain; charset=UTF-8\r\n" +
		"\r\n" +
		"This is a basic test."
	if got := string(raw); got != want {
		t.Errorf("buildMessage() =\n%q\nwant\n%q", got, want)
	}
}

func TestMailerSMTP_Send_ReplyToEndToEnd(t *testing.T) {
	tests := []struct {
		name       string
		content    func(*testing.T) MailContent
		wantHeader string
	}{
		{
			name: "non-ASCII name",
			content: func(t *testing.T) MailContent {
				return replyToContent(t, "Atención al Cliente", "soporte@example.com")
			},
			wantHeader: "Reply-To: =?utf-8?q?Atenci=C3=B3n_al_Cliente?= <soporte@example.com>",
		},
		{
			name:       "not set",
			content:    testMailContent,
			wantHeader: "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			server := newFakeSMTPServer(t, fakeSMTPServer{})
			m, err := NewMailerSMTP(MailerSMTPConf{SMTPHost: server.host(), SMTPPort: server.port()})
			if err != nil {
				t.Fatalf("failed to create mailer: %v", err)
			}

			if err := m.Send(context.Background(), tc.content(t)); err != nil {
				t.Fatalf("Send returned error: %v", err)
			}

			rec := waitForMail(t, server)
			if got := replyToHeaderLine(rec.data); got != tc.wantHeader {
				t.Errorf("Reply-To line = %q, want %q", got, tc.wantHeader)
			}
			if tc.wantHeader == "" && strings.Contains(strings.ToLower(rec.data), "reply-to") {
				t.Errorf("message without Reply-To mentions it: %q", rec.data)
			}
			// Reply-To does not add a recipient.
			if len(rec.to) != 1 || !strings.Contains(rec.to[0], "recipient@example.com") {
				t.Errorf("unexpected RCPT TO: %v", rec.to)
			}
		})
	}
}

func TestMailerMailgunSendsReplyTo(t *testing.T) {
	srv, got := mailgunServer(t, http.StatusOK, `{}`)

	content := replyToContent(t, "Atención al Cliente", "soporte@example.com")
	if err := newTestMailgun(t, srv, "key-secret").Send(t.Context(), content); err != nil {
		t.Fatalf("Send: %v", err)
	}

	want := "=?utf-8?q?Atenci=C3=B3n_al_Cliente?= <soporte@example.com>"
	if values := got.form["h:Reply-To"]; len(values) != 1 || values[0] != want {
		t.Errorf("form[h:Reply-To] = %q, want [%q]", values, want)
	}
	if to := got.form["to"]; len(to) != 1 || to[0] != "Test Recipient <recipient@example.com>" {
		t.Errorf("form[to] = %q; Reply-To must not add a recipient", to)
	}
}

func TestMailerMailgunSendsNoReplyToWhenUnset(t *testing.T) {
	srv, got := mailgunServer(t, http.StatusOK, `{}`)

	if err := newTestMailgun(t, srv, "key-secret").Send(t.Context(), testMailContent(t)); err != nil {
		t.Fatalf("Send: %v", err)
	}

	for field := range got.form {
		if strings.EqualFold(field, "h:Reply-To") {
			t.Errorf("unexpected field %q", field)
		}
	}
}
