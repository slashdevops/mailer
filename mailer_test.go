package mailer

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestMailContentBuilder_Build_Valid(t *testing.T) {
	content, err := NewMailContentBuilder().
		WithFromName("John Doe").
		WithFromAddress("john.doe@example.com").
		WithToName("Jane Doe").
		WithToAddress("jane.doe@example.com").
		WithMimeType(MimeTypeTextPlain).
		WithSubject("Test Subject").
		WithBody("Test Body").
		Build()
	if err != nil {
		t.Fatalf("Expected no error, but got: %v", err)
	}

	// Exercise the exported accessors that external transports rely on.
	if got := content.FromName(); got != "John Doe" {
		t.Errorf("FromName() = %q, want %q", got, "John Doe")
	}
	if got := content.FromAddress(); got != "john.doe@example.com" {
		t.Errorf("FromAddress() = %q, want %q", got, "john.doe@example.com")
	}
	if got := content.ToName(); got != "Jane Doe" {
		t.Errorf("ToName() = %q, want %q", got, "Jane Doe")
	}
	if got := content.ToAddress(); got != "jane.doe@example.com" {
		t.Errorf("ToAddress() = %q, want %q", got, "jane.doe@example.com")
	}
	if got := content.MimeType(); got != MimeTypeTextPlain {
		t.Errorf("MimeType() = %q, want %q", got, MimeTypeTextPlain)
	}
	if got := content.Subject(); got != "Test Subject" {
		t.Errorf("Subject() = %q, want %q", got, "Test Subject")
	}
	if got := content.Body(); got != "Test Body" {
		t.Errorf("Body() = %q, want %q", got, "Test Body")
	}
}

func TestMailContentBuilder_DefaultsToTextPlain(t *testing.T) {
	content, err := NewMailContentBuilder().
		WithFromName("John Doe").
		WithFromAddress("john.doe@example.com").
		WithToName("Jane Doe").
		WithToAddress("jane.doe@example.com").
		WithSubject("Test Subject").
		WithBody("Test Body").
		Build()
	if err != nil {
		t.Fatalf("Expected no error, but got: %v", err)
	}
	if content.MimeType() != MimeTypeTextPlain {
		t.Errorf("expected default MIME type text/plain, got %q", content.MimeType())
	}
}

