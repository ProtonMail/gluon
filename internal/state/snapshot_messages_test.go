package state

import (
	"math"
	"slices"
	"testing"

	"github.com/ProtonMail/gluon/db"
	"github.com/ProtonMail/gluon/imap"
	"github.com/ProtonMail/gluon/imap/command"
	"github.com/stretchr/testify/require"
)

// nolint:govet
func TestMessages(t *testing.T) {
	msg := newMsgList(8)

	id1 := imap.NewInternalMessageID()
	id2 := imap.NewInternalMessageID()
	id3 := imap.NewInternalMessageID()
	id4 := imap.NewInternalMessageID()
	id5 := imap.NewInternalMessageID()
	id6 := imap.NewInternalMessageID()

	require.NoError(t, msg.insert(messageIDPair(id1, "1"), 10, imap.NewFlagSet(imap.FlagSeen), 0))
	require.NoError(t, msg.insert(messageIDPair(id2, "2"), 20, imap.NewFlagSet(imap.FlagSeen), 0))
	require.NoError(t, msg.insert(messageIDPair(id3, "3"), 30, imap.NewFlagSet(imap.FlagSeen), 0))
	require.NoError(t, msg.insert(messageIDPair(id4, "4"), 40, imap.NewFlagSet(imap.FlagSeen), 0))
	require.NoError(t, msg.insert(messageIDPair(id5, "5"), 50, imap.NewFlagSet(imap.FlagSeen), 0))
	require.NoError(t, msg.insert(messageIDPair(id6, "6"), 60, imap.NewFlagSet(imap.FlagSeen), 0))

	msg.remove(id2)
	msg.remove(id4)
	msg.remove(id6)

	{
		require.Equal(t, 3, msg.len())
	}

	{
		require.True(t, msg.has(id1))
		require.True(t, msg.has(id3))
		require.True(t, msg.has(id5))

		require.False(t, msg.has(id2))
		require.False(t, msg.has(id4))
		require.False(t, msg.has(id6))
	}

	{
		msg1, ok := msg.get(id1)
		require.True(t, ok)
		require.Equal(t, imap.SeqID(1), msg1.Seq)
		require.Equal(t, imap.UID(10), msg1.UID)

		_, ok = msg.get(id2)
		require.False(t, ok)

		msg3, ok := msg.get(id3)
		require.True(t, ok)
		require.Equal(t, imap.SeqID(2), msg3.Seq)
		require.Equal(t, imap.UID(30), msg3.UID)

		_, ok = msg.get(id4)
		require.False(t, ok)

		msg5, ok := msg.get(id5)
		require.True(t, ok)
		require.Equal(t, imap.SeqID(3), msg5.Seq)
		require.Equal(t, imap.UID(50), msg5.UID)
	}

	{
		require.Equal(t, must(msg.get(id1)), must(msg.seq(1)))
		require.Equal(t, must(msg.get(id3)), must(msg.seq(2)))
		require.Equal(t, must(msg.get(id5)), must(msg.seq(3)))
	}
}

// nolint:govet
func TestMessageUIDRange(t *testing.T) {
	msg := newMsgList(8)

	id1 := imap.NewInternalMessageID()
	id2 := imap.NewInternalMessageID()
	id3 := imap.NewInternalMessageID()
	id4 := imap.NewInternalMessageID()
	id5 := imap.NewInternalMessageID()
	id6 := imap.NewInternalMessageID()

	require.NoError(t, msg.insert(messageIDPair(id1, "1"), 10, imap.NewFlagSet(imap.FlagSeen), 0))
	require.NoError(t, msg.insert(messageIDPair(id2, "2"), 20, imap.NewFlagSet(imap.FlagSeen), 0))
	require.NoError(t, msg.insert(messageIDPair(id3, "3"), 30, imap.NewFlagSet(imap.FlagSeen), 0))
	require.NoError(t, msg.insert(messageIDPair(id4, "4"), 40, imap.NewFlagSet(imap.FlagSeen), 0))
	require.NoError(t, msg.insert(messageIDPair(id5, "5"), 50, imap.NewFlagSet(imap.FlagSeen), 0))
	require.NoError(t, msg.insert(messageIDPair(id6, "6"), 60, imap.NewFlagSet(imap.FlagSeen), 0))

	// UIDRange Higher than maximum
	{
		result := msg.uidRange(imap.UID(40), imap.UID(80))
		require.Len(t, result, 3)
		require.Equal(t, result[0].UID, imap.UID(40))
		require.Equal(t, result[1].UID, imap.UID(50))
		require.Equal(t, result[2].UID, imap.UID(60))
	}

	// UIDRange Lower than minimum
	{
		result := msg.uidRange(imap.UID(1), imap.UID(10))
		require.Len(t, result, 1)
		require.Equal(t, result[0].UID, imap.UID(10))
	}

	// UIDRange lower than all values
	{
		result := msg.uidRange(imap.UID(1), imap.UID(5))
		require.Empty(t, result)
	}

	// UIDRange higher than all values
	{
		result := msg.uidRange(imap.UID(100), imap.UID(120))
		require.Empty(t, result)
	}

	// UIDRange higher that doesn't exist in between
	{
		result := msg.uidRange(imap.UID(21), imap.UID(29))
		require.Empty(t, result)
	}

	// UIDRange for interval that is valid, but not all values exist
	{
		result := msg.uidRange(imap.UID(25), imap.UID(42))
		require.Len(t, result, 2)
		require.Equal(t, result[0].UID, imap.UID(30))
		require.Equal(t, result[1].UID, imap.UID(40))
	}
}

