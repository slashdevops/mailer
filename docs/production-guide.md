# Production guide

This guide explains how to run `mailer` in production-grade services.

## 1. Architecture overview

The package is built around three layers:

1. **Message construction and validation** — `MailContentBuilder` produces an immutable, validated `MailContent`.
2. **A queue-backed worker service** — `MailService` accepts work asynchronously and dispatches it through a pool of workers.
3. **A pluggable transport** — any implementation of `MailerService`; the package ships `MailerSMTP`.

```mermaid
flowchart LR
    subgraph L1["1 · Construction"]
        B["MailContentBuilder"] --> C["MailContent<br/>(immutable, validated)"]
    end
    subgraph L2["2 · Queue + workers"]
        E["MailService.Enqueue"] --> Q(["buffered queue"])
        Q --> WP["worker pool"]
    end
    subgraph L3["3 · Transport"]
        I["MailerService.Send"]
    end
    C --> E
    WP --> I
    I --> S["SMTP / provider API"]

    classDef c fill:#dcfce7,stroke:#15803d,color:#000;
    class C c;
```

## 2. Service lifecycle

Create the service once at startup, start the workers, and stop them during shutdown.

```go
ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
defer stop()

backend, err := mailer.NewMailerSMTP(mailer.MailerSMTPConf{ /* ... */ })
if err != nil {
	return err
}

service, err := mailer.NewMailService(&mailer.MailServiceConfig{
	Ctx:         ctx,
	WorkerCount: 4,
	QueueSize:   256,
	Timeout:     30 * time.Second,
	Mailer:      backend,
})
if err != nil {
	return err
}

service.Start()
defer service.Stop() // graceful: drains the queue and waits for workers
```

### Shutdown semantics

| Action | Effect |
| ------ | ------ |
| `Stop()` | Stops accepting work, closes the queue, **drains queued messages**, waits for workers. Idempotent. |
| Cancel `Ctx` | Stops workers promptly **without** draining. Use for hard shutdown. |
| `Enqueue()` after `Stop()` | Returns `ErrServiceStopped`. |
| `Enqueue()` after `Ctx` cancelled | Returns the context error. |

`Start()`, `Stop()`, and `Enqueue()` are all safe for concurrent use.

```mermaid
stateDiagram-v2
    direction LR
    [*] --> Ready
    Ready --> Running: Start()
    Running --> Draining: Stop()
    Running --> Cancelled: ctx cancelled
    Draining --> Stopped: queue drained
    Cancelled --> Stopped: workers exit
    Stopped --> [*]
```

## 3. Back-pressure and queue sizing

The queue is a bounded, buffered channel with capacity `QueueSize` (defaults to `WorkerCount`). When it is full, `Enqueue` **blocks** until a worker frees a slot or the context is cancelled. This is deliberate back-pressure — the queue never grows unbounded.

```mermaid
flowchart TD
    A["Enqueue(content)"] --> B{"service<br/>stopped?"}
    B -- yes --> E1["return ErrServiceStopped"]
    B -- no --> C{"queue<br/>has room?"}
    C -- yes --> D["deliver to queue"] --> OK["return nil"]
    C -- no --> W{"wait for..."}
    W -- "slot frees" --> D
    W -- "ctx cancelled" --> E2["return ctx.Err()"]

    classDef err fill:#fecaca,stroke:#b91c1c,color:#000;
    classDef ok fill:#dcfce7,stroke:#15803d,color:#000;
    class E1,E2 err;
    class OK ok;
```

- Size `QueueSize` to absorb your expected burst without blocking request handlers.
- If you cannot tolerate blocking on the request path, enqueue from a background goroutine, or wrap `Enqueue` with a bounded `select`/timeout at the call site.

## 4. Worker sizing

Choose `WorkerCount` based on volume and remote latency:

- Small services: 2–4 workers.
- Medium services: 4–8 workers.
- High-throughput systems: 8+ workers, validated with load testing.

A good starting point is the SMTP concurrency your provider allows. Most providers rate-limit concurrent connections — do not exceed that.

## 5. Per-message timeout

Set `Timeout` to bound each `Send`. Every delivery then runs with a context derived from the worker context and cancelled after the deadline, so a slow or hung SMTP server cannot stall a worker indefinitely.

## 6. SMTP transport and TLS

`MailerSMTP` supports both TLS modes:

- **Implicit TLS (SMTPS)** — set `ImplicitTLS: true` (implied for port `465`). TLS is negotiated before any SMTP command.
- **STARTTLS** — on other ports the client upgrades the plaintext connection when the server advertises `STARTTLS`.

```mermaid
flowchart TD
    START(["Send()"]) --> DIAL["TCP dial: DialContext or net.Dialer<br/>(DialTimeout)"]
    DIAL --> IMP{"ImplicitTLS<br/>or port 465?"}
    IMP -- yes --> TLS["TLS handshake now"]
    IMP -- no --> EHLO
    TLS --> EHLO["EHLO LocalName"]
    EHLO --> HAS{"server offers<br/>STARTTLS?"}
    HAS -- "yes" --> STLS["StartTLS()"] --> AUTH
    HAS -- "no" --> REQ{"RequireTLS?"}
    REQ -- "yes" --> FAIL["fail: TLS required<br/>but unavailable"]
    REQ -- "no" --> AUTH
    AUTH{"credentials set?"} -- yes --> DOAUTH["AUTH PLAIN"] --> SEND
    AUTH -- no --> SEND["MAIL / RCPT / DATA / QUIT"]
    SEND --> DONE(["nil"])

    classDef sec fill:#bfdbfe,stroke:#1d4ed8,color:#000;
    classDef err fill:#fecaca,stroke:#b91c1c,color:#000;
    class TLS,STLS sec;
    class FAIL err;
```

