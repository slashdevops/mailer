package mailer

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/smtp"
	"net/textproto"
	"strconv"
	"strings"
	"time"
)

// SMTP validation bounds and defaults.
const (
	ValidMinSMTPHostLength = 1
	ValidMaxSMTPHostLength = 255
	ValidMinSMTPPort       = 1
	ValidMaxSMTPPort       = 65535
	ValidMinUsernameLength = 0
	ValidMaxUsernameLength = 255
	ValidMinPasswordLength = 0
	ValidMaxPasswordLength = 255

	// DefaultSMTPDialTimeout is used when MailerSMTPConf.DialTimeout is zero.
	DefaultSMTPDialTimeout = 10 * time.Second
	// DefaultSMTPLocalName is the HELO/EHLO name used when none is configured.
	DefaultSMTPLocalName = "localhost"
	// implicitTLSPort is the well-known port that expects TLS from the first byte.
	implicitTLSPort = 465
	// maxBoundaryAttempts bounds how many boundaries are drawn before giving up
	// on one that does not occur in the encoded parts.
	maxBoundaryAttempts = 8
)

// MailerSMTPConf configures the SMTP transport.
type MailerSMTPConf struct {
	// SMTPHost is the mail server host name. It is also used as the TLS server
	// name for certificate verification.
	SMTPHost string
	// SMTPPort is the mail server port (1-65535). Port 465 uses implicit TLS;
	// other ports negotiate STARTTLS opportunistically (see RequireTLS).
	SMTPPort int
	// ImplicitTLS forces a TLS handshake immediately after connecting, before any
	// SMTP command (SMTPS). It is implied for port 465.
	ImplicitTLS bool
	// Username and Password are the credentials for PLAIN authentication. Leave
	// both empty to send without authentication.
	Username string
	Password string

	// DialTimeout bounds the TCP connection setup, with the default dialer or
	// DialContext. Defaults to DefaultSMTPDialTimeout.
	DialTimeout time.Duration
	// DialContext, when set, opens the TCP connection instead of the default
	// net.Dialer. It receives network "tcp" and address "SMTPHost:SMTPPort",
	// and a context bounded by DialTimeout. Every connection goes through it:
	// implicit TLS runs its handshake on the returned connection and STARTTLS
	// upgrades it, and the TLS server name stays SMTPHost. Use it to refuse
	// private or loopback addresses (a net.Dialer with a Control function), to
	// go through a proxy, or to dial in tests. Optional: nil keeps the default
	// dialer.
	DialContext func(ctx context.Context, network, address string) (net.Conn, error)
	// LocalName is the name announced in the EHLO/HELO command. Defaults to
	// DefaultSMTPLocalName.
	LocalName string
	// RequireTLS makes delivery fail if the connection cannot be secured with
	// TLS (implicit TLS or STARTTLS). Recommended for production.
	RequireTLS bool
	// TLSConfig is an optional custom TLS configuration. When nil a default
	// config verifying the server against SMTPHost is used.
	TLSConfig *tls.Config
}

// MailerSMTP is an SMTP implementation of MailerService.
type MailerSMTP struct {
	smtpHost    string
	smtpPort    int
	username    string
	password    string
	dialTimeout time.Duration
	dialContext func(ctx context.Context, network, address string) (net.Conn, error)
	localName   string
	requireTLS  bool
	implicitTLS bool
	tlsConfig   *tls.Config
}

