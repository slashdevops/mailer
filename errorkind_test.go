package mailer

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// assertKind checks that err is a *MailerError of the given kind, message and
// codes, and that errors.Is and KindOf agree.
func assertKind(t *testing.T, err error, kind ErrorKind, message string, smtpCode, statusCode int) {
	t.Helper()

	var mailerErr *MailerError
	if !errors.As(err, &mailerErr) {
		t.Fatalf("error = %v (%T), want a *MailerError", err, err)
	}
	if mailerErr.Kind != kind {
		t.Errorf("Kind = %q, want %q (error: %v)", mailerErr.Kind, kind, err)
	}
	if message != "" && mailerErr.Message != message {
		t.Errorf("Message = %q, want %q", mailerErr.Message, message)
	}
	if mailerErr.SMTPCode != smtpCode {
		t.Errorf("SMTPCode = %d, want %d", mailerErr.SMTPCode, smtpCode)
	}
	if mailerErr.StatusCode != statusCode {
		t.Errorf("StatusCode = %d, want %d", mailerErr.StatusCode, statusCode)
	}
	if !errors.Is(err, kind) {
		t.Errorf("errors.Is(err, %q) = false", kind)
	}
	if other := KindInternal; kind != other && errors.Is(err, other) {
		t.Errorf("errors.Is(err, %q) = true for a %q error", other, kind)
	}
	if got := KindOf(err); got != kind {
		t.Errorf("KindOf(err) = %q, want %q", got, kind)
	}
}

func TestMailerSMTP_ErrorKinds(t *testing.T) {
	skipVerify := &tls.Config{InsecureSkipVerify: true}
	refuse := func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("refused by policy")
	}
	blockUntilDone := func(ctx context.Context, _, _ string) (net.Conn, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}

	tests := []struct {
		name     string
		server   fakeSMTPServer
		conf     MailerSMTPConf
		kind     ErrorKind
		message  string
		smtpCode int
	}{
		{
			name:    "connect refused by the dial hook",
			conf:    MailerSMTPConf{DialContext: refuse},
			kind:    KindConnect,
			message: "failed to connect to SMTP server",
		},
		{
			name:     "greeting refuses the session",
			server:   fakeSMTPServer{reject: map[string]string{"GREETING": "554 5.3.2 no service"}},
			kind:     KindConnect,
			message:  "failed to initialize SMTP client",
			smtpCode: 554,
		},
		{
			name:    "implicit TLS certificate does not verify",
			server:  fakeSMTPServer{implicit: true},
			conf:    MailerSMTPConf{ImplicitTLS: true},
			kind:    KindTLS,
			message: "failed TLS handshake with SMTP server",
		},
		{
			name:    "STARTTLS certificate does not verify",
			server:  fakeSMTPServer{offerTLS: true},
			kind:    KindTLS,
			message: "failed to start TLS with SMTP server",
		},
		{
			name:    "STARTTLS unavailable but required",
			conf:    MailerSMTPConf{RequireTLS: true},
			kind:    KindTLSUnavailable,
			message: "SMTP server does not support STARTTLS but RequireTLS is set",
		},
		{
			name:     "EHLO and HELO refused",
			server:   fakeSMTPServer{reject: map[string]string{"EHLO": "502 5.5.1 no", "HELO": "502 5.5.1 no"}},
			kind:     KindProtocol,
			message:  "failed to send SMTP EHLO",
			smtpCode: 502,
		},
		{
			name:     "authentication refused",
			server:   fakeSMTPServer{offerTLS: true, offerAuth: true, reject: map[string]string{"AUTH": "535 5.7.8 authentication credentials invalid"}},
			conf:     MailerSMTPConf{Username: "user", Password: "wrong", TLSConfig: skipVerify},
			kind:     KindAuth,
			message:  "failed to authenticate with SMTP server",
			smtpCode: 535,
		},
		{
			name:     "sender refused",
			server:   fakeSMTPServer{reject: map[string]string{"MAIL": "550 5.7.1 sender not allowed"}},
			kind:     KindSenderRefused,
			message:  "failed to set SMTP sender",
			smtpCode: 550,
		},
		{
			name:     "recipient refused",
			server:   fakeSMTPServer{reject: map[string]string{"RCPT": "550 5.1.1 no such user"}},
			kind:     KindRecipientRefused,
			message:  "failed to set SMTP recipient",
			smtpCode: 550,
		},
		{
			name:     "DATA refused",
			server:   fakeSMTPServer{reject: map[string]string{"DATA": "554 5.5.1 no valid recipients"}},
			kind:     KindMessageRefused,
			message:  "failed to start SMTP data transfer",
			smtpCode: 554,
		},
		{
			name:     "message refused after transfer",
			server:   fakeSMTPServer{reject: map[string]string{".": "552 5.3.4 message too big"}},
			kind:     KindMessageRefused,
			message:  "failed to finish SMTP data transfer",
			smtpCode: 552,
		},
		{
			name:     "temporary refusal keeps its 4xx code",
			server:   fakeSMTPServer{reject: map[string]string{"RCPT": "451 4.7.1 greylisted, try again later"}},
			kind:     KindRecipientRefused,
			message:  "failed to set SMTP recipient",
			smtpCode: 451,
		},
		{
			name:     "QUIT refused",
			server:   fakeSMTPServer{reject: map[string]string{"QUIT": "421 4.3.0 closing"}},
			kind:     KindProtocol,
			message:  "failed to close SMTP session",
			smtpCode: 421,
		},
		{
			name:    "dial timeout",
			conf:    MailerSMTPConf{DialContext: blockUntilDone, DialTimeout: 50 * time.Millisecond},
			kind:    KindTimeout,
			message: "failed to connect to SMTP server",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			server := newFakeSMTPServer(t, tc.server)

			conf := tc.conf
			conf.SMTPHost = server.host()
			conf.SMTPPort = server.port()
			m, err := NewMailerSMTP(conf)
			if err != nil {
				t.Fatalf("NewMailerSMTP: %v", err)
			}

			err = m.Send(context.Background(), testMailContent(t))
			assertKind(t, err, tc.kind, tc.message, tc.smtpCode, 0)
		})
	}
}

