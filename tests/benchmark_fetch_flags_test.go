package tests

import (
	"fmt"
	"testing"

	goimap "github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
	"github.com/stretchr/testify/require"
)

func BenchmarkBigMailboxFetchFlagsUID(b *testing.B) {
	runOneToOneTestClientWithAuth(b, defaultServerOptions(b), func(client *client.Client, s *testSession) {
		mboxID := s.mailboxCreated("user", []string{"mbox"})

		ids := s.batchMessageCreated("user", mboxID, 10000, func(n int) ([]byte, []string) {
			return fmt.Appendf(nil, `To: %v@pm.me`, n), []string{}
		})

		_, err := client.Select("mbox", false)
		require.NoError(b, err)

		b.ResetTimer()

		for range b.N {
			fetchResult := newFetchCommand(b, client).withItems(goimap.FetchFlags).fetchUid("1:*")

			require.Len(b, fetchResult.messages, len(ids))
		}
	})
}
