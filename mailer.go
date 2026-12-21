package mailer

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/mail"
	"strings"
)

// Validation bounds for MailContent fields. They guard against obviously
// malformed input and keep messages within sane limits before they reach a
// transport.
const (
	ValidMinFromNameLength    = 1
	ValidMaxFromNameLength    = 100
	ValidMinFromAddressLength = 3
	ValidMaxFromAddressLength = 254
	ValidMinToNameLength      = 1
	ValidMaxToNameLength      = 100
	ValidMinToAddressLength   = 3
	ValidMaxToAddressLength   = 254
	// ValidMinReplyToNameLength is 0 because the Reply-To display name is
	// optional; an address alone is a complete Reply-To.
	ValidMinReplyToNameLength    = 0
	ValidMaxReplyToNameLength    = 100
	ValidMinReplyToAddressLength = 3
	ValidMaxReplyToAddressLength = 254
	ValidMinSubjectLength        = 1
	ValidMaxSubjectLength        = 255
	ValidMinBodyLength           = 1
	ValidMaxBodyLength           = 1 << 18 // 256 KiB, large enough for rich HTML bodies.

	// ValidMaxHeaders caps how many custom headers one message may carry.
	ValidMaxHeaders = 32
	// ValidMinHeaderNameLength and ValidMaxHeaderNameLength bound a custom
	// header field name. 76 keeps "Name: " within the 78-character line RFC
	// 5322 recommends.
	ValidMinHeaderNameLength = 1
	ValidMaxHeaderNameLength = 76
	// ValidMinHeaderValueLength and ValidMaxHeaderValueLength bound a custom
	// header value. Headers are not folded, so name, ": " and value together
	// must stay below RFC 5322's hard limit of 998 characters per line.
	ValidMinHeaderValueLength = 1
	ValidMaxHeaderValueLength = 900
)

// ValidMimeType lists the accepted MIME types separated by "|".
const ValidMimeType = "text/plain|text/html"

// MailerService is implemented by any transport capable of delivering a message.
// Implementations must honour the provided context (cancellation/deadline) and
// read the message through the exported MailContent accessors.
type MailerService interface {
	Send(ctx context.Context, content MailContent) error
}

// MimeType is a custom type for the supported MIME types.
type MimeType string

const (
	// MimeTypeTextPlain is the MIME type for plain text emails.
	MimeTypeTextPlain MimeType = "text/plain"

	// MimeTypeTextHTML is the MIME type for HTML emails.
	MimeTypeTextHTML MimeType = "text/html"
)

// String returns the string representation of the MimeType.
func (m MimeType) String() string { return string(m) }

// IsValid reports whether the MimeType is one of the supported values.
func (m MimeType) IsValid() bool {
	return m == MimeTypeTextPlain || m == MimeTypeTextHTML
}

// ErrorKind classifies a MailerError so callers can react to a failure, or
// explain it in their own words, without parsing the message, which can quote
// addresses or a provider's reply. The values are stable strings, safe to log
// and to store.
//
// An ErrorKind is also an error value, so errors.Is matches a MailerError of
// that kind:
//
//	if errors.Is(err, mailer.KindAuth) { ... }
//
// KindOf returns the kind of any error a transport returns, including the bare
// context errors Send returns when the context is already done.
type ErrorKind string

