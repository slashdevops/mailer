/*
Package mailer provides a production-oriented, concurrent email sending service
for Go applications.

It features a queue-based dispatcher (MailService) backed by a pool of worker
goroutines, so applications can enqueue validated messages quickly without
blocking on delivery. Delivery is performed by any implementation of the
MailerService interface; three standard-library transports are included:
SMTP (MailerSMTP) with TLS/STARTTLS and authentication, Mailgun
(MailerMailgun) and Resend (MailerResend).

Key features:

  - Concurrent delivery via a configurable worker pool.
  - Bounded, buffered queue with back-pressure.
  - Graceful shutdown (queue drain) and context-driven hard shutdown.
  - Pluggable transports via the MailerService interface; MailContent exposes
    read accessors so external backends can read every field.
  - Mailgun transport (MailerMailgun) over the messages HTTP API, for
    environments where outbound SMTP ports are blocked and for synchronous
    delivery errors.
  - Resend transport (MailerResend) over its JSON HTTP API, with an optional
    Idempotency-Key from WithIdempotencyKey and the provider's error name in
    MailerError.ProviderCode.
  - SMTP transport with implicit TLS (SMTPS), opportunistic/required STARTTLS,
    PLAIN auth, a configurable dial timeout and EHLO name, and an optional
    DialContext hook that opens every connection (for example, to refuse
    private and loopback addresses).
  - Validated, injection-safe message construction via MailContentBuilder
    (CR/LF/NUL are rejected in header fields).
  - Custom headers (MailContentBuilder.WithHeader), such as the RFC 8058
    one-click unsubscribe pair, validated so they cannot override a field the
    package sets or add a recipient.
  - An optional Reply-To (MailContentBuilder.WithReplyTo), validated like the
    sender address, with a non-ASCII display name RFC 2047 encoded.
  - An optional plain-text alternative to an HTML body
    (MailContentBuilder.WithTextBody), sent as multipart/alternative over SMTP.
  - Structured logging (log/slog) and typed, wrappable errors: every
    MailerError has an ErrorKind (KindConnect, KindTLS, KindAuth,
    KindRecipientRefused, KindHTTPStatus, KindTimeout, ...), readable with
    errors.Is, errors.As or KindOf, plus the SMTP reply code or HTTP status.

Typical usage:

 1. Configure a transport (for example, NewMailerSMTP).
 2. Configure and create the MailService with a worker count and the transport.
 3. Start the service.
 4. Build validated MailContent with NewMailContentBuilder and Enqueue it.
 5. Stop the service for a graceful, queue-draining shutdown, or cancel the
    context for an immediate stop.

See ExampleMailService_Enqueue for a runnable demonstration, and the docs
directory for the production guide and additional examples.
*/
package mailer