func TestMailContentBuilder_Build_Invalid(t *testing.T) {
	validBuilder := func() *MailContentBuilder {
		return NewMailContentBuilder().
			WithFromName("John Doe").
			WithFromAddress("john.doe@example.com").
			WithToName("Jane Doe").
			WithToAddress("jane.doe@example.com").
			WithMimeType(MimeTypeTextPlain).
			WithSubject("Test Subject").
			WithBody("Test Body")
	}

	testCases := []struct {
		name          string
		modifier      func(*MailContentBuilder)
		expectedError string
	}{
		{
			name:          "FromName too short",
			modifier:      func(b *MailContentBuilder) { b.WithFromName("") },
			expectedError: fmt.Sprintf("fromName must be between %d and %d characters", ValidMinFromNameLength, ValidMaxFromNameLength),
		},
		{
			name:          "FromName too long",
			modifier:      func(b *MailContentBuilder) { b.WithFromName(strings.Repeat("a", ValidMaxFromNameLength+1)) },
			expectedError: fmt.Sprintf("fromName must be between %d and %d characters", ValidMinFromNameLength, ValidMaxFromNameLength),
		},
		{
			name:          "FromName with newline",
			modifier:      func(b *MailContentBuilder) { b.WithFromName("Evil\r\nBcc: victim@example.com") },
			expectedError: "fromName must not contain line breaks or null bytes",
		},
		{
			name:          "FromAddress too short",
			modifier:      func(b *MailContentBuilder) { b.WithFromAddress("a") },
			expectedError: fmt.Sprintf("fromAddress must be between %d and %d characters", ValidMinFromAddressLength, ValidMaxFromAddressLength),
		},
		{
			name:          "FromAddress invalid",
			modifier:      func(b *MailContentBuilder) { b.WithFromAddress("not-an-email") },
			expectedError: "fromAddress must be a valid email address",
		},
		{
			name:          "ToName too short",
			modifier:      func(b *MailContentBuilder) { b.WithToName("") },
			expectedError: fmt.Sprintf("toName must be between %d and %d characters", ValidMinToNameLength, ValidMaxToNameLength),
		},
		{
			name:          "ToName with newline",
			modifier:      func(b *MailContentBuilder) { b.WithToName("Bob\nSubject: hijacked") },
			expectedError: "toName must not contain line breaks or null bytes",
		},
		{
			name:          "ToAddress invalid",
			modifier:      func(b *MailContentBuilder) { b.WithToAddress("nope") },
			expectedError: "toAddress must be a valid email address",
		},
		{
			name:          "Invalid MimeType",
			modifier:      func(b *MailContentBuilder) { b.WithMimeTypeAsString("application/json") },
			expectedError: fmt.Sprintf("mimeType must be one of the following: %s", ValidMimeType),
		},
		{
			name:          "Subject too short",
			modifier:      func(b *MailContentBuilder) { b.WithSubject("") },
			expectedError: fmt.Sprintf("subject must be between %d and %d characters", ValidMinSubjectLength, ValidMaxSubjectLength),
		},
		{
			name:          "Subject too long",
			modifier:      func(b *MailContentBuilder) { b.WithSubject(strings.Repeat("a", ValidMaxSubjectLength+1)) },
			expectedError: fmt.Sprintf("subject must be between %d and %d characters", ValidMinSubjectLength, ValidMaxSubjectLength),
		},
		{
			name:          "Subject with newline",
			modifier:      func(b *MailContentBuilder) { b.WithSubject("Hi\r\nInjected: yes") },
			expectedError: "subject must not contain line breaks or null bytes",
		},
		{
			name:          "Body too short",
			modifier:      func(b *MailContentBuilder) { b.WithBody("") },
			expectedError: fmt.Sprintf("body must be between %d and %d characters", ValidMinBodyLength, ValidMaxBodyLength),
		},
		{
			name:          "Body too long",
			modifier:      func(b *MailContentBuilder) { b.WithBody(strings.Repeat("a", ValidMaxBodyLength+1)) },
			expectedError: fmt.Sprintf("body must be between %d and %d characters", ValidMinBodyLength, ValidMaxBodyLength),
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			builder := validBuilder()
			tc.modifier(builder)
			_, err := builder.Build()

			if err == nil {
				t.Fatalf("Expected error %q, but got nil", tc.expectedError)
			}
			var mailerErr *MailerError
			if !errors.As(err, &mailerErr) {
				t.Fatalf("Expected *MailerError, but got %T", err)
			}
			if mailerErr.Message != tc.expectedError {
				t.Errorf("Expected error message %q, but got %q", tc.expectedError, mailerErr.Message)
			}
		})
	}
}

func TestMailerError_Error(t *testing.T) {
	err := &MailerError{Message: "boom"}
	if err.Error() != "boom" {
		t.Errorf("Error() = %q, want %q", err.Error(), "boom")
	}

	wrapped := &MailerError{Message: "outer", Err: errors.New("inner")}
	if wrapped.Error() != "outer: inner" {
		t.Errorf("Error() = %q, want %q", wrapped.Error(), "outer: inner")
	}
	if !errors.Is(wrapped, wrapped.Err) {
		t.Error("expected errors.Is to unwrap to the inner error")
	}
}

func TestMimeType_IsValid(t *testing.T) {
	cases := map[MimeType]bool{
		MimeTypeTextPlain:    true,
		MimeTypeTextHTML:     true,
		MimeType("text/xml"): false,
		MimeType(""):         false,
	}
	for mt, want := range cases {
		if got := mt.IsValid(); got != want {
			t.Errorf("MimeType(%q).IsValid() = %v, want %v", mt, got, want)
		}
	}
	if MimeTypeTextHTML.String() != "text/html" {
		t.Errorf("String() = %q, want %q", MimeTypeTextHTML.String(), "text/html")
	}
}

// htmlBuilder returns a builder for a valid HTML message, the shape that
// accepts a text alternative.
func htmlBuilder() *MailContentBuilder {
	return NewMailContentBuilder().
		WithFromName("John Doe").
		WithFromAddress("john.doe@example.com").
		WithToName("Jane Doe").
		WithToAddress("jane.doe@example.com").
		WithMimeType(MimeTypeTextHTML).
		WithSubject("Test Subject").
		WithBody("<p>Test Body</p>")
}

