# mailer

[![Go Reference](https://pkg.go.dev/badge/github.com/slashdevops/mailer.svg)](https://pkg.go.dev/github.com/slashdevops/mailer)
![GitHub go.mod Go version](https://img.shields.io/github/go-mod/go-version/slashdevops/mailer?style=plastic)
[![license](https://img.shields.io/github/license/slashdevops/mailer.svg)](https://github.com/slashdevops/mailer/blob/main/LICENSE)
[![Release](https://github.com/slashdevops/mailer/actions/workflows/release.yml/badge.svg)](https://github.com/slashdevops/mailer/actions/workflows/release.yml)
[![release](https://img.shields.io/github/release/slashdevops/mailer/all.svg)](https://github.com/slashdevops/mailer/releases)

`mailer` is a production-oriented Go library for **asynchronous, concurrent email delivery**. It combines a buffered queue, a worker-pool runtime, context-aware lifecycle control, validated message construction, and a pluggable transport (with a batteries-included, TLS-capable SMTP backend) so you can offload email sending from your request path without blocking.

```mermaid
flowchart LR
    P["Producers<br/>(HTTP handlers, jobs)"]
    B["MailContentBuilder<br/>validate & build"]
    Q(["Buffered queue<br/>cap = QueueSize"])
    subgraph Pool["Worker pool (WorkerCount)"]
        W1["worker 1"]
        W2["worker 2"]
        WN["worker N"]
    end
    T{{"MailerService<br/>Send(ctx, MailContent)"}}
    SMTP["MailerSMTP<br/>(TLS / STARTTLS)"]
    MG["MailerMailgun<br/>(HTTPS messages API)"]
    RS["MailerResend<br/>(HTTPS JSON API)"]
    CUS["Custom backend<br/>(SES, SendGrid, …)"]

    P -->|"NewMailContentBuilder()"| B
    B -->|"MailContent"| P
    P -->|"Enqueue() — blocks when full"| Q
    Q --> W1 & W2 & WN
    W1 & W2 & WN --> T
    T --> SMTP
    T --> MG
    T --> RS
    T --> CUS

    classDef q fill:#fde68a,stroke:#b45309,color:#000;
    classDef t fill:#bfdbfe,stroke:#1d4ed8,color:#000;
    class Q q;
    class T t;
```

## Features

- **Concurrent worker pool** — configurable number of workers drain a shared queue.
- **Back-pressure** — a bounded, buffered queue; `Enqueue` blocks (or fails on context cancellation) when full instead of growing unbounded.
- **Graceful shutdown** — `Stop()` closes the queue, drains in-flight work, and waits for workers. Context cancellation stops workers immediately.
- **Pluggable transports** — implement the small `MailerService` interface to send through any provider; `MailContent` exposes read accessors so external backends work.
- **TLS-capable SMTP** — implicit TLS (SMTPS, port 465) and opportunistic/required STARTTLS, PLAIN auth, configurable dial timeout and EHLO name, and an optional `DialContext` hook to control which addresses it connects to.
- **Mailgun HTTP API** — `MailerMailgun` posts to the messages endpoint over HTTPS, which reaches providers from environments that block outbound SMTP ports and reports delivery failures synchronously instead of by bounce. Bring your own `*http.Client` to inherit an existing timeout and pool.
- **Validated, injection-safe content** — a fluent `MailContentBuilder` validates addresses, MIME type, and lengths, and rejects CR/LF/NUL in header fields (SMTP header-injection protection).
- **Resend HTTP API** — `MailerResend` posts JSON to Resend's send-email endpoint with a bearer key and a required `User-Agent`; `to` and `reply_to` carry bare addresses, the form Resend documents. `WithIdempotencyKey(ctx, key)` sends an `Idempotency-Key`, so a retry after a timeout is delivered once. Failures carry Resend's error name in `MailerError.ProviderCode`.
- **Custom headers** — `WithHeader` adds fields such as the RFC 8058 one-click unsubscribe pair (`List-Unsubscribe`, `List-Unsubscribe-Post`) that Gmail and Yahoo require for bulk mail. Names and values are validated, and the headers the library sets or that would add a recipient are refused.
- **Reply-To** — `WithReplyTo(name, address)` sets where replies go. The address is validated like the sender's, and a non-ASCII name is RFC 2047 encoded.
- **HTML with a plain-text alternative** — `WithTextBody` adds a text part beside an HTML body; SMTP sends `multipart/alternative` (UTF-8, quoted-printable) and Mailgun and Resend send their `text` and `html` fields.
- **Observability** — structured `log/slog` logging and typed, wrappable errors (`errors.Is`/`errors.As`): every `*MailerError` has a `Kind` (connect, TLS, auth, sender or recipient refused, HTTP status, timeout, …) plus the SMTP reply code or HTTP status.
- **Zero third-party dependencies** — standard library only.

## Requirements

- Go **1.25** or newer.

## Installation

```sh
go get github.com/slashdevops/mailer@latest
```

```go
import "github.com/slashdevops/mailer"
```

## Quick start

```go
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/slashdevops/mailer"
)

func main() {
	// 1. Configure a transport (the built-in SMTP backend; see
	//    NewMailerMailgun for the HTTP API alternative).
	smtpMailer, err := mailer.NewMailerSMTP(mailer.MailerSMTPConf{
		SMTPHost:   os.Getenv("SMTP_HOST"),
		SMTPPort:   587,
		Username:   os.Getenv("SMTP_USER"),
		Password:   os.Getenv("SMTP_PASS"),
		RequireTLS: true, // refuse to send over an unencrypted connection
	})
	if err != nil {
		slog.Error("invalid SMTP configuration", "error", err)
		os.Exit(1)
	}

	// 2. Bind the worker context to OS signals for graceful shutdown.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// 3. Create and start the queue-backed service.
	service, err := mailer.NewMailService(&mailer.MailServiceConfig{
		Ctx:         ctx,
		WorkerCount: 4,
		QueueSize:   256,
		Mailer:      smtpMailer,
	})
	if err != nil {
		slog.Error("failed to create mail service", "error", err)
		os.Exit(1)
	}
	service.Start()

	// 4. Build a validated message and enqueue it.
	content, err := mailer.NewMailContentBuilder().
		WithFromName("Operations").
		WithFromAddress("ops@example.com").
		WithToName("Customer").
		WithToAddress("customer@example.com").
		WithMimeType(mailer.MimeTypeTextPlain).
		WithSubject("Hello from mailer").
		WithBody("This is a queued email.").
		Build()
	if err != nil {
		slog.Error("invalid email content", "error", err)
		os.Exit(1)
	}
	if err := service.Enqueue(content); err != nil {
		slog.Error("failed to enqueue email", "error", err)
	}

	// 5. Shut down gracefully: drain the queue and wait for workers.
	<-ctx.Done()
	service.Stop()
}
```

A complete, runnable program lives in [example/main.go](example/main.go).

## Concepts

| Type | Responsibility |
| ---- | -------------- |
| `MailContentBuilder` / `MailContent` | Build and validate an immutable message. |
| `MailService` | Queue messages and dispatch them through a worker pool. |
| `MailerService` (interface) | Transport contract: `Send(ctx, MailContent) error`. |
| `MailerSMTP` | Standard-library SMTP transport with TLS/STARTTLS and auth. |

### `MailServiceConfig`

| Field | Default | Description |
| ----- | ------- | ----------- |
| `Ctx` | `context.Background()` | Governs worker lifetime; cancel to stop workers. |
| `WorkerCount` | — (required, 1–100) | Number of concurrent workers. |
| `QueueSize` | `WorkerCount` | Buffered queue capacity (burst absorption). |
| `Timeout` | `0` (disabled) | Per-message deadline applied to each `Send`. |
| `Mailer` | — (required) | The transport implementation. |

### `MailerSMTPConf`

| Field | Default | Description |
| ----- | ------- | ----------- |
| `SMTPHost` / `SMTPPort` | — (required) | Server host and port (1–65535). |
| `Username` / `Password` | empty | PLAIN auth credentials; empty disables auth. |
| `ImplicitTLS` | `false` (implied on 465) | TLS from the first byte (SMTPS). |
| `RequireTLS` | `false` | Fail rather than send over an unencrypted link. |
| `TLSConfig` | verify against `SMTPHost`, TLS 1.2+ | Custom `*tls.Config`. |
| `DialTimeout` | `10s` | TCP connection timeout, for the default dialer and `DialContext`. |
| `DialContext` | `nil` (a `net.Dialer`) | Optional hook that opens the TCP connection, for implicit TLS and STARTTLS alike; for example a `net.Dialer` whose `Control` refuses private and loopback addresses. |
| `LocalName` | `localhost` | Name announced in EHLO/HELO. |

### `MailerResendConf`

| Field | Default | Description |
| ----- | ------- | ----------- |
| `APIKey` | — (required) | Resend API key (`re_…`), sent as a bearer token; a sending-access key is enough. |
| `APIURL` | `https://api.resend.com/emails` | The send-email endpoint; must be https. |
| `UserAgent` | `github.com/slashdevops/mailer` | Resend refuses requests without a `User-Agent`; name your service, such as `billing/1.4.0`. |
| `HTTPClient` | a client with a 30s timeout | Bring your own to share its timeout and connection pool. |

```go
resend, err := mailer.NewMailerResend(mailer.MailerResendConf{
	APIKey:    os.Getenv("RESEND_API_KEY"),
	UserAgent: "billing/1.4.0",
})
// ...
// Retries of the same message reuse its key, so Resend delivers it once
// (keys last 24 hours).
err = resend.Send(mailer.WithIdempotencyKey(ctx, "outbox/"+messageID), content)
```

The From address's domain must be verified in Resend. Its failures are `KindHTTPStatus` with Resend's error name in `ProviderCode` (Resend's message text is left out, as it can quote an address): for example `validation_error` with 403 for an unverified domain, `rate_limit_exceeded` or `daily_quota_exceeded` with 429.

## How a message flows

```mermaid
sequenceDiagram
    autonumber
    actor App as Application
    participant Svc as MailService
    participant Q as Queue (channel)
    participant W as Worker
    participant M as MailerService (SMTP)
    participant Srv as Mail server

    App->>Svc: Start()
    Svc->>W: spawn WorkerCount goroutines
    App->>Svc: Enqueue(content)
    alt queue has room
        Svc->>Q: content
        Svc-->>App: nil
    else queue full
        Note over Svc,Q: Enqueue blocks (back-pressure)<br/>until a slot frees or ctx is cancelled
    end
    W->>Q: receive content
    W->>M: Send(ctx, content)
    M->>Srv: dial + (STARTTLS/TLS) + AUTH + DATA
    Srv-->>M: 250 OK
    M-->>W: nil / *MailerError
    App->>Svc: Stop()
    Svc->>Q: close()
    W->>Q: drain remaining
    W-->>Svc: workers exit
    Svc-->>App: returns after drain
```

## Lifecycle & shutdown semantics

```mermaid
stateDiagram-v2
    [*] --> Ready: NewMailService()
    Ready --> Running: Start()
    Running --> Running: Enqueue() / Send()
    Running --> Draining: Stop()
    Draining --> Stopped: queue drained, workers exited
    Running --> Cancelled: ctx cancelled
    Cancelled --> Stopped: workers exit (no drain)
    Stopped --> [*]

    note right of Draining
        graceful: queued
        messages are sent
    end note
    note right of Cancelled
        hard stop: in-flight
        sends observe ctx.Done()
    end note
```

- `Start()` is idempotent and launches `WorkerCount` goroutines.
- `Enqueue()` is safe for concurrent use. It blocks while the queue is full and returns `ErrServiceStopped` after `Stop()`, or the context error if the context is cancelled first.
- `Stop()` is idempotent and safe from multiple goroutines. It stops accepting work, closes the queue, and **drains queued messages** before returning.
- Cancelling `Ctx` stops workers promptly **without** draining; use it for hard shutdown and `Stop()` for graceful shutdown.

## Reply-To

Send from a no-reply address and route replies to a mailbox someone reads:

```go
content, err := mailer.NewMailContentBuilder().
	WithFromName("Example").
	WithFromAddress("no-reply@example.com").
	WithToName("Customer").
	WithToAddress("customer@example.com").
	WithReplyTo("Atención al Cliente", "support@example.com").
	WithSubject("Your order").
	WithBody("Thanks for your order.").
	Build()
```

- The name is optional: `WithReplyTo("", "support@example.com")` sends a bare address. Leave `WithReplyTo` out for no Reply-To.
- `Build` rejects a name with CR/LF/NUL or longer than `ValidMaxReplyToNameLength` (100), a name without an address, and an address that is not a single bare, printable-ASCII RFC 5322 address (`support@example.com`, not `Support <support@example.com>`) or not 3–254 characters long.
- `MailerSMTP` writes `Reply-To` after `To`; a name with special characters is quoted and a non-ASCII name is RFC 2047 encoded (`Reply-To: =?utf-8?q?Atenci=C3=B3n_al_Cliente?= <support@example.com>`). `MailerMailgun` sends the same value as the `h:Reply-To` field and `MailerResend` sends the bare address as `reply_to` (Resend documents the display-name form for `from` only, so `to` and `reply_to` carry bare addresses). A message without Reply-To is rendered exactly as before.
- Reply-To does not add a recipient, and `WithHeader("Reply-To", …)` stays refused, so there is one way to set it.

## Custom headers and a plain-text alternative

Bulk and campaign mail should carry one-click unsubscribe headers (RFC 8058) and a plain-text part beside the HTML one:

```go
content, err := mailer.NewMailContentBuilder().
	WithFromName("Newsletter").
	WithFromAddress("news@example.com").
	WithToName("Customer").
	WithToAddress("customer@example.com").
	WithMimeType(mailer.MimeTypeTextHTML).
	WithSubject("Spring update").
	WithBody("<p>Hello!</p>").
	WithTextBody("Hello!").
	WithHeader("List-Unsubscribe", "<https://example.com/unsubscribe?u=123>").
	WithHeader("List-Unsubscribe-Post", "List-Unsubscribe=One-Click").
	Build()
```

- `WithTextBody` requires `MimeTypeTextHTML`. With it, `MailerSMTP` sends `multipart/alternative`: the text part first, the HTML part last, both UTF-8 and quoted-printable, under a random boundary. Without it, the message is rendered exactly as before.
- `MailerMailgun` sends the text as the `text` field beside `html`, and each custom header as an `h:<Name>` field.
- `MailerResend` sends the text as `text` beside `html`, and the custom headers as its `headers` object. An HTML body without a text alternative sends no `text`, so Resend derives one.
- `WithHeader` keeps the order headers are added. `Build` rejects a name that is not an RFC 5322 field name (printable ASCII, no space or colon), an empty value, a value with CR/LF/NUL or non-ASCII bytes, a name given twice in any letter case, more than `ValidMaxHeaders` headers, and the fields the library sets or that would add a recipient: `From`, `To`, `Cc`, `Bcc`, `Subject`, `Date`, `Message-ID`, `MIME-Version`, `Reply-To` (use `WithReplyTo`), `Sender`, `Return-Path`, and every `Content-*` and `Resent-*` field.

```mermaid
flowchart TD
    B["Build()"] --> T{"TextBody set?"}
    T -- no --> S["single part<br/>Content-Type: text/plain or text/html<br/>(unchanged from v1.1.0)"]
    T -- yes --> M["multipart/alternative<br/>1. text/plain (quoted-printable)<br/>2. text/html (quoted-printable)"]
```

## Typed errors

Every `*MailerError` the library returns carries a `Kind`, so a caller can tell an operator *why* a send failed, in its own words, without parsing the message (which can quote addresses or the provider's reply):

```go
err := backend.Send(ctx, content)
switch mailer.KindOf(err) {
case mailer.KindAuth:
	// "The SMTP server rejected the username or password."
case mailer.KindTLS, mailer.KindTLSUnavailable:
	// "Could not set up an encrypted connection."
case mailer.KindRecipientRefused:
	var mErr *mailer.MailerError
	if errors.As(err, &mErr) && mErr.SMTPCode >= 400 && mErr.SMTPCode < 500 {
		// temporary: try again later
	}
case mailer.KindHTTPStatus:
	// mErr.StatusCode holds the HTTP status; mErr.ProviderCode holds
	// Resend's error name ("validation_error", "rate_limit_exceeded", ...).
}

if errors.Is(err, mailer.KindTimeout) { /* ... */ }
```

| Kind | When | Extra field |
| ---- | ---- | ----------- |
| `KindInvalidContent` | `Build()` rejected the message. | — |
| `KindInvalidConfig` | `NewMailerSMTP` / `NewMailerMailgun` / `NewMailerResend` rejected the configuration. | — |
| `KindConnect` | The dial failed or was refused (also by a `DialContext` hook), the SMTP greeting refused the session, or the HTTP request could not reach Mailgun or Resend. | `SMTPCode` for a greeting refusal |
| `KindTLS` | The TLS handshake failed (implicit TLS or STARTTLS), for example an unverifiable certificate. | — |
| `KindTLSUnavailable` | `RequireTLS` is set and the server does not offer STARTTLS, or credentials were not sent because the connection to a remote server is not encrypted. | — |
| `KindAuth` | The server refused SMTP authentication: `SMTPCode` 535 is rejected credentials, 502/503/504 that it does not accept AUTH or the mechanism. | `SMTPCode` |
| `KindSenderRefused` | The server refused `MAIL FROM`. | `SMTPCode` |
| `KindRecipientRefused` | The server refused `RCPT TO`. | `SMTPCode` |
| `KindMessageRefused` | The server refused `DATA` or the message itself. | `SMTPCode` |
| `KindProtocol` | Another SMTP exchange failed: `EHLO`/`HELO`, or `QUIT` after the message was accepted. | `SMTPCode` |
| `KindHTTPStatus` | Mailgun or Resend answered with a non-2xx status. | `StatusCode`; `ProviderCode` for Resend |
| `KindTimeout` | A deadline passed: the context's, `DialTimeout`, or the HTTP client's timeout. | — |
| `KindCanceled` | The context was canceled while sending. | — |
| `KindInternal` | A failure inside the library that no input should cause. | — |

`KindOf` also classifies the bare `context.Canceled` / `context.DeadlineExceeded` that `Send` returns when the context is already done before it starts. The kinds are stable strings, safe to log and store; new kinds may be added in minor releases, so keep a `default` case. `Message` and `Err` are unchanged.

## Custom transports

`MailContent` exposes read accessors (`FromName()`, `FromAddress()`, `ToName()`, `ToAddress()`, `ReplyToName()`, `ReplyToAddress()`, `MimeType()`, `Subject()`, `Body()`, `TextBody()`, `Headers()`), so any backend can implement `MailerService`:

```go
type ConsoleMailer struct{}

func (ConsoleMailer) Send(ctx context.Context, m mailer.MailContent) error {
	slog.Info("would send", "to", m.ToAddress(), "subject", m.Subject())
	return nil
}
```

See [docs/examples/custom-backend.md](docs/examples/custom-backend.md).

## Documentation

- [Docs overview](docs/README.md)
- [Production guide](docs/production-guide.md) — lifecycle, TLS, worker sizing, observability, testing.
- [Basic example](docs/examples/basic.md)
- [Custom backend example](docs/examples/custom-backend.md)
- [GoDoc reference](https://pkg.go.dev/github.com/slashdevops/mailer)

## Development

```sh
make test       # go test -race with coverage
make lint       # golangci-lint
make cover      # enforce the coverage threshold
```

See [CONTRIBUTING.md](CONTRIBUTING.md) and [DEVELOPMENT_GUIDELINES.md](DEVELOPMENT_GUIDELINES.md).

## Security

Report vulnerabilities per [SECURITY.md](SECURITY.md). The builder rejects header-injection attempts (CR/LF/NUL in header fields, and custom headers that would override a library-set field or add a recipient), and the SMTP backend supports `RequireTLS` to avoid sending credentials or content over unencrypted connections.

## License

Licensed under the Apache License 2.0. See [LICENSE](LICENSE).
