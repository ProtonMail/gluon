package tests

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// indexOfMatch returns the index of the first line that matches the regular expression, -1 if there is none.
func indexOfMatch(lines []string, re string) int {
	for i, line := range lines {
		if regexp.MustCompile(re).MatchString(line) {
			return i
		}
	}

	return -1
}

var uid2ModSeqRegexp = regexp.MustCompile(`UID 2 MODSEQ \((\d+)\)`)

// A change of another session that is waiting in the update queue of a session must be part of the responses of the
// next command of that session, before the change the command makes itself. Otherwise the client records the
// mod-sequence of its own change as the highest it knows (RFC 7162 section 6) and never learns about the other one.
func TestCondStoreOwnModSeqDoesNotOvertakeQueuedUpdate(t *testing.T) {
	runManyToOneTestWithAuth(t, defaultServerOptions(t), []int{1, 2, 3}, func(c map[int]*testConnection, s *testSession) {
		newQResyncMailbox(s, 400)

		c[1].doEnableQResync()
		c[1].doSelectState("mbox")
		c[2].doEnableQResync()
		c[2].doCommand("SELECT mbox")

		for i := 0; i < 20; i++ {
			flag := "+FLAGS"
			if i%2 == 1 {
				flag = "-FLAGS"
			}

			// Session 1 is busy with a slow command and has the STORE pipelined behind it.
			c[1].C(fmt.Sprintf("S%dA FETCH 1:* (BODY.PEEK[])", i))
			c[1].C(fmt.Sprintf(`S%dB STORE 1 %v (\Seen)`, i, flag))

			// Deliberate timing: let session 1 start the slow FETCH before session 2 writes, there is no event to wait for.
			time.Sleep(5 * time.Millisecond)

			// Meanwhile session 2 changes message 2. The responses can include other changes that are delivered with
			// this command, the last one for message 2 is the one of the command.
			changes := filterLines(c[2].doCommand(fmt.Sprintf(`STORE 2 %v (\Flagged)`, flag)), "* 2 FETCH")

			fetchUntagged, _ := c[1].readUntilTag(fmt.Sprintf("S%dA", i))
			storeUntagged, storeTagged := c[1].readUntilTag(fmt.Sprintf("S%dB", i))

			// The connector reports the changes back, so the command can turn out to be a no-op.
			if len(changes) == 0 {
				c[1].doCommand("NOOP")
				c[2].doCommand("NOOP")

				continue
			}

			other := findModSeq(t, modSeqRegexp, changes[len(changes)-1:])

			seen := append(append([]string{}, fetchUntagged...), storeUntagged...)
			recorded := maxModSeqIn(t, append(seen, storeTagged)...)

			// The client knows the change if it was told a mod-sequence for message 2 that is at least as high. It can be
			// higher if the connector reports the changes that the test makes back and they are merged.
			var told uint64

			for _, line := range seen {
				for _, match := range uid2ModSeqRegexp.FindAllStringSubmatch(line, -1) {
					value, err := strconv.ParseUint(match[1], 10, 64)
					require.NoError(t, err)

					told = max(told, value)
				}
			}

			gotOther := told >= other

			if recorded >= other {
				require.True(t, gotOther, "iteration %v: the client records %v but did not learn about the change %v: %q", i, recorded, other, seen)
			}

			// Drain.
			c[1].doCommand("NOOP")
			c[2].doCommand("NOOP")
		}
	})
}

// Same as above for a UID STORE that is pipelined behind a slow command.
func TestCondStoreOwnUIDStoreDoesNotOvertakeQueuedUpdate(t *testing.T) {
	runManyToOneTestWithAuth(t, defaultServerOptions(t), []int{1, 2, 3}, func(c map[int]*testConnection, s *testSession) {
		mboxID := s.mailboxCreated("user", []string{"mbox"})

		const count = 600

		s.batchMessageCreated("user", mboxID, count, func(i int) ([]byte, []string) {
			return []byte(buildRFC5322TestLiteral(fmt.Sprintf("To: %v@pm.me\r\n\r\n%v", i, strings.Repeat("body text ", 2000)))), nil
		})

		c[1].doSelectCondStore("mbox")
		c[2].doSelectCondStore("mbox")

		for attempt := 1; attempt <= 40; attempt++ {
			uidA := 2*attempt - 1
			uidB := 2 * attempt

			// Session 1 is kept busy by a slow command, its STORE is pipelined behind it.
			c[1].C("A1 UID SEARCH TEXT nothing-matches-this")
			c[1].Cf("A2 UID STORE %v +FLAGS (\\Flagged)", uidB)

			// Meanwhile session 2 changes message A, the update is queued for session 1.
			changes := filterLines(c[2].doCommand(fmt.Sprintf("UID STORE %v +FLAGS (\\Seen)", uidA)), fmt.Sprintf("UID %v ", uidA))
			modSeqA := findModSeq(t, modSeqRegexp, changes)

			untagged1, tagged := c[1].readUntilTag("A1")
			require.Contains(t, tagged, "OK")

			untagged2, tagged := c[1].readUntilTag("A2")
			require.Contains(t, tagged, "OK")

			seenA := indexOfMatch(append(untagged1, untagged2...), fmt.Sprintf(`UID %v[ )]`, uidA)) >= 0
			reported := maxModSeqIn(t, untagged2...)

			require.True(t, seenA || reported < modSeqA,
				"attempt %v: reported MODSEQ %v without the change %v of message %v: %q", attempt, reported, modSeqA, uidA, untagged2)

			c[1].doCommand("NOOP")
		}
	})
}

