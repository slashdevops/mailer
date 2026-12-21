package mailer

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// resendCaptured is what the fake Resend endpoint saw.
type resendCaptured struct {
	header http.Header
	body   map[string]any
	method string
	path   string
	calls  int
}

// resendServer stands in for Resend's send-email endpoint, recording the
// request and answering with the status and body the test asks for.
func resendServer(t *testing.T, status int, body string) (*httptest.Server, *resendCaptured) {
	t.Helper()

	got := &resendCaptured{}

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.calls++
		got.method = r.Method
		got.path = r.URL.Path
		got.header = r.Header.Clone()

		raw, _ := io.ReadAll(r.Body)
		got.body = nil
		_ = json.Unmarshal(raw, &got.body)

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)

	return srv, got
}

func newTestResend(t *testing.T, srv *httptest.Server, conf MailerResendConf) *MailerResend {
	t.Helper()

	conf.APIURL = srv.URL + "/emails"
	conf.HTTPClient = srv.Client()
	if conf.APIKey == "" {
		conf.APIKey = "re_test_secret"
	}

	m, err := NewMailerResend(conf)
	if err != nil {
		t.Fatalf("NewMailerResend: %v", err)
	}

	return m
}

const resendOK = `{"id":"49a3999c-0ce1-4ea6-ab68-afcd6dc2e794"}`

func TestMailerResendSendsTheDocumentedRequest(t *testing.T) {
	srv, got := resendServer(t, http.StatusOK, resendOK)

	if err := newTestResend(t, srv, MailerResendConf{}).Send(t.Context(), testMailContent(t)); err != nil {
		t.Fatalf("Send: %v", err)
	}

	if got.method != http.MethodPost || got.path != "/emails" {
		t.Errorf("request = %s %s, want POST /emails", got.method, got.path)
	}
	if v := got.header.Get("Authorization"); v != "Bearer re_test_secret" {
		t.Errorf("Authorization = %q", v)
	}
	if v := got.header.Get("Content-Type"); v != "application/json" {
		t.Errorf("Content-Type = %q", v)
	}
	if v := got.header.Get("User-Agent"); v != DefaultResendUserAgent {
		t.Errorf("User-Agent = %q, want %q", v, DefaultResendUserAgent)
	}
	if v := got.header.Get("Idempotency-Key"); v != "" {
		t.Errorf("Idempotency-Key = %q, want none", v)
	}

	want := map[string]any{
		"from":    "Test Sender <sender@example.com>",
		"to":      []any{"recipient@example.com"},
		"subject": "Basic Send Test",
		"text":    "This is a basic test.",
	}
	if len(got.body) != len(want) {
		t.Errorf("body = %v, want exactly %v", got.body, want)
	}
	for k, v := range want {
		gotJSON, _ := json.Marshal(got.body[k])
		wantJSON, _ := json.Marshal(v)
		if string(gotJSON) != string(wantJSON) {
			t.Errorf("body[%q] = %s, want %s", k, gotJSON, wantJSON)
		}
	}
}

func TestMailerResendSendsHTMLTextReplyToAndHeaders(t *testing.T) {
	srv, got := resendServer(t, http.StatusOK, resendOK)

	content, err := NewMailContentBuilder().
		WithFromName("Climakers, Inc.").
		WithFromAddress("news@example.com").
		WithToName("Customer").
		WithToAddress("customer@example.com").
		WithReplyTo("Support", "support@example.com").
		WithMimeType(MimeTypeTextHTML).
		WithSubject("Hello").
		WithBody("<p>Hello</p>").
		WithTextBody("Hello").
		WithHeader("List-Unsubscribe", "<https://example.com/u>").
		WithHeader("List-Unsubscribe-Post", "List-Unsubscribe=One-Click").
		Build()
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	if err := newTestResend(t, srv, MailerResendConf{UserAgent: "svc/1.0"}).Send(t.Context(), content); err != nil {
		t.Fatalf("Send: %v", err)
	}

	if got.body["from"] != `"Climakers, Inc." <news@example.com>` {
		t.Errorf("from = %v", got.body["from"])
	}
	if got.body["html"] != "<p>Hello</p>" || got.body["text"] != "Hello" {
		t.Errorf("html, text = %v, %v", got.body["html"], got.body["text"])
	}
	if got.body["reply_to"] != "support@example.com" {
		t.Errorf("reply_to = %v", got.body["reply_to"])
	}
	headers, _ := got.body["headers"].(map[string]any)
	if headers["List-Unsubscribe"] != "<https://example.com/u>" || headers["List-Unsubscribe-Post"] != "List-Unsubscribe=One-Click" || len(headers) != 2 {
		t.Errorf("headers = %v", got.body["headers"])
	}
	if v := got.header.Get("User-Agent"); v != "svc/1.0" {
		t.Errorf("User-Agent = %q", v)
	}
}

