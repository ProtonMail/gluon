package imap_test

import (
	"fmt"
	"os"
	"testing"

	"github.com/ProtonMail/gluon/imap"
	"github.com/ProtonMail/gluon/rfc822"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEnvelope(t *testing.T) {
	b, err := os.ReadFile("testdata/envelope.eml")
	require.NoError(t, err)

	root := rfc822.Parse(b)

	header, err := root.ParseHeader()
	require.NoError(t, err)

	envelope, err := imap.Envelope(header)
	require.NoError(t, err)

	assert.Equal(t, "(\"Sat, 03 Apr 2021 15:13:53 +0000\" \"this is currently a draft\" ((NIL NIL \"somebody\" \"pm.me\")) ((NIL NIL \"somebody\" \"pm.me\")) ((NIL NIL \"somebody\" \"pm.me\")) ((\"Somebody\" NIL \"somebody\" \"pm.me\")) NIL NIL NIL \"<X9xiWTZnfxfC0wGLBI9t-WEJCOSO_pT67TjlDDKZxzs7TFRCvzCF8lCtqrflZ9n2Z8Ve3rhwYE-vzUGkgOJWaZK4VWMk_WbertE5uklqS8A=@pm.me>\")", envelope)
}

func TestEnvelopeEmptyAddressList(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		msg      string
		envelope string
	}{
		"empty To": {
			msg:      "From: a@b.com\r\nTo:\r\nSubject: test\r\n\r\nbody",
			envelope: `(NIL "test" ((NIL NIL "a" "b.com")) ((NIL NIL "a" "b.com")) ((NIL NIL "a" "b.com")) NIL NIL NIL NIL NIL)`,
		},
		"empty Cc": {
			msg:      "From: a@b.com\r\nTo: x@y.com\r\nCc:\r\nSubject: test\r\n\r\nbody",
			envelope: `(NIL "test" ((NIL NIL "a" "b.com")) ((NIL NIL "a" "b.com")) ((NIL NIL "a" "b.com")) ((NIL NIL "x" "y.com")) NIL NIL NIL NIL)`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			header, err := rfc822.Parse([]byte(tc.msg)).ParseHeader()
			require.NoError(t, err)

			envelope, err := imap.Envelope(header)
			require.NoError(t, err)
			assert.Equal(t, tc.envelope, envelope)
		})
	}
}

func TestEnvelopeStringsInvalidInQuotedForm(t *testing.T) {
	t.Parallel()

	const (
		plainAddr  = `((NIL NIL "a" "b.com"))`
		gateIOAddr = "(({8}\r\nGATE·IO NIL \"s\" \"example.com\"))"
	)

	// Sender, From and Reply-To all derive from From, so one expected address covers the three.
	for name, tc := range map[string]struct {
		msg     string
		subject string
		addr    string
	}{
		"raw UTF-8 display name becomes a literal": {
			msg:     "From: \"GATE·IO\" <s@example.com>\r\nSubject: x\r\n\r\nbody",
			subject: `"x"`,
			addr:    gateIOAddr,
		},
		"RFC 2047 display name is decoded and becomes a literal": {
			msg:     "From: =?utf-8?q?GATE=C2=B7IO?= <s@example.com>\r\nSubject: x\r\n\r\nbody",
			subject: `"x"`,
			addr:    gateIOAddr,
		},
		"raw UTF-8 subject becomes a literal": {
			msg:     "From: a@b.com\r\nSubject: café\r\n\r\nbody",
			subject: "{5}\r\ncafé",
			addr:    plainAddr,
		},
		"RFC 2047 subject stays an ASCII quoted string": {
			msg:     "From: a@b.com\r\nSubject: =?utf-8?q?caf=C3=A9?=\r\n\r\nbody",
			subject: `"=?utf-8?q?caf=C3=A9?="`,
			addr:    plainAddr,
		},
		"tab in subject becomes a literal, not a Go escape": {
			msg:     "From: a@b.com\r\nSubject: x\ty\r\n\r\nbody",
			subject: "{3}\r\nx\ty",
			addr:    plainAddr,
		},
		"non-breaking space in display name becomes a literal, not a Go escape": {
			msg:     "From: \"a\u00a0b\" <s@example.com>\r\nSubject: x\r\n\r\nbody",
			subject: `"x"`,
			addr:    "(({4}\r\na\u00a0b NIL \"s\" \"example.com\"))",
		},
		"invalid UTF-8 subject becomes a literal": {
			msg:     "From: a@b.com\r\nSubject: a\xc9b\r\n\r\nbody",
			subject: "{3}\r\na\xc9b",
			addr:    plainAddr,
		},
		"quote in ASCII display name stays quoted and escaped": {
			msg:     "From: \"a\\\"b\" <s@example.com>\r\nSubject: x\r\n\r\nbody",
			subject: `"x"`,
			addr:    `(("a\"b" NIL "s" "example.com"))`,
		},
		"NUL-only subject becomes NIL": {
			msg:     "From: a@b.com\r\nSubject: \x00\r\n\r\nbody",
			subject: `NIL`,
			addr:    plainAddr,
		},
		"NUL is dropped": {
			msg:     "From: a@b.com\r\nSubject: a\x00b\r\n\r\nbody",
			subject: `"ab"`,
			addr:    plainAddr,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			header, err := rfc822.Parse([]byte(tc.msg)).ParseHeader()
			require.NoError(t, err)

			envelope, err := imap.Envelope(header)
			require.NoError(t, err)
			assert.Equal(t, fmt.Sprintf("(NIL %s %[2]s %[2]s %[2]s NIL NIL NIL NIL NIL)", tc.subject, tc.addr), envelope)
		})
	}
}