// The kinds of MailerError. New kinds may be added in minor releases, so a
// switch over them should have a default case.
const (
	// KindUnknown is the zero value: an error not produced by this package, or
	// a MailerError built without a Kind.
	KindUnknown ErrorKind = ""
	// KindInvalidContent is a MailContentBuilder.Build validation failure, or
	// an idempotency key (WithIdempotencyKey) MailerResend refuses.
	KindInvalidContent ErrorKind = "invalid_content"
	// KindInvalidConfig is a transport configuration rejected by its
	// constructor (NewMailerSMTP, NewMailerMailgun, NewMailerResend).
	KindInvalidConfig ErrorKind = "invalid_config"
	// KindConnect is a failure to open the connection: the dial failed or was
	// refused (also by a DialContext hook), the server refused the session in
	// its greeting, or an HTTP request could not reach the provider.
	KindConnect ErrorKind = "connect"
	// KindTLS is a failed TLS handshake, implicit or after STARTTLS, such as a
	// certificate that does not verify.
	KindTLS ErrorKind = "tls"
	// KindTLSUnavailable is a server that does not offer STARTTLS while
	// MailerSMTPConf.RequireTLS is set, or credentials that were not sent
	// because the connection to a remote server is not encrypted.
	KindTLSUnavailable ErrorKind = "tls_unavailable"
	// KindAuth is SMTP authentication the server refused. MailerError.SMTPCode
	// tells why: 535 is rejected credentials, while 502, 503 or 504 mean the
	// server does not accept AUTH or the mechanism.
	KindAuth ErrorKind = "auth"
	// KindSenderRefused is an SMTP server refusing the sender (MAIL FROM).
	KindSenderRefused ErrorKind = "sender_refused"
	// KindRecipientRefused is an SMTP server refusing the recipient (RCPT TO).
	KindRecipientRefused ErrorKind = "recipient_refused"
	// KindMessageRefused is an SMTP server refusing or failing the message
	// transfer (DATA, the message itself, or its final acknowledgement).
	KindMessageRefused ErrorKind = "message_refused"
	// KindProtocol is any other SMTP exchange that failed: EHLO/HELO, or QUIT
	// after the server accepted the message.
	KindProtocol ErrorKind = "protocol"
	// KindHTTPStatus is an HTTP API answering with a non-2xx status;
	// MailerError.StatusCode holds it.
	KindHTTPStatus ErrorKind = "http_status"
	// KindTimeout is a deadline that passed: the context's, DialTimeout, or
	// the HTTP client's timeout.
	KindTimeout ErrorKind = "timeout"
	// KindCanceled is a context canceled while sending.
	KindCanceled ErrorKind = "canceled"
	// KindInternal is a failure inside the package that no input should cause,
	// such as no usable multipart boundary.
	KindInternal ErrorKind = "internal"
)

// Error returns the kind as a string, which makes an ErrorKind usable as an
// errors.Is target.
func (k ErrorKind) Error() string { return string(k) }

// String returns the kind as a string.
func (k ErrorKind) String() string { return string(k) }

// KindOf returns the kind of err: the Kind of the first MailerError in its
// chain, KindCanceled or KindTimeout for a bare context error, and KindUnknown
// otherwise.
func KindOf(err error) ErrorKind {
	var mailerErr *MailerError
	switch {
	case errors.As(err, &mailerErr) && mailerErr.Kind != KindUnknown:
		return mailerErr.Kind
	case errors.Is(err, context.Canceled):
		return KindCanceled
	case errors.Is(err, context.DeadlineExceeded):
		return KindTimeout
	default:
		return KindUnknown
	}
}

// MailerError is a validation or transport error produced by the package.
type MailerError struct {
	Message string
	// Err is the wrapped underlying error, if any. It enables errors.Is/As.
	Err error
	// Kind classifies the failure. Every MailerError the package returns has
	// one; see ErrorKind.
	Kind ErrorKind
	// StatusCode is the HTTP status of a KindHTTPStatus error, and 0 otherwise.
	StatusCode int
	// ProviderCode is the error name an HTTP API gave with a KindHTTPStatus
	// error, such as Resend's "validation_error" or "rate_limit_exceeded",
	// and "" otherwise. It is a stable identifier, safe to log and match.
	ProviderCode string
	// SMTPCode is the reply code when an SMTP server answered a command with
	// an error (such as 535 or 550), and 0 otherwise. A 4xx code is temporary
	// and a 5xx code permanent (RFC 5321 section 4.2.1).
	SMTPCode int
}

// Error implements the error interface for MailerError.
func (e *MailerError) Error() string {
	if e.Err != nil {
		return e.Message + ": " + e.Err.Error()
	}
	return e.Message
}

// Unwrap exposes the wrapped error for errors.Is/errors.As.
func (e *MailerError) Unwrap() error { return e.Err }