// Stress test: concurrent commands of two sessions are all reported to a third one with increasing mod-sequences. It
// also passes without the commit order delivery, as the race window is small. The property is covered deterministically
// by the tests of Transaction.AfterCommit (internal/db_impl/sqlite3/after_commit_test.go) and the unit tests of
// popResponders (internal/state/responders_test.go).
func TestCondStoreUpdatesAreDeliveredInCommitOrder(t *testing.T) {
	runManyToOneTestWithAuth(t, defaultServerOptions(t), []int{1, 2, 3}, func(c map[int]*testConnection, s *testSession) {
		const messages = 40

		newQResyncMailbox(s, messages)

		c[1].doSelectCondStore("mbox")
		c[2].C("B001 SELECT mbox").OK("B001")
		c[3].C("C001 SELECT mbox").OK("C001")

		var wg sync.WaitGroup

		for n, conn := range []*testConnection{c[2], c[3]} {
			wg.Add(1)

			go func() {
				defer wg.Done()

				for uid := n + 1; uid <= messages; uid += 2 {
					conn.Cf("S%v UID STORE %v +FLAGS (\\Seen)", uid, uid)
					_, tagged := conn.readUntilTag(fmt.Sprintf("S%v", uid))
					assert.Contains(t, tagged, "OK")
				}
			}()
		}

		wg.Wait()

		var last uint64

		for _, line := range c[1].doCommand("NOOP") {
			if !strings.Contains(line, "MODSEQ") {
				continue
			}

			modSeq := findModSeq(t, modSeqRegexp, []string{line})
			require.Greater(t, modSeq, last, "responses are out of order: %v", line)

			last = modSeq
		}

		require.NotZero(t, last)
	})
}

// Behaviour test: while an expunge is held back, no change with a higher mod-sequence is reported, but the ones with a
// lower mod-sequence are. The hold back itself is covered by the popResponders unit tests
// (internal/state/responders_test.go), this test does not depend on the commit order delivery.
func TestCondStoreHeldBackExpungeHoldsBackLaterChanges(t *testing.T) {
	runManyToOneTestWithAuth(t, defaultServerOptions(t), []int{1, 2}, func(c map[int]*testConnection, s *testSession) {
		newQResyncMailbox(s, 3)

		c[1].doSelectCondStore("mbox")

		c[2].doCommand("SELECT mbox")
		c[2].doCommand(`STORE 3 +FLAGS (\Deleted)`)
		c[2].doCommand("EXPUNGE")
		c[2].doCommand(`STORE 1 +FLAGS (\Flagged)`)

		// The expunge must not be sent in the responses to FETCH, so the later change is not sent either.
		untagged := c[1].doCommand("FETCH 2 (UID)")
		require.Empty(t, filterLines(untagged, "EXPUNGE"))
		require.Empty(t, filterLines(untagged, `\Flagged`))
		require.NotEmpty(t, filterLines(untagged, "* 3 FETCH"), "the change before the expunge is sent")

		// Both arrive in order with the next command.
		untagged = c[1].doCommand("NOOP")
		expunge := indexOfMatch(untagged, `^\* 3 EXPUNGE`)
		flagged := indexOfMatch(untagged, `^\* 1 FETCH .*\\Flagged`)

		require.GreaterOrEqual(t, expunge, 0, "%q", untagged)
		require.Greater(t, flagged, expunge, "%q", untagged)
	})
}

