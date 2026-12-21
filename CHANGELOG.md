# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [1.4.0] - 2026-12-21

### Added

- Resend transport: `MailerResend` and `NewMailerResend(MailerResendConf)`
  post JSON to Resend's send-email endpoint (`DefaultResendAPIURL`) with a
  bearer API key and a `User-Agent` (`DefaultResendUserAgent` unless
  `UserAgent` is set), which Resend requires. It sends `html` or `text` from
  the MIME type, `text` beside `html` for a text alternative, `reply_to`, and
  the custom headers as `headers`. `from` is `Name <address>`; `to` and
  `reply_to` are bare addresses, the only form Resend documents for them. A
  failure is `KindHTTPStatus` with Resend's error name in `ProviderCode`;
  Resend's message text is left out of the error, as it can quote an address. The configuration is validated up front:
  an https URL, a printable-ASCII key of `ValidMinResendAPIKeyLength`–
  `ValidMaxResendAPIKeyLength` characters and a User-Agent of at most
  `ValidMaxResendUserAgentLength`.
- `WithIdempotencyKey(ctx, key)` and `IdempotencyKeyFrom(ctx)`: `MailerResend`
  sends the key as `Idempotency-Key`, so Resend delivers a retried message
  once within 24 hours. A key that is not printable ASCII of
  `ValidMinIdempotencyKeyLength`–`ValidMaxIdempotencyKeyLength` characters is
  refused with `KindInvalidContent`. The other transports ignore it.
- `MailerError.ProviderCode`: the error name an HTTP API returned with a
  `KindHTTPStatus` error, such as Resend's `validation_error` or
  `rate_limit_exceeded`. Empty for Mailgun and SMTP.

## [1.3.0] - 2026-12-11

### Added

- Reply-To: `MailContentBuilder.WithReplyTo(name, address)` and the
  `MailContent.ReplyToName()` and `MailContent.ReplyToAddress()` accessors.
  The name is optional. `Build` refuses CR/LF/NUL in either, a name longer
  than `ValidMaxReplyToNameLength`, a name without an address, and an address
  that is not a single bare, printable-ASCII RFC 5322 address of
  `ValidMinReplyToAddressLength`–`ValidMaxReplyToAddressLength` characters.
  SMTP writes `Reply-To` after `To`, with a quoted or RFC 2047 encoded name;
  Mailgun sends the same value as the `h:Reply-To` field. `WithHeader` still
  refuses `Reply-To`. A message without Reply-To renders byte for byte as in
  v1.2.0, and `MailContent` stays comparable with `==`.
- `ValidMinReplyToNameLength`, `ValidMaxReplyToNameLength`,
  `ValidMinReplyToAddressLength` and `ValidMaxReplyToAddressLength` constants.
- `MailerSMTPConf.DialContext`, an optional hook that opens the SMTP
  transport's TCP connection instead of the default `net.Dialer`, for implicit
  TLS and STARTTLS alike, with `DialTimeout` applied through its context. A
  caller whose SMTP host comes from user input can refuse private and loopback
  addresses with a `net.Dialer` `Control` function. `Send` wraps the hook's
  error in a `*MailerError`. Nil keeps the previous behaviour.

- Typed failures: `MailerError` gains `Kind ErrorKind`, `StatusCode int`
  (Mailgun's HTTP status) and `SMTPCode int` (the SMTP reply code of a
  refused command). Every `MailerError` the library returns has a kind:
  `KindInvalidContent`, `KindInvalidConfig`, `KindConnect`, `KindTLS`,
  `KindTLSUnavailable`, `KindAuth`, `KindSenderRefused`,
  `KindRecipientRefused`, `KindMessageRefused`, `KindProtocol`,
  `KindHTTPStatus`, `KindTimeout`, `KindCanceled` or `KindInternal`. An
  `ErrorKind` is an `errors.Is` target (`errors.Is(err, mailer.KindAuth)`),
  and `KindOf(err)` also classifies the bare context error `Send` returns
  when the context is already done. `Message`, `Err`, the error text and the
  returned error types are unchanged.

### Fixed