// Is reports whether target is the ErrorKind of e, so errors.Is(err, KindAuth)
// matches an authentication failure anywhere in err's chain.
func (e *MailerError) Is(target error) bool {
	kind, ok := target.(ErrorKind)
	return ok && kind != KindUnknown && kind == e.Kind
}

// classify returns KindCanceled or KindTimeout when err is a canceled context
// or a timeout, and kind otherwise.
func classify(kind ErrorKind, err error) ErrorKind {
	if errors.Is(err, context.Canceled) {
		return KindCanceled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return KindTimeout
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return KindTimeout
	}
	return kind
}

// Header is a custom header field carried by a MailContent, such as
// List-Unsubscribe. Add one with MailContentBuilder.WithHeader and read them
// back with MailContent.Headers.
type Header struct {
	Name  string
	Value string
}

// reservedHeaders are the header fields the package writes itself or that
// would change who receives the message. A custom header may not set them, in
// any letter case. Every Content-* and Resent-* field is reserved as well (see
// isReservedHeader). Reply-To has its own validated option,
// MailContentBuilder.WithReplyTo, so there is a single way to set it.
var reservedHeaders = map[string]struct{}{
	"from":         {},
	"to":           {},
	"cc":           {},
	"bcc":          {},
	"subject":      {},
	"date":         {},
	"message-id":   {},
	"mime-version": {},
	"reply-to":     {},
	"sender":       {},
	"return-path":  {},
}

// MailContent is an immutable, validated email message. Instances are created
// exclusively through MailContentBuilder so that every field is validated before
// it can be dispatched. The fields are unexported to keep the value immutable;
// transports read them through the accessor methods.
type MailContent struct {
	fromName    string
	fromAddress string
	toName      string
	toAddress   string
	// replyToName and replyToAddress are the optional Reply-To. Both are ""
	// when the message has none.
	replyToName    string
	replyToAddress string
	mimeType       MimeType
	subject        string
	body           string
	textBody       string
	// headers holds the custom headers rendered as "Name: value\r\n" lines.
	// A string rather than a slice keeps MailContent comparable with ==, as
	// it was before custom headers existed. Validation guarantees a name has
	// no colon and a value no line break, so the encoding is unambiguous.
	headers string
}

// FromName returns the sender display name.
func (c MailContent) FromName() string { return c.fromName }

// FromAddress returns the sender email address.
func (c MailContent) FromAddress() string { return c.fromAddress }

// ToName returns the recipient display name.
func (c MailContent) ToName() string { return c.toName }

// ToAddress returns the recipient email address.
func (c MailContent) ToAddress() string { return c.toAddress }

// ReplyToName returns the Reply-To display name, or "" when there is none.
func (c MailContent) ReplyToName() string { return c.replyToName }

// ReplyToAddress returns the Reply-To email address, or "" when the message has
// no Reply-To.
func (c MailContent) ReplyToAddress() string { return c.replyToAddress }

// MimeType returns the message MIME type.
func (c MailContent) MimeType() MimeType { return c.mimeType }

// Subject returns the message subject.
func (c MailContent) Subject() string { return c.subject }

// Body returns the message body, in the MIME type MimeType reports.
func (c MailContent) Body() string { return c.body }

// TextBody returns the plain-text alternative of an HTML message, or "" when
// the message has a single body. When it is set, MimeType is MimeTypeTextHTML,
// Body is the HTML part and transports send both (multipart/alternative over
// SMTP).
func (c MailContent) TextBody() string { return c.textBody }

// Headers returns the custom header fields in the order they were added, or
// nil when there are none. The returned slice is a copy; changing it does not
// change the message.
func (c MailContent) Headers() []Header {
	if c.headers == "" {
		return nil
	}

	lines := strings.Split(strings.TrimSuffix(c.headers, "\r\n"), "\r\n")
	headers := make([]Header, 0, len(lines))
	for _, line := range lines {
		name, value, _ := strings.Cut(line, ": ")
		headers = append(headers, Header{Name: name, Value: value})
	}

	return headers
}

// MailContentBuilder builds and validates MailContent using a fluent API.
type MailContentBuilder struct {
	mailContent MailContent
	headers     []Header
}

