package mailer

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// recordingDialer dials with a net.Dialer and records each call.
type recordingDialer struct {
	mu        sync.Mutex
	calls     []string
	deadlines []time.Time
}

func (d *recordingDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	deadline, _ := ctx.Deadline()

	d.mu.Lock()
	d.calls = append(d.calls, network+" "+address)
	d.deadlines = append(d.deadlines, deadline)
	d.mu.Unlock()

	var nd net.Dialer
	return nd.DialContext(ctx, network, address)
}

// The hook opens every connection: plain, STARTTLS (upgraded in place) and
// implicit TLS (handshake on the returned connection).
func TestMailerSMTP_DialContextIsUsed(t *testing.T) {
	tests := []struct {
		name    string
		server  fakeSMTPServer
		conf    MailerSMTPConf
		wantTLS bool
	}{
		{name: "plain", server: fakeSMTPServer{}},
		{
			name:    "STARTTLS",
			server:  fakeSMTPServer{offerTLS: true, offerAuth: true},
			conf:    MailerSMTPConf{Username: "user", Password: "secret", RequireTLS: true, TLSConfig: &tls.Config{InsecureSkipVerify: true}},
			wantTLS: true,
		},
		{
			name:    "implicit TLS",
			server:  fakeSMTPServer{implicit: true, offerAuth: true},
			conf:    MailerSMTPConf{Username: "user", Password: "secret", ImplicitTLS: true, TLSConfig: &tls.Config{InsecureSkipVerify: true}},
			wantTLS: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			server := newFakeSMTPServer(t, tc.server)
			dialer := &recordingDialer{}

			conf := tc.conf
			conf.SMTPHost = server.host()
			conf.SMTPPort = server.port()
			conf.DialTimeout = 3 * time.Second
			conf.DialContext = dialer.DialContext

			m, err := NewMailerSMTP(conf)
			if err != nil {
				t.Fatalf("NewMailerSMTP: %v", err)
			}

			start := time.Now()
			if err := m.Send(context.Background(), testMailContent(t)); err != nil {
				t.Fatalf("Send: %v", err)
			}

			rec := waitForMail(t, server)
			if rec.usedTLS != tc.wantTLS {
				t.Errorf("usedTLS = %v, want %v", rec.usedTLS, tc.wantTLS)
			}

			dialer.mu.Lock()
			defer dialer.mu.Unlock()

			want := "tcp " + net.JoinHostPort(server.host(), strconv.Itoa(server.port()))
			if len(dialer.calls) != 1 || dialer.calls[0] != want {
				t.Fatalf("DialContext calls = %q, want [%q]", dialer.calls, want)
			}

			// DialTimeout bounds the hook through its context.
			deadline := dialer.deadlines[0]
			if deadline.IsZero() || deadline.Before(start) || deadline.After(start.Add(conf.DialTimeout+time.Second)) {
				t.Errorf("dial context deadline = %v, want about %v after %v", deadline, conf.DialTimeout, start)
			}
		})
	}
}

// A hook that refuses the address fails Send with its error, and nothing
// reaches the server.
func TestMailerSMTP_DialContextRefusal(t *testing.T) {
	errRefused := errors.New("address refused by policy")

	// A net.Dialer whose Control refuses loopback, as a caller would use to
	// keep a configurable SMTP host off private networks.
	refuseLoopback := (&net.Dialer{
		Control: func(_, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			if ip := net.ParseIP(host); ip != nil && (ip.IsLoopback() || ip.IsPrivate()) {
				return errRefused
			}
			return nil
		},
	}).DialContext

	tests := []struct {
		name string
		dial func(ctx context.Context, network, address string) (net.Conn, error)
	}{
		{name: "hook returns an error", dial: func(context.Context, string, string) (net.Conn, error) { return nil, errRefused }},
		{name: "net.Dialer Control refuses loopback", dial: refuseLoopback},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			server := newFakeSMTPServer(t, fakeSMTPServer{})

			m, err := NewMailerSMTP(MailerSMTPConf{SMTPHost: server.host(), SMTPPort: server.port(), DialContext: tc.dial})
			if err != nil {
				t.Fatalf("NewMailerSMTP: %v", err)
			}

			err = m.Send(context.Background(), testMailContent(t))
			if !errors.Is(err, errRefused) {
				t.Fatalf("Send error = %v, want it to wrap %v", err, errRefused)
			}
			var mailerErr *MailerError
			if !errors.As(err, &mailerErr) || mailerErr.Message != "failed to connect to SMTP server" {
				t.Errorf("Send error = %#v, want a *MailerError for the failed connection", err)
			}

			select {
			case rec := <-server.received:
				t.Errorf("server received mail despite the refusal: %+v", rec)
			case <-time.After(100 * time.Millisecond):
			}
		})
	}
}

// A hook that returns neither a connection nor an error is reported, not
// dereferenced.
func TestMailerSMTP_DialContextWithoutConnection(t *testing.T) {
	m, err := NewMailerSMTP(MailerSMTPConf{
		SMTPHost:    "smtp.example.com",
		SMTPPort:    587,
		DialContext: func(context.Context, string, string) (net.Conn, error) { return nil, nil },
	})
	if err != nil {
		t.Fatalf("NewMailerSMTP: %v", err)
	}

	err = m.Send(context.Background(), testMailContent(t))
	var mailerErr *MailerError
	if !errors.As(err, &mailerErr) || !strings.Contains(mailerErr.Message, "returned no connection") {
		t.Fatalf("Send error = %v, want a *MailerError about the missing connection", err)
	}
}

// The hook gets a host:port it can split, also for an IPv6 literal.
func TestMailerSMTP_DialContextAddress(t *testing.T) {
	for host, want := range map[string]string{
		"smtp.example.com": "smtp.example.com:587",
		"192.0.2.10":       "192.0.2.10:587",
		"2001:db8::1":      "[2001:db8::1]:587",
		"[2001:db8::1]":    "[2001:db8::1]:587",
	} {
		t.Run(host, func(t *testing.T) {
			var got string
			m, err := NewMailerSMTP(MailerSMTPConf{
				SMTPHost: host,
				SMTPPort: 587,
				DialContext: func(_ context.Context, _, address string) (net.Conn, error) {
					got = address
					return nil, errors.New("not dialing")
				},
			})
			if err != nil {
				t.Fatalf("NewMailerSMTP: %v", err)
			}

			_ = m.Send(context.Background(), testMailContent(t))
			if got != want {
				t.Errorf("address = %q, want %q", got, want)
			}
		})
	}
}