// Expunges are permitted in the responses of the UID variants of FETCH and STORE if CONDSTORE is enabled.
func TestCondStoreUIDCommandsReportExpunges(t *testing.T) {
	runManyToOneTestWithAuth(t, defaultServerOptions(t), []int{1, 2, 3}, func(c map[int]*testConnection, s *testSession) {
		newQResyncMailbox(s, 3)

		c[3].doEnableQResync()
		before := c[3].doSelectState("mbox")

		c[1].doSelectCondStore("mbox")

		c[2].doCommand("SELECT mbox")
		c[2].doCommand(`STORE 3 +FLAGS (\Deleted)`)
		c[2].doCommand("EXPUNGE")
		c[2].doCommand(`STORE 1 +FLAGS (\Flagged)`)

		// UID FETCH reports the expunge and the change after it.
		untagged := c[1].doCommand("UID FETCH 2 (UID)")
		expunge := indexOfMatch(untagged, `^\* 3 EXPUNGE`)
		flagged := indexOfMatch(untagged, `^\* 1 FETCH .*\\Flagged`)

		require.GreaterOrEqual(t, expunge, 0, "%q", untagged)
		require.Greater(t, flagged, expunge, "%q", untagged)

		// The same for UID STORE, which has to report the FETCH of its own change as well.
		c[2].doCommand(`UID STORE 1 -FLAGS (\Flagged)`)
		c[2].doCommand(`UID STORE 2 +FLAGS (\Deleted)`)
		c[2].doCommand("EXPUNGE")

		untagged = c[1].doCommand(`UID STORE 1 +FLAGS (\Seen)`)
		require.GreaterOrEqual(t, indexOfMatch(untagged, `^\* 2 EXPUNGE`), 0, "%q", untagged)
		require.GreaterOrEqual(t, indexOfMatch(untagged, `^\* 1 FETCH \(FLAGS \(\\Seen\) UID 1 MODSEQ`), 0, "%q", untagged)

		// A client that records the highest mod-sequence it was told about misses nothing.
		recorded := maxModSeqIn(t, untagged...)

		c[1].C("A002 LOGOUT")
		c[1].Sx(`\* BYE.*`)
		c[1].OK("A002")

		resync := c[3].doCommand("SELECT mbox " + qresyncState{uidValidity: before.uidValidity, modSeq: recorded}.params("1:3"))
		require.Empty(t, filterLines(resync, "VANISHED"), "%q", resync)
		require.Empty(t, filterLines(resync, "FETCH"), "%q", resync)
	})
}

var ownChangeFlagsRegexp = regexp.MustCompile(`FLAGS \(([^)]*)\)`)

// ownChangeFlags returns the sorted flags of a FETCH response without \Recent.
func ownChangeFlags(line string) string {
	m := ownChangeFlagsRegexp.FindStringSubmatch(line)
	if m == nil {
		return "<none>"
	}

	var flags []string

	for _, flag := range strings.Fields(m[1]) {
		if !strings.EqualFold(flag, `\Recent`) {
			flags = append(flags, flag)
		}
	}

	sort.Strings(flags)

	return strings.Join(flags, " ")
}

// Two sessions change the same flag of the same message in opposite ways at the same time. The own update of the
// session has to be applied after the queued update of the other session that was committed before it, otherwise the
// relative flag operations leave the snapshot with flags that do not belong to the mod-sequence it reports, which a
// CONDSTORE client caches for good.
func TestCondStoreOwnChangeAfterConcurrentChangeOfOtherSession(t *testing.T) {
	runManyToOneTestWithAuth(t, defaultServerOptions(t), []int{1, 2, 3}, func(c map[int]*testConnection, s *testSession) {
		newQResyncMailbox(s, 1)

		c[1].doSelectCondStore("mbox")
		c[2].doCommand("SELECT mbox")

		for i := 0; i < 30; i++ {
			own, other := "-FLAGS", "+FLAGS"
			if i%2 == 1 {
				own, other = other, own
			}

			var wg sync.WaitGroup

			wg.Add(1)

			go func() {
				defer wg.Done()

				c[2].Cf(`B%d STORE 1 %v.SILENT (\Seen)`, i, other)
				_, tagged := c[2].readUntilTag(fmt.Sprintf("B%d", i))
				assert.Contains(t, tagged, "OK")
			}()

			c[1].Cf(`A%d STORE 1 %v.SILENT (\Seen)`, i, own)
			_, tagged := c[1].readUntilTag(fmt.Sprintf("A%d", i))
			require.Contains(t, tagged, "OK")

			wg.Wait()

			var session, database string

			converged := false

			for try := 0; try < 40; try++ {
				// Poll interval: the connector echoes the changes back asynchronously, so retry until the views agree.
				time.Sleep(25 * time.Millisecond)

				c[1].doCommand("NOOP")
				c[2].doCommand("NOOP")

				l1 := c[1].doCommand("FETCH 1 (FLAGS MODSEQ)")
				c[3].doCommand("EXAMINE mbox")
				l3 := c[3].doCommand("FETCH 1 (FLAGS MODSEQ)")

				session = fmt.Sprintf("%v / %v", ownChangeFlags(l1[0]), findModSeq(t, modSeqRegexp, l1))
				database = fmt.Sprintf("%v / %v", ownChangeFlags(l3[0]), findModSeq(t, modSeqRegexp, l3))

				if session == database {
					converged = true

					break
				}
			}

			require.True(t, converged, "iteration %v: the view of the session %q never converged to %q", i, session, database)
		}
	})
}