// Credentials over an unencrypted connection to a remote host are never sent:
// that is a TLS problem, not rejected credentials.
func TestMailerSMTP_ErrorKindUnencryptedAuth(t *testing.T) {
	server := newFakeSMTPServer(t, fakeSMTPServer{offerAuth: true})
	addr := net.JoinHostPort(server.host(), fmt.Sprint(server.port()))

	m, err := NewMailerSMTP(MailerSMTPConf{
		SMTPHost: "smtp.example.com",
		SMTPPort: 587,
		Username: "user",
		Password: "secret",
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, addr)
		},
	})
	if err != nil {
		t.Fatalf("NewMailerSMTP: %v", err)
	}

	err = m.Send(context.Background(), testMailContent(t))
	assertKind(t, err, KindTLSUnavailable, "failed to authenticate with SMTP server", 0, 0)
}

// A context canceled while dialing is KindCanceled; one already canceled
// before Send is returned bare, as before, and KindOf still classifies it.
func TestMailerSMTP_ErrorKindCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	m, err := NewMailerSMTP(MailerSMTPConf{
		SMTPHost: "smtp.example.com",
		SMTPPort: 587,
		DialContext: func(dialCtx context.Context, _, _ string) (net.Conn, error) {
			cancel()
			<-dialCtx.Done()
			return nil, dialCtx.Err()
		},
	})
	if err != nil {
		t.Fatalf("NewMailerSMTP: %v", err)
	}

	err = m.Send(ctx, testMailContent(t))
	assertKind(t, err, KindCanceled, "failed to connect to SMTP server", 0, 0)

	// ctx is now canceled: Send returns the context error itself.
	err = m.Send(ctx, testMailContent(t))
	if err != context.Canceled { //nolint:errorlint // the bare error is the backwards-compatible contract.
		t.Errorf("Send with a canceled context = %v, want context.Canceled itself", err)
	}
	if got := KindOf(err); got != KindCanceled {
		t.Errorf("KindOf(context.Canceled) = %q, want %q", got, KindCanceled)
	}
}

