package mailer

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Resend validation bounds and defaults.
const (
	// DefaultResendAPIURL is Resend's send-email endpoint. Resend has one API
	// host for every region; the region belongs to the sending domain.
	DefaultResendAPIURL = "https://api.resend.com/emails"

	// DefaultResendUserAgent is the User-Agent sent when
	// MailerResendConf.UserAgent is empty. Resend refuses a request without
	// one with 403.
	DefaultResendUserAgent = "github.com/slashdevops/mailer"

	ValidMinResendAPIKeyLength = 1
	ValidMaxResendAPIKeyLength = 512

	// ValidMaxResendUserAgentLength bounds MailerResendConf.UserAgent.
	ValidMaxResendUserAgentLength = 256

	// ValidMinIdempotencyKeyLength and ValidMaxIdempotencyKeyLength bound the
	// key WithIdempotencyKey carries, as Resend does.
	ValidMinIdempotencyKeyLength = 1
	ValidMaxIdempotencyKeyLength = 256

	// DefaultResendTimeout bounds one request when MailerResendConf.HTTPClient
	// is nil and the package builds its own client.
	DefaultResendTimeout = 30 * time.Second

	// maxResendErrorBody bounds how much of a failed response is read.
	maxResendErrorBody = 4 << 10

	// maxResendErrorName bounds the error name kept in
	// MailerError.ProviderCode.
	maxResendErrorName = 64
)

// MailerResendConf configures the Resend transport.
type MailerResendConf struct {
	// APIURL is the send-email endpoint. Optional: empty means
	// DefaultResendAPIURL. It must use https.
	APIURL string

	// APIKey is the API key (re_...), sent as a bearer token. A sending-access
	// key is enough.
	APIKey string

	// UserAgent identifies the caller, such as "billing-service/1.4.0".
	// Optional: empty means DefaultResendUserAgent.
	UserAgent string

	// HTTPClient sends the request. Optional: when nil a client with
	// DefaultResendTimeout is built.
	HTTPClient *http.Client
}

// MailerResend is a Resend HTTP API implementation of MailerService.
//
// # The wire format
//
// Resend's send-email endpoint takes a JSON object: from, to, subject, html
// or text (chosen from the MailContent MIME type), text beside html when the
// message has a text alternative (MailContent.TextBody), reply_to, and the
// custom headers (MailContent.Headers) as a headers object. Authentication is
// a bearer token, and every request carries a User-Agent, which Resend
// requires.
//
// An HTML message without a text alternative sends no text field, so Resend
// derives one from the HTML.
//
// # Idempotency
//
// A context from WithIdempotencyKey sends its key as the Idempotency-Key
// header. Resend then delivers the message once for every request with that
// key in the next 24 hours, so a retry after a timeout cannot send it twice.
//
// # Errors
//
// A non-2xx answer is a *MailerError of KindHTTPStatus, with the status in
// StatusCode and the error name Resend gives (such as "validation_error" or
// "rate_limit_exceeded") in ProviderCode. Resend's message text is left out,
// because it can quote an address.
//
// # Addresses
//
// from is "Name <address>", the form Resend documents for it. to and
// reply_to carry the bare address, the only form Resend documents for them,
// so MailContent.ToName and MailContent.ReplyToName are not sent.
type MailerResend struct {
	apiURL    string
	apiKey    string
	userAgent string
	client    *http.Client
}

// Ensure MailerResend satisfies the transport interface.
var _ MailerService = (*MailerResend)(nil)

// NewMailerResend validates the configuration and returns a Resend transport.
// Configuration errors are returned here rather than on the first Send.
func NewMailerResend(conf MailerResendConf) (*MailerResend, error) {
	apiURL := conf.APIURL
	if strings.TrimSpace(apiURL) == "" {
		apiURL = DefaultResendAPIURL
	}

	parsed, err := url.Parse(apiURL)
	if err != nil {
		return nil, &MailerError{Kind: KindInvalidConfig, Message: fmt.Sprintf("APIURL %q is not a valid URL", apiURL), Err: err}
	}

	if parsed.Host == "" {
		return nil, &MailerError{Kind: KindInvalidConfig, Message: fmt.Sprintf("APIURL %q must be absolute, with a scheme and host", apiURL)}
	}

	if parsed.Scheme != "https" {
		// The API key travels as a bearer token on every send.
		return nil, &MailerError{Kind: KindInvalidConfig, Message: fmt.Sprintf("APIURL must use https, got %q", parsed.Scheme)}
	}

	if l := len(conf.APIKey); l < ValidMinResendAPIKeyLength || l > ValidMaxResendAPIKeyLength {
		return nil, &MailerError{Kind: KindInvalidConfig, Message: fmt.Sprintf("APIKey must be between %d and %d characters", ValidMinResendAPIKeyLength, ValidMaxResendAPIKeyLength)}
	}

	if !isPrintableASCII(conf.APIKey) {
		return nil, &MailerError{Kind: KindInvalidConfig, Message: "APIKey must be printable ASCII"}
	}

	userAgent := conf.UserAgent
	if userAgent == "" {
		userAgent = DefaultResendUserAgent
	}

	if len(userAgent) > ValidMaxResendUserAgentLength || !isPrintableASCII(userAgent) {
		return nil, &MailerError{Kind: KindInvalidConfig, Message: fmt.Sprintf("UserAgent must be printable ASCII of at most %d characters", ValidMaxResendUserAgentLength)}
	}

	client := conf.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: DefaultResendTimeout}
	}

	return &MailerResend{apiURL: apiURL, apiKey: conf.APIKey, userAgent: userAgent, client: client}, nil
}