- The SMTP transport now joins host and port with `net.JoinHostPort`, so a
  bare IPv6 literal `SMTPHost` (such as `2001:db8::1`) is dialed as
  `[2001:db8::1]:587` instead of an unparsable address. A bracketed one
  (`[2001:db8::1]`) dials as before.

## [1.2.0] - 2026-12-10

### Added

- Custom headers: `MailContentBuilder.WithHeader(name, value)` and
  `MailContent.Headers() []Header`, for fields such as the RFC 8058 one-click
  unsubscribe pair (`List-Unsubscribe`, `List-Unsubscribe-Post`) that Gmail and
  Yahoo require for bulk mail. `Build` validates the name (RFC 5322 field name)
  and value (printable ASCII, no CR/LF/NUL), rejects duplicates in any letter
  case and more than `ValidMaxHeaders` headers, and refuses the fields the
  library sets or that would add a recipient (`From`, `To`, `Cc`, `Bcc`,
  `Subject`, `Date`, `Message-ID`, `MIME-Version`, `Reply-To`, `Sender`,
  `Return-Path`, `Content-*`, `Resent-*`). SMTP writes them after `Subject`;
  Mailgun sends them as `h:<Name>` fields.
- A plain-text alternative to an HTML body: `MailContentBuilder.WithTextBody(text)`
  and `MailContent.TextBody()`. SMTP then sends `multipart/alternative` (text
  part first, HTML part last, UTF-8, quoted-printable, random boundary);
  Mailgun sends the `text` field beside `html`.
- `ValidMaxHeaders`, `ValidMinHeaderNameLength`, `ValidMaxHeaderNameLength`,
  `ValidMinHeaderValueLength` and `ValidMaxHeaderValueLength` constants.
- Both additions are backwards compatible: a message without custom headers
  and without a text alternative renders byte for byte as in v1.1.0 (pinned by
  a test), and `MailContent` stays comparable with `==`.

## [1.1.0] - 2026-08-29

### Added

- `MailerMailgun`, a second built-in transport delivering through Mailgun's
  messages HTTP API over HTTPS. It reaches providers from environments that
  block outbound SMTP ports and reports delivery failures synchronously rather
  than by bounce. Accepts an optional `*http.Client` so a caller's existing
  timeout, retry policy and connection pool are inherited rather than
  duplicated; refuses a non-`https` URL, because the API key travels as a
  basic-auth header on every request.

## [1.0.0] - 2026-07-11

### Added

- Exported read accessors on `MailContent` (`FromName`, `FromAddress`, `ToName`,
  `ToAddress`, `MimeType`, `Subject`, `Body`) so external `MailerService`
  implementations can read message fields.
- TLS support in the SMTP transport: implicit TLS/SMTPS (`ImplicitTLS`, implied
  on port 465) and opportunistic/required STARTTLS (`RequireTLS`).
- Configurable SMTP `DialTimeout`, `LocalName` (EHLO), and custom `TLSConfig`.
- `MailServiceConfig.QueueSize` to size the buffered queue independently of the
  worker count.
- Per-message delivery deadline via `MailServiceConfig.Timeout`.
- Header-injection protection: the builder rejects CR/LF/NUL in header fields.
- Error wrapping via `MailerError.Err`/`Unwrap` for `errors.Is`/`errors.As`.
- In-process SMTP test server covering plain, STARTTLS, and implicit TLS paths;
  concurrency tests run under `-race`.
- Project docs (`docs/`), `Makefile`, `.golangci.yaml`, `DEVELOPMENT_GUIDELINES.md`.

### Changed

- **Fixed a deadlock**: `Enqueue` no longer holds an exclusive lock during a
  blocking channel send, so a full queue can no longer block `Start`/`Stop`.
  Concurrency now uses an `RWMutex` plus an atomic `started` flag.
- SMTP messages are rendered with CRLF line endings and a UTF-8 `Content-Type`.
- `SMTPPort` accepts the full valid range (1–65535) instead of a fixed allowlist.
- Address length validation raised to RFC-compatible bounds (up to 254 chars);
  body limit raised to 256 KiB.
- SMTP transport errors now wrap their underlying cause.

### Security

- STARTTLS/implicit TLS support with `RequireTLS` prevents sending credentials
  or content over unencrypted connections.
- SMTP header/command injection is prevented at message-build time.