func TestMailContentBuilder_HeadersAndTextBody_Valid(t *testing.T) {
	maxHeaders := func(b *MailContentBuilder) {
		for i := range ValidMaxHeaders {
			b.WithHeader(fmt.Sprintf("X-H%d", i), "v")
		}
	}

	tests := []struct {
		name     string
		modifier func(*MailContentBuilder)
		want     []Header
		wantText string
	}{
		{
			name:     "no headers",
			modifier: func(*MailContentBuilder) {},
		},
		{
			name: "RFC 8058 one-click unsubscribe, order and case preserved",
			modifier: func(b *MailContentBuilder) {
				b.WithHeader("List-Unsubscribe", "<https://example.com/u?t=abc>, <mailto:u@example.com>").
					WithHeader("List-Unsubscribe-Post", "List-Unsubscribe=One-Click")
			},
			want: []Header{
				{Name: "List-Unsubscribe", Value: "<https://example.com/u?t=abc>, <mailto:u@example.com>"},
				{Name: "List-Unsubscribe-Post", Value: "List-Unsubscribe=One-Click"},
			},
		},
		{
			name:     "every ftext character in the name",
			modifier: func(b *MailContentBuilder) { b.WithHeader("X-!#$%&'*+.^_`|~09azAZ", "v") },
			want:     []Header{{Name: "X-!#$%&'*+.^_`|~09azAZ", Value: "v"}},
		},
		{
			name:     "value with colon, tab and surrounding spaces",
			modifier: func(b *MailContentBuilder) { b.WithHeader("X-Note", " a: b\tc ") },
			want:     []Header{{Name: "X-Note", Value: " a: b\tc "}},
		},
		{
			name: "name and value at their maximum length",
			modifier: func(b *MailContentBuilder) {
				b.WithHeader(strings.Repeat("N", ValidMaxHeaderNameLength), strings.Repeat("v", ValidMaxHeaderValueLength))
			},
			want: []Header{{Name: strings.Repeat("N", ValidMaxHeaderNameLength), Value: strings.Repeat("v", ValidMaxHeaderValueLength)}},
		},
		{
			name:     "text alternative",
			modifier: func(b *MailContentBuilder) { b.WithTextBody("Test Body") },
			wantText: "Test Body",
		},
		{
			name:     "empty text alternative means none",
			modifier: func(b *MailContentBuilder) { b.WithTextBody("") },
		},
		{
			name:     "text alternative at the maximum length",
			modifier: func(b *MailContentBuilder) { b.WithTextBody(strings.Repeat("t", ValidMaxBodyLength)) },
			wantText: strings.Repeat("t", ValidMaxBodyLength),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			b := htmlBuilder()
			tc.modifier(b)
			content, err := b.Build()
			if err != nil {
				t.Fatalf("Build: %v", err)
			}
			if got := content.Headers(); !slices.Equal(got, tc.want) {
				t.Errorf("Headers() = %q, want %q", got, tc.want)
			}
			if got := content.TextBody(); got != tc.wantText {
				t.Errorf("TextBody() = %q, want %q", got, tc.wantText)
			}
		})
	}

	t.Run("ValidMaxHeaders headers", func(t *testing.T) {
		b := htmlBuilder()
		maxHeaders(b)
		content, err := b.Build()
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		if got := len(content.Headers()); got != ValidMaxHeaders {
			t.Errorf("len(Headers()) = %d, want %d", got, ValidMaxHeaders)
		}
	})
}

