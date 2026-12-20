package tests

import (
	"fmt"
	"testing"
)

func BenchmarkBigMailboxStatusUnselected(b *testing.B) {
	runOneToOneTestWithAuth(b, defaultServerOptions(b), func(c *testConnection, s *testSession) {
		const count = 60000

		mboxID := s.mailboxCreated("user", []string{"mbox"})

		s.batchMessageCreated("user", mboxID, count, func(n int) ([]byte, []string) {
			if n%2 == 0 {
				return fmt.Appendf(nil, `To: %v@pm.me`, n), []string{`\Seen`}
			}

			return fmt.Appendf(nil, `To: %v@pm.me`, n), []string{}
		})

		b.ResetTimer()

		for range b.N {
			c.C(`A001 STATUS mbox (MESSAGES UIDNEXT UIDVALIDITY UNSEEN HIGHESTMODSEQ)`).Sxe(`STATUS`).OK(`A001`)
		}
	})
}
