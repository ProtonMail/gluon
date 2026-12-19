package tests

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func BenchmarkBigMailboxSearchUIDManyRanges(b *testing.B) {
	runOneToOneTestWithAuth(b, defaultServerOptions(b), func(c *testConnection, s *testSession) {
		const count = 60000

		mboxID := s.mailboxCreated("user", []string{"mbox"})

		s.batchMessageCreated("user", mboxID, count, func(n int) ([]byte, []string) {
			return fmt.Appendf(nil, `To: %v@pm.me`, n), []string{}
		})

		c.C(`A001 SELECT mbox`).OK(`A001`)

		// Every second UID, i.e. a set with thousands of ranges like clients send it when syncing their cache.
		var set strings.Builder

		for uid := 1; uid <= count; uid += 2 {
			if set.Len() != 0 {
				set.WriteByte(',')
			}

			fmt.Fprintf(&set, "%v", uid)
		}

		require.NotEmpty(b, set.String())

		b.ResetTimer()

		for range b.N {
			c.Cf(`A002 UID SEARCH UID %v`, set.String()).Sxe(`SEARCH`).OK(`A002`)
		}
	})
}