Recommendations:

- Set `RequireTLS: true` so delivery fails instead of sending credentials or content over an unencrypted connection.
- Load credentials from environment variables or a secrets manager, never source control.
- Provide a custom `TLSConfig` only when you need pinning or a specific `MinVersion`; the default verifies the server against `SMTPHost` and requires TLS 1.2+.
- Tune `DialTimeout` to match your SLA and set `LocalName` if your provider validates the EHLO name.
- When the SMTP host comes from user input (an admin console, a tenant setting), set `DialContext` to a dialer that refuses private, loopback and link-local addresses, so the host cannot be pointed at internal services. The hook opens every connection: implicit TLS shakes hands on the connection it returns and STARTTLS upgrades it, and certificates are still verified against `SMTPHost`. `DialTimeout` still applies through the hook's context.

```go
backend, err := mailer.NewMailerSMTP(mailer.MailerSMTPConf{
	SMTPHost:    "smtp.example.com",
	SMTPPort:    587,
	Username:    os.Getenv("SMTP_USER"),
	Password:    os.Getenv("SMTP_PASS"),
	RequireTLS:  true,
	DialTimeout: 10 * time.Second,
	LocalName:   "app-1.example.com",
})
```

Refusing internal addresses with a `net.Dialer` `Control` function, which runs after DNS resolution for each address dialed:

```go
safeDialer := &net.Dialer{
	Control: func(_, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		ip := net.ParseIP(host)
		if ip == nil || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
			return fmt.Errorf("refusing to connect to %s", address)
		}
		return nil
	},
}

backend, err := mailer.NewMailerSMTP(mailer.MailerSMTPConf{
	SMTPHost:    hostFromConsole,
	SMTPPort:    587,
	RequireTLS:  true,
	DialContext: safeDialer.DialContext,
})
```

`Send` returns the refusal as a `*MailerError` ("failed to connect to SMTP server") that wraps the hook's error, so `errors.Is` finds it.

## 7. Content validation and injection safety

`Build()` validates sender/recipient names and addresses, MIME type, subject, and body lengths, and **rejects CR/LF and NUL bytes in header fields** to prevent SMTP header/command injection. Custom headers added with `WithHeader` are checked the same way: the name must be an RFC 5322 field name, the value printable ASCII without line breaks, and the fields the library sets or that would add a recipient (`From`, `To`, `Cc`, `Bcc`, `Subject`, `Date`, `Message-ID`, `MIME-Version`, `Reply-To`, `Sender`, `Return-Path`, `Content-*`, `Resent-*`) are refused in any letter case. Set Reply-To with `WithReplyTo(name, address)` instead: the address must be a single bare, printable-ASCII address of 3–254 characters, the name is optional (at most 100 characters, no CR/LF/NUL) and is RFC 2047 encoded when it is not ASCII. For bulk mail, add the RFC 8058 pair `List-Unsubscribe` and `List-Unsubscribe-Post: List-Unsubscribe=One-Click`, and a plain-text alternative with `WithTextBody`. Always construct messages through the builder rather than assembling raw content, and treat a `*MailerError` from `Build()` as a client-side validation failure (HTTP 4xx), not a server error.

## 8. Error handling

- `Enqueue` errors mean the service is stopped (`ErrServiceStopped`) or the context is cancelled — surface them to the caller.
- `Send` errors are logged by the workers via `slog`. All transport errors are `*MailerError` and wrap the underlying cause, so `errors.Is`/`errors.As` work.
- Each `*MailerError` has a `Kind` that says what failed, so you can react or explain without parsing `Message` (which may quote addresses or the provider's reply). `SMTPCode` holds the SMTP server's reply code when it refused a command (4xx is temporary, 5xx permanent) `StatusCode` holds the HTTP API's status, and `ProviderCode` holds Resend's error name. `mailer.KindOf(err)` returns the kind of any `Send` error, including the bare context error returned when the context is done before `Send` starts.

```go
var mErr *mailer.MailerError
if errors.As(err, &mErr) {
	slog.Warn("send failed", "kind", mErr.Kind, "smtp_code", mErr.SMTPCode, "http_status", mErr.StatusCode)
}

switch mailer.KindOf(err) {
case mailer.KindAuth:
	// wrong credentials: tell the admin, do not retry
case mailer.KindTimeout, mailer.KindConnect:
	// network: retry with back-off
}
if errors.Is(err, mailer.KindRecipientRefused) { /* ... */ }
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

If you need per-message success/failure handling (retries, dead-letter queues), implement it inside a custom `MailerService` that wraps `MailerSMTP`.

## 9. Observability

The package logs through the standard `log/slog` default logger. Configure a handler at startup:

```go
slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})))
```

Track, from your own instrumentation around `Enqueue`/`Send`: queue occupancy, enqueue rejections, send failures, and send latency.

## 10. Testing

The package ships unit tests covering the builder, service lifecycle, concurrency (with `-race`), and the SMTP transport against an in-process SMTP server (plain, STARTTLS, and implicit TLS). For your integration, add tests for:

- graceful shutdown with messages still queued,
- rejection of `Enqueue` after `Stop`,
- context cancellation during send,
- transport errors from your provider.

Use a mock `MailerService` for fast unit tests and a container such as [MailHog](https://github.com/mailhog/MailHog) for local end-to-end runs.

## 11. Deployment checklist

- [ ] SMTP credentials are loaded from a secret store.
- [ ] `RequireTLS` is enabled.
- [ ] `WorkerCount` and `QueueSize` are tuned for your workload and provider limits.
- [ ] `Timeout` is set to bound individual sends.
- [ ] The application has a graceful shutdown path that calls `Stop()`.
- [ ] A `slog` handler is configured and logs are shipped.
- [ ] You can observe queue depth and failure rates.