// NewMailerSMTP validates the configuration and returns an SMTP transport.
func NewMailerSMTP(conf MailerSMTPConf) (*MailerSMTP, error) {
	if l := len(conf.SMTPHost); l < ValidMinSMTPHostLength || l > ValidMaxSMTPHostLength {
		return nil, &MailerError{Kind: KindInvalidConfig, Message: fmt.Sprintf("SMTPHost must be between %d and %d characters", ValidMinSMTPHostLength, ValidMaxSMTPHostLength)}
	}

	if conf.SMTPPort < ValidMinSMTPPort || conf.SMTPPort > ValidMaxSMTPPort {
		return nil, &MailerError{Kind: KindInvalidConfig, Message: fmt.Sprintf("SMTPPort must be between %d and %d", ValidMinSMTPPort, ValidMaxSMTPPort)}
	}

	if l := len(conf.Username); l > ValidMaxUsernameLength {
		return nil, &MailerError{Kind: KindInvalidConfig, Message: fmt.Sprintf("Username must be at most %d characters", ValidMaxUsernameLength)}
	}

	if l := len(conf.Password); l > ValidMaxPasswordLength {
		return nil, &MailerError{Kind: KindInvalidConfig, Message: fmt.Sprintf("Password must be at most %d characters", ValidMaxPasswordLength)}
	}

	dialTimeout := conf.DialTimeout
	if dialTimeout <= 0 {
		dialTimeout = DefaultSMTPDialTimeout
	}

	localName := conf.LocalName
	if localName == "" {
		localName = DefaultSMTPLocalName
	}

	return &MailerSMTP{
		smtpHost:    conf.SMTPHost,
		smtpPort:    conf.SMTPPort,
		username:    conf.Username,
		password:    conf.Password,
		dialTimeout: dialTimeout,
		dialContext: conf.DialContext,
		localName:   localName,
		requireTLS:  conf.RequireTLS,
		implicitTLS: conf.ImplicitTLS || conf.SMTPPort == implicitTLSPort,
		tlsConfig:   conf.TLSConfig,
	}, nil
}

// Send delivers a single message. It honours the context for connection setup
// and returns a *MailerError wrapping the underlying failure.
func (m *MailerSMTP) Send(ctx context.Context, content MailContent) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	client, err := m.dial(ctx)
	if err != nil {
		return err
	}
	defer client.Close()

	if err := client.Hello(m.localName); err != nil {
		return smtpError(KindProtocol, "failed to send SMTP EHLO", err)
	}

	if err := m.maybeStartTLS(client); err != nil {
		return err
	}

	if m.username != "" || m.password != "" {
		auth := smtp.PlainAuth("", m.username, m.password, m.smtpHost)
		if err := client.Auth(auth); err != nil {
			return authError(client, m.smtpHost, err)
		}
	}

	if err := client.Mail(content.fromAddress); err != nil {
		return smtpError(KindSenderRefused, "failed to set SMTP sender", err)
	}
	if err := client.Rcpt(content.toAddress); err != nil {
		return smtpError(KindRecipientRefused, "failed to set SMTP recipient", err)
	}

	msg, err := buildMessage(content)
	if err != nil {
		return err
	}

	writer, err := client.Data()
	if err != nil {
		return smtpError(KindMessageRefused, "failed to start SMTP data transfer", err)
	}
	if _, err := writer.Write(msg); err != nil {
		return smtpError(KindMessageRefused, "failed to write SMTP message", err)
	}
	if err := writer.Close(); err != nil {
		return smtpError(KindMessageRefused, "failed to finish SMTP data transfer", err)
	}
	if err := client.Quit(); err != nil {
		return smtpError(KindProtocol, "failed to close SMTP session", err)
	}

	return nil
}

// dial establishes the transport connection and wraps it in an smtp.Client,
// using implicit TLS on port 465 and a plain TCP connection otherwise.
func (m *MailerSMTP) dial(ctx context.Context) (*smtp.Client, error) {
	conn, err := m.dialTCP(ctx)
	if err != nil {
		return nil, err
	}

	if m.implicitTLS {
		tlsConn := tls.Client(conn, m.tlsClientConfig())
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			conn.Close()
			return nil, smtpError(KindTLS, "failed TLS handshake with SMTP server", err)
		}
		conn = tlsConn
	}

	client, err := smtp.NewClient(conn, m.smtpHost)
	if err != nil {
		conn.Close()
		return nil, smtpError(KindConnect, "failed to initialize SMTP client", err)
	}
	return client, nil
}