// NewMailContentBuilder returns a builder pre-configured with a text/plain MIME type.
func NewMailContentBuilder() *MailContentBuilder {
	return &MailContentBuilder{mailContent: MailContent{mimeType: MimeTypeTextPlain}}
}

// WithFromName sets the sender display name.
func (b *MailContentBuilder) WithFromName(name string) *MailContentBuilder {
	b.mailContent.fromName = name
	return b
}

// WithFromAddress sets the sender email address.
func (b *MailContentBuilder) WithFromAddress(address string) *MailContentBuilder {
	b.mailContent.fromAddress = address
	return b
}

// WithToName sets the recipient display name.
func (b *MailContentBuilder) WithToName(name string) *MailContentBuilder {
	b.mailContent.toName = name
	return b
}

// WithToAddress sets the recipient email address.
func (b *MailContentBuilder) WithToAddress(address string) *MailContentBuilder {
	b.mailContent.toAddress = address
	return b
}

// WithReplyTo sets the Reply-To: the address replies go to instead of the
// sender's. The name is optional; pass "" for a bare address. Call it with
// both empty, or not at all, for a message without Reply-To.
//
// Build rejects a name with CR/LF/NUL or longer than ValidMaxReplyToNameLength,
// a name without an address, and an address that is not a single bare,
// printable-ASCII RFC 5322 address (such as "support@example.com", not
// "Support <support@example.com>") or not between ValidMinReplyToAddressLength
// and ValidMaxReplyToAddressLength characters. A non-ASCII name is sent RFC
// 2047 encoded.
func (b *MailContentBuilder) WithReplyTo(name, address string) *MailContentBuilder {
	b.mailContent.replyToName = name
	b.mailContent.replyToAddress = address
	return b
}

// WithMimeType sets the MIME type.
func (b *MailContentBuilder) WithMimeType(mimeType MimeType) *MailContentBuilder {
	b.mailContent.mimeType = mimeType
	return b
}

// WithMimeTypeAsString sets the MIME type from a raw string.
func (b *MailContentBuilder) WithMimeTypeAsString(mimeType string) *MailContentBuilder {
	return b.WithMimeType(MimeType(mimeType))
}

// WithSubject sets the subject line.
func (b *MailContentBuilder) WithSubject(subject string) *MailContentBuilder {
	b.mailContent.subject = subject
	return b
}

// WithBody sets the message body.
func (b *MailContentBuilder) WithBody(body string) *MailContentBuilder {
	b.mailContent.body = body
	return b
}

// WithTextBody sets a plain-text alternative to an HTML body. It requires
// MimeTypeTextHTML: the message then carries the text part and the HTML part
// (multipart/alternative over SMTP), and mail clients that do not render HTML
// show the text. An empty text means no alternative.
func (b *MailContentBuilder) WithTextBody(text string) *MailContentBuilder {
	b.mailContent.textBody = text
	return b
}

// WithHeader adds a custom header field, such as the RFC 8058 one-click
// unsubscribe pair:
//
//	WithHeader("List-Unsubscribe", "<https://example.com/unsubscribe?u=123>").
//	WithHeader("List-Unsubscribe-Post", "List-Unsubscribe=One-Click")
//
// Headers are sent in the order they are added. Build rejects a name that is
// not an RFC 5322 field name, a value that is empty, too long or not printable
// ASCII, a name given twice (in any letter case), more than ValidMaxHeaders
// headers, and the fields the package sets itself or that would add a
// recipient: From, To, Cc, Bcc, Subject, Date, Message-ID, MIME-Version,
// Reply-To, Sender, Return-Path and every Content-* and Resent-* field. Set
// Reply-To with WithReplyTo.
func (b *MailContentBuilder) WithHeader(name, value string) *MailContentBuilder {
	b.headers = append(b.headers, Header{Name: name, Value: value})
	return b
}