// resendEmail is the send-email request body.
type resendEmail struct {
	Headers map[string]string `json:"headers,omitempty"`
	From    string            `json:"from"`
	Subject string            `json:"subject"`
	HTML    string            `json:"html,omitempty"`
	Text    string            `json:"text,omitempty"`
	ReplyTo string            `json:"reply_to,omitempty"`
	To      []string          `json:"to"`
}

// resendError is the body of a failed request.
type resendError struct {
	Name string `json:"name"`
}

// Send delivers a single message through the Resend API. It honours the
// context and returns a *MailerError wrapping the underlying failure.
func (m *MailerResend) Send(ctx context.Context, content MailContent) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	key, hasKey := IdempotencyKeyFrom(ctx)
	if hasKey {
		if err := validateIdempotencyKey(key); err != nil {
			return err
		}
	}

	// Resend documents the "Name <address>" form for from only, so to and
	// reply_to carry the bare address: the documented form cannot be refused.
	email := resendEmail{
		From:    formatAPIAddress(content.FromName(), content.FromAddress()),
		To:      []string{content.ToAddress()},
		Subject: content.Subject(),
		ReplyTo: content.ReplyToAddress(),
	}

	// html and text are different fields: the body under the wrong one shows
	// the markup as source.
	if content.MimeType() == MimeTypeTextHTML {
		email.HTML = content.Body()
	} else {
		email.Text = content.Body()
	}

	// Build guarantees a text alternative only accompanies an HTML body.
	if text := content.TextBody(); text != "" {
		email.Text = text
	}

	// Build refuses duplicate names in any letter case, so a map loses none.
	if headers := content.Headers(); len(headers) > 0 {
		email.Headers = make(map[string]string, len(headers))
		for _, h := range headers {
			email.Headers[h.Name] = h.Value
		}
	}

	payload, err := json.Marshal(email)
	if err != nil {
		return &MailerError{Kind: KindInternal, Message: "failed to encode the Resend request", Err: err}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.apiURL, bytes.NewReader(payload))
	if err != nil {
		return &MailerError{Kind: KindInternal, Message: "failed to build the Resend request", Err: err}
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+m.apiKey)
	req.Header.Set("User-Agent", m.userAgent)
	if hasKey {
		req.Header.Set("Idempotency-Key", key)
	}

	resp, err := m.client.Do(req)
	if err != nil {
		// The URL is configuration and safe to name; the key never appears in
		// an error.
		return &MailerError{Kind: classify(KindConnect, err), Message: fmt.Sprintf("failed to send the message to %s", m.apiURL), Err: err}
	}

	defer func() { _ = resp.Body.Close() }()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxResendErrorBody))

	if resp.StatusCode >= http.StatusOK && resp.StatusCode < http.StatusMultipleChoices {
		return nil
	}

	// Resend answers {"statusCode":403,"name":"validation_error","message":...}.
	// Only the name is kept: the message can quote an address, and an error is
	// the one thing sure to reach a log.
	var apiErr resendError
	_ = json.Unmarshal(body, &apiErr)

	name := apiErr.Name
	if len(name) > maxResendErrorName || !isPrintableASCII(name) {
		name = ""
	}

	msg := fmt.Sprintf("Resend returned %d", resp.StatusCode)
	if name != "" {
		msg += " (" + name + ")"
	}

	return &MailerError{
		Kind:         KindHTTPStatus,
		StatusCode:   resp.StatusCode,
		ProviderCode: name,
		Message:      msg,
	}
}

// idempotencyKey is the context key of WithIdempotencyKey.
type idempotencyKey struct{}

// WithIdempotencyKey returns a context whose sends carry key as an
// idempotency key. A transport whose provider supports one sends it
// (MailerResend, as the Idempotency-Key header); the others ignore it.
//
// Use a key that names the message, such as its outbox row's id, so a retry
// of the same message reuses it. MailerResend refuses a key that is not
// printable ASCII of ValidMinIdempotencyKeyLength to
// ValidMaxIdempotencyKeyLength characters with KindInvalidContent.
func WithIdempotencyKey(ctx context.Context, key string) context.Context {
	return context.WithValue(ctx, idempotencyKey{}, key)
}

// IdempotencyKeyFrom returns the key WithIdempotencyKey put in ctx, and
// whether there is one.
func IdempotencyKeyFrom(ctx context.Context) (string, bool) {
	key, ok := ctx.Value(idempotencyKey{}).(string)
	return key, ok
}

func validateIdempotencyKey(key string) error {
	if l := len(key); l < ValidMinIdempotencyKeyLength || l > ValidMaxIdempotencyKeyLength || !isPrintableASCII(key) {
		return &MailerError{Kind: KindInvalidContent, Message: fmt.Sprintf("the idempotency key must be printable ASCII of %d to %d characters", ValidMinIdempotencyKeyLength, ValidMaxIdempotencyKeyLength)}
	}

	return nil
}

// isPrintableASCII reports whether s holds only printable ASCII (0x20-0x7E),
// which keeps CR, LF and NUL out of an HTTP header.
func isPrintableASCII(s string) bool {
	for i := range len(s) {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}

	return true
}