func TestMailerMailgun_ErrorKinds(t *testing.T) {
	t.Run("HTTP status", func(t *testing.T) {
		for _, status := range []int{http.StatusBadRequest, http.StatusUnauthorized, http.StatusTooManyRequests, http.StatusInternalServerError} {
			t.Run(fmt.Sprint(status), func(t *testing.T) {
				srv, _ := mailgunServer(t, status, `{"message":"no"}`)
				err := newTestMailgun(t, srv, "key").Send(t.Context(), testMailContent(t))
				assertKind(t, err, KindHTTPStatus, fmt.Sprintf("Mailgun returned %d: {\"message\":\"no\"}", status), 0, status)
			})
		}
	})

	t.Run("connect", func(t *testing.T) {
		srv, _ := mailgunServer(t, http.StatusOK, `{}`)
		m := newTestMailgun(t, srv, "key")
		srv.Close()

		err := m.Send(t.Context(), testMailContent(t))
		assertKind(t, err, KindConnect, "failed to send the message to "+m.apiURL, 0, 0)
	})

	t.Run("client timeout", func(t *testing.T) {
		release := make(chan struct{})
		srv := httptest.NewTLSServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-release:
			}
		}))
		t.Cleanup(srv.Close)
		t.Cleanup(func() { close(release) }) // runs first, so Close does not wait on the handler.

		client := srv.Client()
		client.Timeout = 50 * time.Millisecond
		m, err := NewMailerMailgun(MailerMailgunConf{APIURL: srv.URL + "/v3/mg.example.com/messages", APIKey: "key", HTTPClient: client})
		if err != nil {
			t.Fatalf("NewMailerMailgun: %v", err)
		}

		err = m.Send(t.Context(), testMailContent(t))
		assertKind(t, err, KindTimeout, "failed to send the message to "+m.apiURL, 0, 0)
	})

	t.Run("canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		release := make(chan struct{})
		srv := httptest.NewTLSServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			cancel()
			select {
			case <-r.Context().Done():
			case <-release:
			}
		}))
		t.Cleanup(srv.Close)
		t.Cleanup(func() { close(release) }) // runs first, so Close does not wait on the handler.

		m := newTestMailgun(t, srv, "key")
		err := m.Send(ctx, testMailContent(t))
		assertKind(t, err, KindCanceled, "failed to send the message to "+m.apiURL, 0, 0)
	})
}

func TestErrorKinds_ConfigurationContentAndInternal(t *testing.T) {
	_, err := NewMailerSMTP(MailerSMTPConf{SMTPHost: "", SMTPPort: 25})
	assertKind(t, err, KindInvalidConfig, "", 0, 0)

	_, err = NewMailerSMTP(MailerSMTPConf{SMTPHost: "smtp.example.com", SMTPPort: 0})
	assertKind(t, err, KindInvalidConfig, "", 0, 0)

	_, err = NewMailerMailgun(MailerMailgunConf{APIURL: "http://api.mailgun.net/v3/d/messages", APIKey: "k"})
	assertKind(t, err, KindInvalidConfig, "", 0, 0)

	_, err = NewMailContentBuilder().Build()
	assertKind(t, err, KindInvalidContent, "", 0, 0)

	_, err = htmlBuilder().WithHeader("Bcc", "x@example.com").Build()
	assertKind(t, err, KindInvalidContent, "", 0, 0)

	_, err = htmlBuilder().WithReplyTo("Support", "").Build()
	assertKind(t, err, KindInvalidContent, "", 0, 0)

	content, err := htmlBuilder().WithTextBody("COLLIDE").Build()
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	_, err = renderMessage(content, func() string { return "COLLIDE" })
	assertKind(t, err, KindInternal, "failed to find a multipart boundary absent from the message body", 0, 0)
}

func TestKindOf(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want ErrorKind
	}{
		{name: "nil", err: nil, want: KindUnknown},
		{name: "foreign error", err: errors.New("boom"), want: KindUnknown},
		{name: "bare canceled", err: context.Canceled, want: KindCanceled},
		{name: "bare deadline", err: context.DeadlineExceeded, want: KindTimeout},
		{name: "wrapped MailerError", err: fmt.Errorf("sending: %w", &MailerError{Kind: KindAuth, Message: "x"}), want: KindAuth},
		{name: "MailerError without a kind", err: &MailerError{Message: "x"}, want: KindUnknown},
		{name: "MailerError without a kind wrapping a deadline", err: &MailerError{Message: "x", Err: context.DeadlineExceeded}, want: KindTimeout},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := KindOf(tc.err); got != tc.want {
				t.Errorf("KindOf() = %q, want %q", got, tc.want)
			}
		})
	}

	// KindUnknown never matches, even a MailerError without a kind.
	if errors.Is(&MailerError{Message: "x"}, KindUnknown) {
		t.Error("errors.Is(err, KindUnknown) = true")
	}
	if KindAuth.Error() != "auth" || KindAuth.String() != "auth" {
		t.Errorf("KindAuth renders as %q / %q, want \"auth\"", KindAuth.Error(), KindAuth.String())
	}
}