// Build validates every field and returns an immutable MailContent, or a
// *MailerError describing the first validation failure.
func (b *MailContentBuilder) Build() (MailContent, error) {
	c := b.mailContent

	if err := validateLength("fromName", c.fromName, ValidMinFromNameLength, ValidMaxFromNameLength); err != nil {
		return MailContent{}, err
	}
	if err := validateHeaderSafe("fromName", c.fromName); err != nil {
		return MailContent{}, err
	}

	if err := validateLength("fromAddress", c.fromAddress, ValidMinFromAddressLength, ValidMaxFromAddressLength); err != nil {
		return MailContent{}, err
	}
	if _, err := mail.ParseAddress(c.fromAddress); err != nil {
		return MailContent{}, &MailerError{Kind: KindInvalidContent, Message: "fromAddress must be a valid email address", Err: err}
	}

	if err := validateLength("toName", c.toName, ValidMinToNameLength, ValidMaxToNameLength); err != nil {
		return MailContent{}, err
	}
	if err := validateHeaderSafe("toName", c.toName); err != nil {
		return MailContent{}, err
	}

	if err := validateLength("toAddress", c.toAddress, ValidMinToAddressLength, ValidMaxToAddressLength); err != nil {
		return MailContent{}, err
	}
	if _, err := mail.ParseAddress(c.toAddress); err != nil {
		return MailContent{}, &MailerError{Kind: KindInvalidContent, Message: "toAddress must be a valid email address", Err: err}
	}

	if err := validateReplyTo(c.replyToName, c.replyToAddress); err != nil {
		return MailContent{}, err
	}

	if !c.mimeType.IsValid() {
		return MailContent{}, &MailerError{Kind: KindInvalidContent, Message: fmt.Sprintf("mimeType must be one of the following: %s", ValidMimeType)}
	}

	if err := validateLength("subject", c.subject, ValidMinSubjectLength, ValidMaxSubjectLength); err != nil {
		return MailContent{}, err
	}
	if err := validateHeaderSafe("subject", c.subject); err != nil {
		return MailContent{}, err
	}

	if err := validateLength("body", c.body, ValidMinBodyLength, ValidMaxBodyLength); err != nil {
		return MailContent{}, err
	}

	if c.textBody != "" {
		if c.mimeType != MimeTypeTextHTML {
			return MailContent{}, &MailerError{Kind: KindInvalidContent, Message: fmt.Sprintf("textBody requires mimeType %s", MimeTypeTextHTML)}
		}
		if err := validateLength("textBody", c.textBody, ValidMinBodyLength, ValidMaxBodyLength); err != nil {
			return MailContent{}, err
		}
	}

	headers, err := encodeHeaders(b.headers)
	if err != nil {
		return MailContent{}, err
	}
	c.headers = headers

	return c, nil
}

// validateReplyTo checks the optional Reply-To. Both empty means none.
func validateReplyTo(name, address string) error {
	if name == "" && address == "" {
		return nil
	}

	if err := validateLength("replyToName", name, ValidMinReplyToNameLength, ValidMaxReplyToNameLength); err != nil {
		return err
	}
	if err := validateHeaderSafe("replyToName", name); err != nil {
		return err
	}

	if address == "" {
		return &MailerError{Kind: KindInvalidContent, Message: "replyToAddress is required when replyToName is set"}
	}
	if err := validateLength("replyToAddress", address, ValidMinReplyToAddressLength, ValidMaxReplyToAddressLength); err != nil {
		return err
	}
	if err := validateHeaderSafe("replyToAddress", address); err != nil {
		return err
	}
	// mail.ParseAddress accepts UTF-8 addresses, but the header is sent as is
	// and must stay ASCII, as custom header values do.
	for i := 0; i < len(address); i++ {
		if c := address[i]; c < ' ' || c > '~' {
			return &MailerError{Kind: KindInvalidContent, Message: "replyToAddress must contain only printable ASCII characters"}
		}
	}

	// ParseAddress also accepts "Name <addr>" and surrounding spaces; the name
	// has its own argument, so only a bare address is taken here.
	parsed, err := mail.ParseAddress(address)
	if err != nil {
		return &MailerError{Kind: KindInvalidContent, Message: "replyToAddress must be a valid email address", Err: err}
	}
	if parsed.Name != "" || parsed.Address != address {
		return &MailerError{Kind: KindInvalidContent, Message: "replyToAddress must be a bare email address, without a display name or angle brackets"}
	}

	return nil
}