func TestMessageRange1HigherThanMax(t *testing.T) {
	msg := newMsgList(8)

	id1 := imap.NewInternalMessageID()
	id2 := imap.NewInternalMessageID()

	require.NoError(t, msg.insert(messageIDPair(id1, "1"), 1, imap.NewFlagSet(imap.FlagSeen), 0))
	require.NoError(t, msg.insert(messageIDPair(id2, "2"), 2, imap.NewFlagSet(imap.FlagSeen), 0))

	seqSetInterval := []command.SeqRange{{Begin: 3, End: command.SeqNumValueAsterisk}}

	{
		uidInterval, err := msg.resolveUIDInterval(seqSetInterval)
		require.NoError(t, err)
		seqInterval, err := msg.resolveSeqInterval(seqSetInterval)
		require.NoError(t, err)

		require.Equal(t, []UIDInterval{{begin: imap.UID(3), end: imap.UID(3)}}, uidInterval)
		require.Equal(t, []SeqInterval{{begin: imap.SeqID(3), end: imap.SeqID(3)}}, seqInterval)
	}

	{
		_, err := msg.getMessagesInSeqRange(seqSetInterval)
		require.Error(t, err)
	}
	{
		messages, err := msg.getMessagesInUIDRange(seqSetInterval)
		require.NoError(t, err)
		require.Empty(t, messages)
	}
}

func TestSnapListGetMessages(t *testing.T) {
	msg := newMsgList(8)

	id1 := imap.NewInternalMessageID()
	id2 := imap.NewInternalMessageID()

	require.NoError(t, msg.insert(messageIDPair(id1, "1"), 1, imap.NewFlagSet(imap.FlagSeen), 0))
	require.NoError(t, msg.insert(messageIDPair(id2, "2"), 2, imap.NewFlagSet(imap.FlagSeen), 0))

	{
		seqSetInterval := []command.SeqRange{{Begin: 3, End: command.SeqNumValueAsterisk}}
		_, err := msg.getMessagesInSeqRange(seqSetInterval)
		require.Error(t, err)

		uidInterval, err := msg.getMessagesInUIDRange(seqSetInterval)
		require.NoError(t, err)
		require.Empty(t, uidInterval)
	}
	{
		seqSetInterval := []command.SeqRange{{Begin: command.SeqNumValueAsterisk, End: 3}}
		_, err := msg.getMessagesInSeqRange(seqSetInterval)
		require.Error(t, err)

		uidInterval, err := msg.getMessagesInUIDRange(seqSetInterval)
		require.NoError(t, err)
		require.Empty(t, uidInterval)
	}
	{
		seqSetInterval := []command.SeqRange{{Begin: 1, End: command.SeqNumValueAsterisk}}
		seqList, err := msg.getMessagesInSeqRange(seqSetInterval)
		require.NoError(t, err)
		require.Len(t, seqList, 2)
		require.Equal(t, seqList[0].Seq, imap.SeqID(1))
		require.Equal(t, seqList[1].Seq, imap.SeqID(2))

		uidList, err := msg.getMessagesInUIDRange(seqSetInterval)
		require.NoError(t, err)
		require.Len(t, uidList, 2)
		require.Equal(t, uidList[0].UID, imap.UID(1))
		require.Equal(t, uidList[1].UID, imap.UID(2))
	}
	{
		seqSetInterval := []command.SeqRange{{Begin: 2, End: 3}}
		_, err := msg.getMessagesInSeqRange(seqSetInterval)
		require.Error(t, err)

		uidList, err := msg.getMessagesInUIDRange(seqSetInterval)
		require.NoError(t, err)
		require.Len(t, uidList, 1)
		require.Equal(t, uidList[0].UID, imap.UID(2))
	}
}

func messageIDPair(internalID imap.InternalMessageID, remoteID imap.MessageID) db.MessageIDPair {
	return db.MessageIDPair{InternalID: internalID, RemoteID: remoteID}
}