// maybeStartTLS upgrades the connection with STARTTLS when the server advertises
// it. When RequireTLS is set and the connection is not (or cannot be) secured,
// it returns an error rather than sending credentials in the clear.
func (m *MailerSMTP) maybeStartTLS(client *smtp.Client) error {
	if _, isTLS := client.TLSConnectionState(); isTLS {
		return nil // already secured (implicit TLS on 465).
	}

	if ok, _ := client.Extension("STARTTLS"); ok {
		if err := client.StartTLS(m.tlsClientConfig()); err != nil {
			return smtpError(KindTLS, "failed to start TLS with SMTP server", err)
		}
		return nil
	}

	if m.requireTLS {
		return &MailerError{Kind: KindTLSUnavailable, Message: "SMTP server does not support STARTTLS but RequireTLS is set"}
	}
	return nil
}

// dialTCP opens the TCP connection with DialContext when one is configured and
// with a net.Dialer otherwise, bounded by the dial timeout in both cases.
func (m *MailerSMTP) dialTCP(ctx context.Context) (net.Conn, error) {
	// JoinHostPort adds brackets to an IPv6 literal; strip the ones a caller
	// may already have written ("[2001:db8::1]"), which dialed before too.
	host := m.smtpHost
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	addr := net.JoinHostPort(host, strconv.Itoa(m.smtpPort))

	if m.dialContext == nil {
		dialer := &net.Dialer{Timeout: m.dialTimeout}
		conn, err := dialer.DialContext(ctx, "tcp", addr)
		if err != nil {
			return nil, smtpError(KindConnect, "failed to connect to SMTP server", err)
		}
		return conn, nil
	}

	// As with net.Dialer, the timeout covers connecting only; a connection
	// already established is not affected when dialCtx ends.
	dialCtx, cancel := context.WithTimeout(ctx, m.dialTimeout)
	defer cancel()

	conn, err := m.dialContext(dialCtx, "tcp", addr)
	if err != nil {
		return nil, smtpError(KindConnect, "failed to connect to SMTP server", err)
	}
	if conn == nil {
		return nil, &MailerError{Kind: KindConnect, Message: "failed to connect to SMTP server: DialContext returned no connection"}
	}
	return conn, nil
}

// smtpError builds the MailerError for a failed SMTP step: kind unless the
// cause is a timeout or a canceled context, and the server's reply code when
// it answered with an error.
func smtpError(kind ErrorKind, message string, err error) *MailerError {
	e := &MailerError{Kind: classify(kind, err), Message: message, Err: err}
	var reply *textproto.Error
	if errors.As(err, &reply) {
		e.SMTPCode = reply.Code
	}
	return e
}

// authError builds the MailerError for a failed AUTH. smtp.PlainAuth refuses,
// without sending anything, to put credentials on an unencrypted connection to
// a host other than localhost; that is a TLS problem, not rejected
// credentials, so it is KindTLSUnavailable.
func authError(client *smtp.Client, host string, err error) *MailerError {
	e := smtpError(KindAuth, "failed to authenticate with SMTP server", err)
	if _, isTLS := client.TLSConnectionState(); e.Kind == KindAuth && e.SMTPCode == 0 && !isTLS && !isLocalhost(host) {
		e.Kind = KindTLSUnavailable
	}
	return e
}

