package session

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRedactCredentials(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		line string
		tag  string
		cmd  string
		want string
	}{
		"login arguments are dropped": {
			line: "A001 LOGIN \"user@example.com\" \"s3cret\"\r\n",
			tag:  "A001",
			cmd:  "login",
			want: "A001 LOGIN <REDACTED>",
		},
		"login literal is dropped": {
			line: "a2 login user {6}\r\ns3cret\r\n",
			tag:  "a2",
			cmd:  "login",
			want: "a2 LOGIN <REDACTED>",
		},
		"authenticate continuation is dropped": {
			line: "A003 AUTHENTICATE PLAIN\r\nAHVzZXIAczNjcmV0\r\n",
			tag:  "A003",
			cmd:  "authenticate",
			want: "A003 AUTHENTICATE <REDACTED>",
		},
		"other commands are logged as they arrived": {
			line: "A004 SELECT INBOX\r\n",
			tag:  "A004",
			cmd:  "select",
			want: "A004 SELECT INBOX\r\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			require.Equal(t, tc.want, redactCredentials([]byte(tc.line), tc.tag, tc.cmd))
		})
	}
}