func TestMailContentBuilder_HeadersAndTextBody_Invalid(t *testing.T) {
	lengthErr := func(field string, minLen, maxLen int) string {
		return fmt.Sprintf("%s must be between %d and %d characters", field, minLen, maxLen)
	}
	nameErr := func(name string) string {
		return fmt.Sprintf("header name %q must be printable ASCII without spaces or colons", name)
	}
	reservedErr := func(name string) string {
		return fmt.Sprintf("header %q is set by the mailer and cannot be overridden", name)
	}
	valueField := `header "X-Test" value`

	tests := []struct {
		name     string
		mimeType MimeType
		modifier func(*MailContentBuilder)
		wantErr  string
	}{
		{name: "empty name", modifier: func(b *MailContentBuilder) { b.WithHeader("", "v") }, wantErr: lengthErr("header name", ValidMinHeaderNameLength, ValidMaxHeaderNameLength)},
		{name: "name too long", modifier: func(b *MailContentBuilder) { b.WithHeader(strings.Repeat("N", ValidMaxHeaderNameLength+1), "v") }, wantErr: lengthErr("header name", ValidMinHeaderNameLength, ValidMaxHeaderNameLength)},
		{name: "name with space", modifier: func(b *MailContentBuilder) { b.WithHeader("X Test", "v") }, wantErr: nameErr("X Test")},
		{name: "name with colon", modifier: func(b *MailContentBuilder) { b.WithHeader("X-Test:", "v") }, wantErr: nameErr("X-Test:")},
		{name: "name with tab", modifier: func(b *MailContentBuilder) { b.WithHeader("X\tTest", "v") }, wantErr: nameErr("X\tTest")},
		{name: "name with CRLF injection", modifier: func(b *MailContentBuilder) { b.WithHeader("X-Test\r\nBcc", "v") }, wantErr: nameErr("X-Test\r\nBcc")},
		{name: "name with NUL", modifier: func(b *MailContentBuilder) { b.WithHeader("X-\x00", "v") }, wantErr: nameErr("X-\x00")},
		{name: "name with DEL", modifier: func(b *MailContentBuilder) { b.WithHeader("X-\x7f", "v") }, wantErr: nameErr("X-\x7f")},
		{name: "name with non-ASCII", modifier: func(b *MailContentBuilder) { b.WithHeader("X-Año", "v") }, wantErr: nameErr("X-Año")},
		{name: "reserved From", modifier: func(b *MailContentBuilder) { b.WithHeader("From", "v") }, wantErr: reservedErr("From")},
		{name: "reserved To lower case", modifier: func(b *MailContentBuilder) { b.WithHeader("to", "v") }, wantErr: reservedErr("to")},
		{name: "reserved Cc", modifier: func(b *MailContentBuilder) { b.WithHeader("CC", "v") }, wantErr: reservedErr("CC")},
		{name: "reserved Bcc", modifier: func(b *MailContentBuilder) { b.WithHeader("bCc", "v") }, wantErr: reservedErr("bCc")},
		{name: "reserved Subject", modifier: func(b *MailContentBuilder) { b.WithHeader("SUBJECT", "v") }, wantErr: reservedErr("SUBJECT")},
		{name: "reserved Date", modifier: func(b *MailContentBuilder) { b.WithHeader("Date", "v") }, wantErr: reservedErr("Date")},
		{name: "reserved Message-ID", modifier: func(b *MailContentBuilder) { b.WithHeader("Message-Id", "v") }, wantErr: reservedErr("Message-Id")},
		{name: "reserved MIME-Version", modifier: func(b *MailContentBuilder) { b.WithHeader("Mime-Version", "v") }, wantErr: reservedErr("Mime-Version")},
		{name: "reserved Reply-To", modifier: func(b *MailContentBuilder) { b.WithHeader("Reply-To", "v") }, wantErr: reservedErr("Reply-To")},
		{name: "reserved Sender", modifier: func(b *MailContentBuilder) { b.WithHeader("Sender", "v") }, wantErr: reservedErr("Sender")},
		{name: "reserved Return-Path", modifier: func(b *MailContentBuilder) { b.WithHeader("Return-Path", "v") }, wantErr: reservedErr("Return-Path")},
		{name: "reserved Content-Type", modifier: func(b *MailContentBuilder) { b.WithHeader("content-type", "v") }, wantErr: reservedErr("content-type")},
		{name: "reserved Content-Transfer-Encoding", modifier: func(b *MailContentBuilder) { b.WithHeader("Content-Transfer-Encoding", "v") }, wantErr: reservedErr("Content-Transfer-Encoding")},
		{name: "reserved Content-Disposition", modifier: func(b *MailContentBuilder) { b.WithHeader("Content-Disposition", "v") }, wantErr: reservedErr("Content-Disposition")},
		{name: "reserved Resent-To", modifier: func(b *MailContentBuilder) { b.WithHeader("Resent-To", "v") }, wantErr: reservedErr("Resent-To")},
		{name: "empty value", modifier: func(b *MailContentBuilder) { b.WithHeader("X-Test", "") }, wantErr: lengthErr(valueField, ValidMinHeaderValueLength, ValidMaxHeaderValueLength)},
		{name: "value too long", modifier: func(b *MailContentBuilder) { b.WithHeader("X-Test", strings.Repeat("v", ValidMaxHeaderValueLength+1)) }, wantErr: lengthErr(valueField, ValidMinHeaderValueLength, ValidMaxHeaderValueLength)},
		{name: "value with CR", modifier: func(b *MailContentBuilder) { b.WithHeader("X-Test", "a\rb") }, wantErr: valueField + " must not contain line breaks or null bytes"},
		{name: "value with LF", modifier: func(b *MailContentBuilder) { b.WithHeader("X-Test", "a\nb") }, wantErr: valueField + " must not contain line breaks or null bytes"},
		{name: "value with NUL", modifier: func(b *MailContentBuilder) { b.WithHeader("X-Test", "a\x00b") }, wantErr: valueField + " must not contain line breaks or null bytes"},
		{name: "value with Bcc injection", modifier: func(b *MailContentBuilder) { b.WithHeader("X-Test", "x\r\nBcc: victim@example.com") }, wantErr: valueField + " must not contain line breaks or null bytes"},
		{name: "value with control character", modifier: func(b *MailContentBuilder) { b.WithHeader("X-Test", "a\x01b") }, wantErr: valueField + " must contain only printable ASCII characters"},
		{name: "value with DEL", modifier: func(b *MailContentBuilder) { b.WithHeader("X-Test", "a\x7fb") }, wantErr: valueField + " must contain only printable ASCII characters"},
		{name: "value with non-ASCII", modifier: func(b *MailContentBuilder) { b.WithHeader("X-Test", "café") }, wantErr: valueField + " must contain only printable ASCII characters"},
		{
			name:     "duplicate name",
			modifier: func(b *MailContentBuilder) { b.WithHeader("X-Test", "a").WithHeader("X-Test", "b") },
			wantErr:  `header "X-Test" is set more than once`,
		},
		{
			name:     "duplicate name in another case",
			modifier: func(b *MailContentBuilder) { b.WithHeader("X-Test", "a").WithHeader("x-test", "b") },
			wantErr:  `header "x-test" is set more than once`,
		},
		{
			name: "too many headers",
			modifier: func(b *MailContentBuilder) {
				for i := range ValidMaxHeaders + 1 {
					b.WithHeader(fmt.Sprintf("X-H%d", i), "v")
				}
			},
			wantErr: fmt.Sprintf("at most %d custom headers are allowed", ValidMaxHeaders),
		},
		{
			name:     "text alternative on a text/plain body",
			mimeType: MimeTypeTextPlain,
			modifier: func(b *MailContentBuilder) { b.WithTextBody("text") },
			wantErr:  "textBody requires mimeType text/html",
		},
		{
			name:     "text alternative too long",
			modifier: func(b *MailContentBuilder) { b.WithTextBody(strings.Repeat("t", ValidMaxBodyLength+1)) },
			wantErr:  lengthErr("textBody", ValidMinBodyLength, ValidMaxBodyLength),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			b := htmlBuilder()
			if tc.mimeType != "" {
				b.WithMimeType(tc.mimeType)
			}
			tc.modifier(b)

			_, err := b.Build()
			var mailerErr *MailerError
			if !errors.As(err, &mailerErr) {
				t.Fatalf("Build() error = %v (%T), want *MailerError %q", err, err, tc.wantErr)
			}
			if mailerErr.Message != tc.wantErr {
				t.Errorf("Build() error = %q, want %q", mailerErr.Message, tc.wantErr)
			}
		})
	}
}

func TestMailContent_StaysImmutableAndComparable(t *testing.T) {
	b := htmlBuilder().WithHeader("X-One", "1")
	first, err := b.Build()
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	// Reusing the builder must not change a message already built.
	second, err := b.WithHeader("X-Two", "2").Build()
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if got := first.Headers(); len(got) != 1 {
		t.Errorf("first.Headers() = %q after builder reuse, want one header", got)
	}
	if got := second.Headers(); len(got) != 2 {
		t.Errorf("second.Headers() = %q, want two headers", got)
	}

	// The accessor returns a copy.
	headers := first.Headers()
	headers[0].Value = "changed"
	if got := first.Headers()[0].Value; got != "1" {
		t.Errorf("Headers() shares storage: value = %q after mutating the copy", got)
	}

	// MailContent stays comparable with ==, as it was before custom headers.
	again, err := htmlBuilder().WithHeader("X-One", "1").Build()
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if first != again {
		t.Error("equal messages compare unequal")
	}
	if first == second {
		t.Error("messages with different headers compare equal")
	}
}
