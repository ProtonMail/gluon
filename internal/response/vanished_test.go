package response

import (
	"fmt"
	"strings"
	"testing"

	"github.com/ProtonMail/gluon/imap"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type testSession struct {
	lines []string
}

func (s *testSession) WriteResponse(line string) error {
	s.lines = append(s.lines, line)
	return nil
}

func TestVanished(t *testing.T) {
	assert.Equal(t, `* VANISHED 405,407`, Vanished([]imap.UID{405, 407}).String())
}

func TestVanishedEarlier(t *testing.T) {
	assert.Equal(
		t,
		`* VANISHED (EARLIER) 41,43:116`,
		Vanished([]imap.UID{41, 43, 44, 45, 46, 47, 48, 49, 50, 51, 52, 53, 54, 55, 56, 57, 58, 59, 60, 61, 62, 63, 64, 65, 66, 67, 68, 69, 70, 71, 72, 73, 74, 75, 76, 77, 78, 79, 80, 81, 82, 83, 84, 85, 86, 87, 88, 89, 90, 91, 92, 93, 94, 95, 96, 97, 98, 99, 100, 101, 102, 103, 104, 105, 106, 107, 108, 109, 110, 111, 112, 113, 114, 115, 116}).
			WithEarlier().String(),
	)
}

func TestVanishedSortsAndDeduplicates(t *testing.T) {
	uids := []imap.UID{9, 7, 10, 7, 11, 1}

	assert.Equal(t, `* VANISHED 1,7,9:11`, Vanished(uids).String())
	assert.Equal(t, []imap.UID{9, 7, 10, 7, 11, 1}, uids, "input must not be modified")
}

func TestVanishedSend(t *testing.T) {
	var session testSession

	require.NoError(t, Vanished([]imap.UID{1, 3, 4}).WithEarlier().Send(&session))
	assert.Equal(t, []string{`* VANISHED (EARLIER) 1,3:4`}, session.lines)
}

func TestVanishedSendEmpty(t *testing.T) {
	var session testSession

	require.NoError(t, Vanished(nil).Send(&session))
	assert.Empty(t, session.lines)
}

func TestVanishedSendSplitsLargeSets(t *testing.T) {
	var uids []imap.UID

	// Every second UID so that nothing can be compressed.
	for i := 1; i <= 20000; i++ {
		uids = append(uids, imap.UID(i*2))
	}

	var session testSession

	require.NoError(t, Vanished(uids).Send(&session))
	require.Greater(t, len(session.lines), 1)

	var received []string

	for _, line := range session.lines {
		set, ok := strings.CutPrefix(line, "* VANISHED ")
		require.True(t, ok)
		require.LessOrEqual(t, len(set), maxVanishedSetLength)
		require.NotContains(t, set, ",,")
		require.False(t, strings.HasPrefix(set, ","))
		require.False(t, strings.HasSuffix(set, ","))

		received = append(received, strings.Split(set, ",")...)
	}

	require.Len(t, received, len(uids))

	for i, v := range received {
		require.Equal(t, fmt.Sprint(uids[i]), v)
	}
}

func TestVanishedSendSplitKeepsEarlier(t *testing.T) {
	var uids []imap.UID

	for i := 1; i <= 5000; i++ {
		uids = append(uids, imap.UID(i*2))
	}

	var session testSession

	require.NoError(t, Vanished(uids).WithEarlier().Send(&session))
	require.Greater(t, len(session.lines), 1)

	for _, line := range session.lines {
		require.True(t, strings.HasPrefix(line, "* VANISHED (EARLIER) "))
	}
}

func TestMergeVanishedResponses(t *testing.T) {
	for testCase, testData := range map[string]struct {
		given, want []Response
	}{
		"consecutive vanished": {
			given: []Response{
				Vanished([]imap.UID{5, 7}),
				Vanished([]imap.UID{6, 7, 9}),
			},
			want: []Response{
				Vanished([]imap.UID{5, 6, 7, 9}),
			},
		},
		"three consecutive vanished": {
			given: []Response{
				Vanished([]imap.UID{1}),
				Vanished([]imap.UID{2}),
				Vanished([]imap.UID{3}),
			},
			want: []Response{
				Vanished([]imap.UID{1, 2, 3}),
			},
		},
		"earlier is never merged": {
			given: []Response{
				Vanished([]imap.UID{1}).WithEarlier(),
				Vanished([]imap.UID{2}).WithEarlier(),
				Vanished([]imap.UID{3}),
				Vanished([]imap.UID{4}).WithEarlier(),
			},
			want: []Response{
				Vanished([]imap.UID{1}).WithEarlier(),
				Vanished([]imap.UID{2}).WithEarlier(),
				Vanished([]imap.UID{3}),
				Vanished([]imap.UID{4}).WithEarlier(),
			},
		},
		"not merged across expunge": {
			given: []Response{
				Vanished([]imap.UID{1}),
				Expunge(1),
				Vanished([]imap.UID{2}),
			},
			want: []Response{
				Vanished([]imap.UID{1}),
				Expunge(1),
				Vanished([]imap.UID{2}),
			},
		},
		"not merged across other responses": {
			given: []Response{
				Vanished([]imap.UID{1}),
				Exists().WithCount(4),
				Vanished([]imap.UID{2}),
			},
			want: []Response{
				Vanished([]imap.UID{1}),
				Exists().WithCount(4),
				Vanished([]imap.UID{2}),
			},
		},
		"fetch does not skip over vanished": {
			given: []Response{
				Fetch(1).WithItems(ItemModSeq(3)),
				Vanished([]imap.UID{1}),
				Fetch(1).WithItems(ItemModSeq(4)),
			},
			want: []Response{
				Fetch(1).WithItems(ItemModSeq(3)),
				Vanished([]imap.UID{1}),
				Fetch(1).WithItems(ItemModSeq(4)),
			},
		},
		"exists and recent do not skip over vanished": {
			given: []Response{
				Exists().WithCount(1),
				Recent().WithCount(1),
				Vanished([]imap.UID{1}),
				Exists().WithCount(1),
				Recent().WithCount(1),
			},
			want: []Response{
				Exists().WithCount(1),
				Recent().WithCount(1),
				Vanished([]imap.UID{1}),
				Exists().WithCount(1),
				Recent().WithCount(1),
			},
		},
	} {
		t.Run(testCase, func(t *testing.T) {
			require.Equal(t, testData.want, Merge(testData.given))
		})
	}
}

func TestMergeModSeqItems(t *testing.T) {
	seen := ItemFlags(imap.NewFlagSet(imap.FlagSeen))

	for testCase, testData := range map[string]struct {
		given, want []Response
	}{
		"keeps the larger value": {
			given: []Response{
				Fetch(1).WithItems(ItemModSeq(5)),
				Fetch(1).WithItems(ItemModSeq(7)),
			},
			want: []Response{
				Fetch(1).WithItems(ItemModSeq(7)),
			},
		},
		"never goes backwards": {
			given: []Response{
				Fetch(1).WithItems(ItemModSeq(7)),
				Fetch(1).WithItems(ItemModSeq(5)),
			},
			want: []Response{
				Fetch(1).WithItems(ItemModSeq(7)),
			},
		},
		"merges together with flags": {
			given: []Response{
				Fetch(1).WithItems(ItemFlags(imap.NewFlagSet()), ItemModSeq(5)),
				Fetch(1).WithItems(seen, ItemModSeq(6)),
			},
			want: []Response{
				Fetch(1).WithItems(seen, ItemModSeq(6)),
			},
		},
		"mod-sequence without flags is not merged into flags": {
			given: []Response{
				Fetch(1).WithItems(ItemFlags(imap.NewFlagSet()), ItemModSeq(5)),
				Fetch(1).WithItems(ItemUID(1), ItemModSeq(6)),
			},
			want: []Response{
				Fetch(1).WithItems(ItemFlags(imap.NewFlagSet()), ItemModSeq(5)),
				Fetch(1).WithItems(ItemUID(1), ItemModSeq(6)),
			},
		},
		"flags are merged into a mod-sequence without flags": {
			given: []Response{
				Fetch(1).WithItems(ItemModSeq(5)),
				Fetch(1).WithItems(seen, ItemModSeq(6)),
			},
			want: []Response{
				Fetch(1).WithItems(ItemModSeq(6), seen),
			},
		},
		"different messages": {
			given: []Response{
				Fetch(1).WithItems(ItemModSeq(5)),
				Fetch(2).WithItems(ItemModSeq(3)),
			},
			want: []Response{
				Fetch(1).WithItems(ItemModSeq(5)),
				Fetch(2).WithItems(ItemModSeq(3)),
			},
		},
	} {
		t.Run(testCase, func(t *testing.T) {
			merged := Merge(testData.given)

			require.Equal(t, testData.want, merged)

			for _, resp := range merged {
				require.Equal(t, 1, strings.Count(resp.String(), "MODSEQ"), resp.String())
			}
		})
	}
}
