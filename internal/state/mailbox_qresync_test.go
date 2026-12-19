package state

import (
	"testing"

	"github.com/ProtonMail/gluon/imap"
	"github.com/ProtonMail/gluon/imap/command"
	"github.com/stretchr/testify/require"
)

func newUIDTestList(t *testing.T, uids ...imap.UID) *snapMsgList {
	t.Helper()

	list := newMsgList(len(uids))

	for _, uid := range uids {
		require.NoError(t, list.insert(messageIDPair(imap.NewInternalMessageID(), "id"), uid, imap.NewFlagSet(), 1))
	}

	return list
}

func TestResolveUIDSet(t *testing.T) {
	const asterisk = command.SeqNumValueAsterisk

	require.Equal(t,
		[]UIDInterval{{begin: 1, end: 3}, {begin: 5, end: 10}},
		resolveUIDSet([]command.SeqRange{{Begin: 8, End: 10}, {Begin: 1, End: 2}, {Begin: 3, End: 3}, {Begin: 5, End: 9}}, 10),
	)

	// An asterisk is the highest UID, ranges are clipped and may be given in any order.
	require.Equal(t,
		[]UIDInterval{{begin: 2, end: 6}},
		resolveUIDSet([]command.SeqRange{{Begin: asterisk, End: 2}, {Begin: 20, End: 30}}, 6),
	)

	require.Empty(t, resolveUIDSet([]command.SeqRange{{Begin: 7, End: 9}}, 6))
}

func TestFindVanishedUIDsUsesExpungedRecords(t *testing.T) {
	list := newUIDTestList(t, 1, 2, 5, 8)

	intervals := []UIDInterval{{begin: 1, end: 10}}

	// UID 5 was expunged after the messages were loaded, so it is still part of them and must not be reported.
	require.Equal(t,
		[]imap.UID{3, 4, 9},
		findVanishedUIDs(list, intervals, []imap.UID{3, 4, 5, 9}, true),
	)

	// Only UIDs within the requested set are reported.
	require.Equal(t,
		[]imap.UID{4},
		findVanishedUIDs(list, []UIDInterval{{begin: 4, end: 4}, {begin: 6, end: 7}}, []imap.UID{3, 4, 5, 9}, true),
	)

	require.Empty(t, findVanishedUIDs(list, intervals, nil, true))
}

func TestFindVanishedUIDsWithoutCompleteRecords(t *testing.T) {
	list := newUIDTestList(t, 2, 3, 7)

	require.Equal(t,
		[]imap.UID{1, 4, 5, 6, 8, 9, 10},
		findVanishedUIDs(list, []UIDInterval{{begin: 1, end: 10}}, []imap.UID{1}, false),
	)

	require.Equal(t,
		[]imap.UID{1, 5, 6, 9},
		findVanishedUIDs(list, []UIDInterval{{begin: 1, end: 1}, {begin: 3, end: 3}, {begin: 5, end: 6}, {begin: 7, end: 7}, {begin: 9, end: 9}}, nil, false),
	)

	require.Equal(t,
		[]imap.UID{1, 2, 3},
		findVanishedUIDs(newUIDTestList(t), []UIDInterval{{begin: 1, end: 3}}, nil, false),
	)
}

func TestFindVanishedUIDsLargeMailbox(t *testing.T) {
	const count = 60000

	uids := make([]imap.UID, 0, count)
	for uid := imap.UID(2); uid <= count*2; uid += 2 {
		uids = append(uids, uid)
	}

	list := newUIDTestList(t, uids...)

	// Every odd UID is gone.
	require.Len(t, findVanishedUIDs(list, []UIDInterval{{begin: 1, end: count * 2}}, nil, false), count)
}