func TestMailerResendHTMLWithoutTextSendsNoTextField(t *testing.T) {
	srv, got := resendServer(t, http.StatusOK, resendOK)

	content, err := NewMailContentBuilder().
		WithFromName("Sender").WithFromAddress("sender@example.com").
		WithToName("Recipient").WithToAddress("recipient@example.com").
		WithMimeType(MimeTypeTextHTML).WithSubject("s").WithBody("<b>x</b>").
		Build()
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	if err := newTestResend(t, srv, MailerResendConf{}).Send(t.Context(), content); err != nil {
		t.Fatalf("Send: %v", err)
	}

	if _, ok := got.body["text"]; ok {
		t.Errorf("text sent: %v", got.body["text"])
	}
	if _, ok := got.body["headers"]; ok {
		t.Errorf("headers sent: %v", got.body["headers"])
	}
	if _, ok := got.body["reply_to"]; ok {
		t.Errorf("reply_to sent: %v", got.body["reply_to"])
	}
}

func TestMailerResendSendsTheIdempotencyKey(t *testing.T) {
	srv, got := resendServer(t, http.StatusOK, resendOK)

	ctx := WithIdempotencyKey(t.Context(), "outbox/42")
	if err := newTestResend(t, srv, MailerResendConf{}).Send(ctx, testMailContent(t)); err != nil {
		t.Fatalf("Send: %v", err)
	}

	if v := got.header.Get("Idempotency-Key"); v != "outbox/42" {
		t.Errorf("Idempotency-Key = %q, want outbox/42", v)
	}
}

func TestMailerResendRefusesABadIdempotencyKey(t *testing.T) {
	srv, got := resendServer(t, http.StatusOK, resendOK)
	m := newTestResend(t, srv, MailerResendConf{})

	for name, key := range map[string]string{
		"empty":     "",
		"too long":  strings.Repeat("k", ValidMaxIdempotencyKeyLength+1),
		"CRLF":      "a\r\nX-Evil: 1",
		"non-ASCII": "clé",
	} {
		t.Run(name, func(t *testing.T) {
			err := m.Send(WithIdempotencyKey(t.Context(), key), testMailContent(t))
			if KindOf(err) != KindInvalidContent {
				t.Fatalf("KindOf(%v) = %q, want %q", err, KindOf(err), KindInvalidContent)
			}
		})
	}

	if got.calls != 0 {
		t.Errorf("the server was called %d times", got.calls)
	}
}

func TestIdempotencyKeyFrom(t *testing.T) {
	if _, ok := IdempotencyKeyFrom(context.Background()); ok {
		t.Error("a bare context has a key")
	}
	if k, ok := IdempotencyKeyFrom(WithIdempotencyKey(context.Background(), "k1")); !ok || k != "k1" {
		t.Errorf("IdempotencyKeyFrom = %q, %v", k, ok)
	}
}

func TestMailerResendReportsAnAPIFailure(t *testing.T) {
	cases := []struct {
		name     string
		body     string
		wantCode string
		wantText string
		status   int
	}{
		// The bad-key body is the one api.resend.com returned on 2026-12-21.
		{"bad key", `{"message":"API key is invalid","name":"validation_error","statusCode":401}`, "validation_error", "Resend returned 401 (validation_error)", http.StatusUnauthorized},
		{"unverified domain", `{"statusCode":403,"message":"The example.com domain is not verified.","name":"validation_error"}`, "validation_error", "Resend returned 403 (validation_error)", http.StatusForbidden},
		{"rate limit", `{"statusCode":429,"message":"Too many requests.","name":"rate_limit_exceeded"}`, "rate_limit_exceeded", "Resend returned 429 (rate_limit_exceeded)", http.StatusTooManyRequests},
		{"not JSON", `<html>bad gateway</html>`, "", "Resend returned 502", http.StatusBadGateway},
		{"empty", ``, "", "Resend returned 500", http.StatusInternalServerError},
		{"odd name", `{"name":"bad\nname"}`, "", "Resend returned 400", http.StatusBadRequest},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := resendServer(t, tc.status, tc.body)

			err := newTestResend(t, srv, MailerResendConf{}).Send(t.Context(), testMailContent(t))

			var mErr *MailerError
			if !errors.As(err, &mErr) {
				t.Fatalf("error %T %v is not a *MailerError", err, err)
			}
			if mErr.Kind != KindHTTPStatus || mErr.StatusCode != tc.status || mErr.ProviderCode != tc.wantCode {
				t.Errorf("Kind, StatusCode, ProviderCode = %q, %d, %q; want %q, %d, %q",
					mErr.Kind, mErr.StatusCode, mErr.ProviderCode, KindHTTPStatus, tc.status, tc.wantCode)
			}
			if err.Error() != tc.wantText {
				t.Errorf("Error() = %q, want %q", err.Error(), tc.wantText)
			}
		})
	}
}