// isLocalhost mirrors the hosts net/smtp's PlainAuth accepts without TLS.
func isLocalhost(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

func (m *MailerSMTP) tlsClientConfig() *tls.Config {
	if m.tlsConfig != nil {
		return m.tlsConfig.Clone()
	}
	return &tls.Config{ServerName: m.smtpHost, MinVersion: tls.VersionTLS12}
}

// buildMessage renders RFC 5322 headers and body using CRLF line endings.
func buildMessage(content MailContent) ([]byte, error) {
	return renderMessage(content, randomBoundary)
}

// renderMessage renders the message, drawing a multipart boundary from
// newBoundary when the message has a text alternative.
//
// A single-body message is rendered exactly as before custom headers and the
// text alternative existed: the body as is, with LF turned into CRLF. With a
// text alternative it is multipart/alternative, the text part first and the
// HTML part last (the last part is the one a client prefers), each UTF-8 and
// quoted-printable so long lines and non-ASCII text survive any relay.
func renderMessage(content MailContent, newBoundary func() string) ([]byte, error) {
	var b strings.Builder
	writeHeader(&b, "From", fmt.Sprintf("%s <%s>", content.fromName, content.fromAddress))
	writeHeader(&b, "To", fmt.Sprintf("%s <%s>", content.toName, content.toAddress))
	if replyTo := formatReplyTo(content); replyTo != "" {
		writeHeader(&b, "Reply-To", replyTo)
	}
	writeHeader(&b, "Subject", content.subject)
	b.WriteString(content.headers)
	writeHeader(&b, "MIME-Version", "1.0")

	if content.textBody == "" {
		writeHeader(&b, "Content-Type", content.mimeType.String()+"; charset=UTF-8")
		b.WriteString("\r\n")
		b.WriteString(strings.ReplaceAll(content.body, "\n", "\r\n"))
		return []byte(b.String()), nil
	}

	parts := []struct{ mimeType, encoded string }{
		{MimeTypeTextPlain.String(), encodeQuotedPrintable(content.textBody)},
		{MimeTypeTextHTML.String(), encodeQuotedPrintable(content.body)},
	}

	boundary, err := pickBoundary(newBoundary, parts[0].encoded, parts[1].encoded)
	if err != nil {
		return nil, err
	}

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if err := mw.SetBoundary(boundary); err != nil {
		return nil, &MailerError{Kind: KindInternal, Message: "invalid multipart boundary", Err: err}
	}

	for _, p := range parts {
		h := textproto.MIMEHeader{}
		h.Set("Content-Type", p.mimeType+"; charset=UTF-8")
		h.Set("Content-Transfer-Encoding", "quoted-printable")

		// Writes go to a bytes.Buffer, which never fails.
		w, _ := mw.CreatePart(h)
		_, _ = w.Write([]byte(p.encoded))
	}
	_ = mw.Close()

	writeHeader(&b, "Content-Type", mime.FormatMediaType("multipart/alternative", map[string]string{"boundary": boundary}))
	b.WriteString("\r\n")
	b.WriteString(body.String())
	return []byte(b.String()), nil
}

// pickBoundary draws boundaries until one occurs in none of the encoded parts.
func pickBoundary(newBoundary func() string, encodedParts ...string) (string, error) {
	for range maxBoundaryAttempts {
		boundary := newBoundary()
		clash := false
		for _, p := range encodedParts {
			if strings.Contains(p, boundary) {
				clash = true
				break
			}
		}
		if !clash {
			return boundary, nil
		}
	}

	return "", &MailerError{Kind: KindInternal, Message: "failed to find a multipart boundary absent from the message body"}
}

// randomBoundary returns a boundary that starts with "=_". Quoted-printable
// output never contains "=_" (an "=" is always followed by two hex digits or a
// line break), so the boundary cannot occur in a quoted-printable part; the
// random tail makes it unpredictable as well.
func randomBoundary() string {
	var buf [24]byte
	_, _ = rand.Read(buf[:]) // crypto/rand.Read never returns an error.
	return "=_" + hex.EncodeToString(buf[:])
}

// encodeQuotedPrintable encodes s as quoted-printable with CRLF line endings
// and lines of at most 76 characters.
func encodeQuotedPrintable(s string) string {
	var buf bytes.Buffer
	w := quotedprintable.NewWriter(&buf)
	_, _ = w.Write([]byte(s)) // writes to a bytes.Buffer never fail.
	_ = w.Close()
	return buf.String()
}

func writeHeader(b *strings.Builder, key, value string) {
	b.WriteString(key)
	b.WriteString(": ")
	b.WriteString(value)
	b.WriteString("\r\n")
}