// formatReplyTo renders the Reply-To header value, or "" when the message has
// none. The result is ASCII: a name with special characters is quoted and a
// non-ASCII name is RFC 2047 encoded, so it is a valid header value for SMTP
// and for Mailgun's raw "h:" fields alike.
func formatReplyTo(c MailContent) string {
	if c.replyToAddress == "" {
		return ""
	}

	return (&mail.Address{Name: c.replyToName, Address: c.replyToAddress}).String()
}

// encodeHeaders validates the custom headers and renders them as CRLF
// terminated "Name: value" lines.
func encodeHeaders(headers []Header) (string, error) {
	if len(headers) > ValidMaxHeaders {
		return "", &MailerError{Kind: KindInvalidContent, Message: fmt.Sprintf("at most %d custom headers are allowed", ValidMaxHeaders)}
	}

	var b strings.Builder
	seen := make(map[string]struct{}, len(headers))
	for _, h := range headers {
		if err := validateHeader(h); err != nil {
			return "", err
		}

		key := strings.ToLower(h.Name)
		if _, dup := seen[key]; dup {
			return "", &MailerError{Kind: KindInvalidContent, Message: fmt.Sprintf("header %q is set more than once", h.Name)}
		}
		seen[key] = struct{}{}

		writeHeader(&b, h.Name, h.Value)
	}

	return b.String(), nil
}

// validateHeader checks one custom header field.
func validateHeader(h Header) error {
	if err := validateLength("header name", h.Name, ValidMinHeaderNameLength, ValidMaxHeaderNameLength); err != nil {
		return err
	}

	// RFC 5322 section 3.6.8: a field name is printable US-ASCII except colon,
	// which also excludes space and control characters.
	for i := 0; i < len(h.Name); i++ {
		if c := h.Name[i]; c < '!' || c > '~' || c == ':' {
			return &MailerError{Kind: KindInvalidContent, Message: fmt.Sprintf("header name %q must be printable ASCII without spaces or colons", h.Name)}
		}
	}

	if isReservedHeader(h.Name) {
		return &MailerError{Kind: KindInvalidContent, Message: fmt.Sprintf("header %q is set by the mailer and cannot be overridden", h.Name)}
	}

	field := fmt.Sprintf("header %q value", h.Name)
	if err := validateLength(field, h.Value, ValidMinHeaderValueLength, ValidMaxHeaderValueLength); err != nil {
		return err
	}
	if err := validateHeaderSafe(field, h.Value); err != nil {
		return err
	}

	// Raw 8-bit bytes are not valid in a header; tab and printable ASCII are.
	for i := 0; i < len(h.Value); i++ {
		if c := h.Value[i]; c != '\t' && (c < ' ' || c > '~') {
			return &MailerError{Kind: KindInvalidContent, Message: fmt.Sprintf("%s must contain only printable ASCII characters", field)}
		}
	}

	return nil
}

// isReservedHeader reports whether a custom header would override a field the
// package controls or add a recipient.
func isReservedHeader(name string) bool {
	key := strings.ToLower(name)
	if _, ok := reservedHeaders[key]; ok {
		return true
	}

	// Content-* describes the MIME structure the transport renders; Resent-*
	// can name additional recipients.
	return strings.HasPrefix(key, "content-") || strings.HasPrefix(key, "resent-")
}

func validateLength(field, value string, minLen, maxLen int) error {
	if len(value) < minLen || len(value) > maxLen {
		return &MailerError{Kind: KindInvalidContent, Message: fmt.Sprintf("%s must be between %d and %d characters", field, minLen, maxLen)}
	}
	return nil
}

// validateHeaderSafe rejects CR/LF (and NUL) in fields that become email
// headers, preventing SMTP header/command injection.
func validateHeaderSafe(field, value string) error {
	if strings.ContainsAny(value, "\r\n\x00") {
		return &MailerError{Kind: KindInvalidContent, Message: fmt.Sprintf("%s must not contain line breaks or null bytes", field)}
	}
	return nil
}