// Resend's message can quote the recipient; the error must not.
func TestMailerResendNeverQuotesTheProviderMessage(t *testing.T) {
	srv, _ := resendServer(t, http.StatusForbidden,
		`{"statusCode":403,"name":"validation_error","message":"You can only send testing emails to your own email address (recipient@example.com)."}`)

	err := newTestResend(t, srv, MailerResendConf{}).Send(t.Context(), testMailContent(t))
	if err == nil || strings.Contains(err.Error(), "recipient@example.com") {
		t.Fatalf("error = %v, want it without the address", err)
	}
}

func TestMailerResendDropsAnOverlongErrorName(t *testing.T) {
	srv, _ := resendServer(t, http.StatusBadRequest, `{"name":"`+strings.Repeat("n", maxResendErrorName+1)+`"}`)

	var mErr *MailerError
	if err := newTestResend(t, srv, MailerResendConf{}).Send(t.Context(), testMailContent(t)); !errors.As(err, &mErr) || mErr.ProviderCode != "" {
		t.Fatalf("error = %v, want no ProviderCode", err)
	}
}

func TestMailerResendNeverPutsTheKeyInAnError(t *testing.T) {
	srv, _ := resendServer(t, http.StatusUnauthorized, `{"name":"validation_error","message":"API key is invalid"}`)
	srv.Close() // force a connection failure, whose error names the URL

	m, err := NewMailerResend(MailerResendConf{APIURL: srv.URL + "/emails", APIKey: "re_super_secret", HTTPClient: srv.Client()})
	if err != nil {
		t.Fatalf("NewMailerResend: %v", err)
	}

	err = m.Send(t.Context(), testMailContent(t))
	if err == nil {
		t.Fatal("Send succeeded against a closed server")
	}
	if KindOf(err) != KindConnect {
		t.Errorf("KindOf = %q, want %q", KindOf(err), KindConnect)
	}
	if strings.Contains(err.Error(), "re_super_secret") {
		t.Errorf("error quotes the key: %v", err)
	}
}

func TestMailerResendHonoursACancelledContext(t *testing.T) {
	srv, got := resendServer(t, http.StatusOK, resendOK)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	err := newTestResend(t, srv, MailerResendConf{}).Send(ctx, testMailContent(t))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Send = %v, want context.Canceled", err)
	}
	if got.calls != 0 {
		t.Errorf("the server was called %d times", got.calls)
	}
}

func TestNewMailerResendDefaults(t *testing.T) {
	m, err := NewMailerResend(MailerResendConf{APIKey: "re_x"})
	if err != nil {
		t.Fatalf("NewMailerResend: %v", err)
	}
	if m.apiURL != DefaultResendAPIURL || m.userAgent != DefaultResendUserAgent {
		t.Errorf("apiURL, userAgent = %q, %q", m.apiURL, m.userAgent)
	}
	if m.client == nil || m.client.Timeout != DefaultResendTimeout {
		t.Errorf("client = %+v, want a client with DefaultResendTimeout", m.client)
	}
}

func TestNewMailerResendRejectsBadConfiguration(t *testing.T) {
	cases := map[string]MailerResendConf{
		"no key":          {},
		"key too long":    {APIKey: strings.Repeat("k", ValidMaxResendAPIKeyLength+1)},
		"key with CRLF":   {APIKey: "re_x\r\nX: y"},
		"plain HTTP":      {APIKey: "re_x", APIURL: "http://api.resend.com/emails"},
		"relative URL":    {APIKey: "re_x", APIURL: "/emails"},
		"unparsable URL":  {APIKey: "re_x", APIURL: "https://[::1"},
		"user agent CRLF": {APIKey: "re_x", UserAgent: "a\r\nb"},
		"user agent long": {APIKey: "re_x", UserAgent: strings.Repeat("u", ValidMaxResendUserAgentLength+1)},
	}

	for name, conf := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := NewMailerResend(conf)
			if KindOf(err) != KindInvalidConfig {
				t.Fatalf("KindOf(%v) = %q, want %q", err, KindOf(err), KindInvalidConfig)
			}
			if conf.APIKey != "" && strings.Contains(err.Error(), conf.APIKey) && len(conf.APIKey) > 4 {
				t.Errorf("error quotes the key: %v", err)
			}
		})
	}
}