func must[T any](val T, ok bool) T {
	if !ok {
		panic("not ok")
	}

	return val
}

func TestNormalizeUIDIntervals(t *testing.T) {
	uidIv := func(begin, end imap.UID) UIDInterval { return UIDInterval{begin: begin, end: end} }

	tests := []struct {
		name  string
		input []UIDInterval
		want  []UIDInterval
	}{
		{"empty", nil, nil},
		{"single value", []UIDInterval{uidIv(5, 5)}, []UIDInterval{uidIv(5, 5)}},
		{"unsorted", []UIDInterval{uidIv(10, 12), uidIv(1, 3), uidIv(5, 5)}, []UIDInterval{uidIv(1, 3), uidIv(5, 5), uidIv(10, 12)}},
		{"overlapping", []UIDInterval{uidIv(1, 5), uidIv(3, 8), uidIv(7, 9)}, []UIDInterval{uidIv(1, 9)}},
		{"contained", []UIDInterval{uidIv(1, 10), uidIv(3, 4)}, []UIDInterval{uidIv(1, 10)}},
		{"adjacent", []UIDInterval{uidIv(4, 6), uidIv(1, 3), uidIv(7, 7)}, []UIDInterval{uidIv(1, 7)}},
		{"gap of one", []UIDInterval{uidIv(1, 3), uidIv(5, 6)}, []UIDInterval{uidIv(1, 3), uidIv(5, 6)}},
		{"max value", []UIDInterval{uidIv(math.MaxUint32, math.MaxUint32), uidIv(1, math.MaxUint32)}, []UIDInterval{uidIv(1, math.MaxUint32)}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			input := slices.Clone(tt.input)

			require.Equal(t, tt.want, normalizeUIDIntervals(tt.input))
			require.Equal(t, input, tt.input, "input must not be modified")
		})
	}
}

func TestNormalizeSeqIntervals(t *testing.T) {
	seqIv := func(begin, end imap.SeqID) SeqInterval { return SeqInterval{begin: begin, end: end} }

	require.Nil(t, normalizeSeqIntervals(nil))
	require.Equal(t, []SeqInterval{seqIv(2, 2)}, normalizeSeqIntervals([]SeqInterval{seqIv(2, 2)}))
	require.Equal(t,
		[]SeqInterval{seqIv(1, 6), seqIv(9, 9)},
		normalizeSeqIntervals([]SeqInterval{seqIv(9, 9), seqIv(4, 6), seqIv(1, 3), seqIv(2, 5)}),
	)
}

func TestIntervalsContain(t *testing.T) {
	uids := normalizeUIDIntervals([]UIDInterval{{begin: 20, end: 25}, {begin: 1, end: 3}, {begin: 10, end: 10}, {begin: 2, end: 4}})

	for uid := imap.UID(0); uid < 30; uid++ {
		want := (uid >= 1 && uid <= 4) || uid == 10 || (uid >= 20 && uid <= 25)
		require.Equal(t, want, uidIntervalsContain(uids, uid), "uid %v", uid)
	}

	require.False(t, uidIntervalsContain(nil, 1))

	seqs := normalizeSeqIntervals([]SeqInterval{{begin: 5, end: 7}, {begin: 1, end: 1}})

	for seq := imap.SeqID(0); seq < 10; seq++ {
		want := seq == 1 || (seq >= 5 && seq <= 7)
		require.Equal(t, want, seqIntervalsContain(seqs, seq), "seq %v", seq)
	}
}

func TestNormalizedResolvedUIDIntervals(t *testing.T) {
	msg := newMsgList(8)

	for i := 1; i <= 5; i++ {
		require.NoError(t, msg.insert(messageIDPair(imap.NewInternalMessageID(), "x"), imap.UID(i*10), imap.NewFlagSet(), 0))
	}

	// 40:20 (reversed), 50:* (asterisk resolves to the last UID), 10 (single value), *:30 (asterisk first).
	intervals, err := msg.resolveUIDInterval([]command.SeqRange{
		{Begin: 40, End: 20},
		{Begin: 50, End: command.SeqNumValueAsterisk},
		{Begin: 10, End: 10},
		{Begin: command.SeqNumValueAsterisk, End: 30},
	})
	require.NoError(t, err)

	normalized := normalizeUIDIntervals(intervals)
	require.Equal(t, []UIDInterval{{begin: 10, end: 10}, {begin: 20, end: 50}}, normalized)

	for _, uid := range []imap.UID{10, 20, 30, 40, 50} {
		require.True(t, uidIntervalsContain(normalized, uid))
	}

	require.False(t, uidIntervalsContain(normalized, 15))
	require.False(t, uidIntervalsContain(normalized, 51))
}
