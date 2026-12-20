package state

import (
	"context"
	"testing"
	"time"

	"github.com/ProtonMail/gluon/async"
	"github.com/ProtonMail/gluon/db"
	"github.com/ProtonMail/gluon/imap"
	"github.com/ProtonMail/gluon/internal/response"
	"github.com/ProtonMail/gluon/limits"
	"github.com/stretchr/testify/require"
)

// newTestSnapshot creates a snapshot of one message with the given flags and mod-sequence.
func newTestSnapshot(t *testing.T, condStore bool, flags imap.FlagSet, modSeq imap.ModSeq) (*snapshot, imap.InternalMessageID) {
	t.Helper()

	state := &State{}

	if condStore {
		state.EnableCondStore()
	}

	snap := &snapshot{
		state:         state,
		messages:      newMsgList(1),
		highestModSeq: modSeq,
	}

	id := imap.NewInternalMessageID()

	require.NoError(t, snap.messages.insert(messageIDPair(id, "1"), 10, flags, modSeq))

	return snap, id
}

func responseStrings(responses []response.Response) []string {
	var result []string

	for _, res := range responses {
		result = append(result, res.(interface{ String() string }).String())
	}

	return result
}

func TestFetchResponderWithoutCondStore(t *testing.T) {
	snap, id := newTestSnapshot(t, false, imap.NewFlagSet(), 5)

	// A change of the mod-sequence alone is not reported, but tracked.
	res, _, err := NewFetch(id, imap.NewFlagSet(imap.FlagSeen), false, false, false, FetchFlagOpAdd, 7).handle(context.Background(), snap, 0)
	require.NoError(t, err)
	require.Equal(t, []string{`* 1 FETCH (FLAGS (\Seen))`}, responseStrings(res))
	require.Equal(t, imap.ModSeq(7), snap.highestModSeq)

	res, _, err = NewFetch(id, imap.NewFlagSet(imap.FlagSeen), false, false, false, FetchFlagOpAdd, 9).handle(context.Background(), snap, 0)
	require.NoError(t, err)
	require.Empty(t, res)
	require.Equal(t, imap.ModSeq(9), snap.highestModSeq)

	// Silent updates are not reported.
	res, _, err = NewFetch(id, imap.NewFlagSet(imap.FlagFlagged), false, true, false, FetchFlagOpAdd, 10).handle(context.Background(), snap, 0)
	require.NoError(t, err)
	require.Empty(t, res)

	// UID commands add the UID.
	res, _, err = NewFetch(id, imap.NewFlagSet(imap.FlagAnswered), true, false, false, FetchFlagOpAdd, 11).handle(context.Background(), snap, 0)
	require.NoError(t, err)
	require.Equal(t, []string{`* 1 FETCH (FLAGS (\Answered \Flagged \Seen) UID 10)`}, responseStrings(res))
}

func TestFetchResponderWithCondStore(t *testing.T) {
	snap, id := newTestSnapshot(t, true, imap.NewFlagSet(imap.FlagSeen), 5)

	// Flag changes carry the UID and the mod-sequence.
	res, _, err := NewFetch(id, imap.NewFlagSet(imap.FlagFlagged), false, false, false, FetchFlagOpAdd, 7).handle(context.Background(), snap, 0)
	require.NoError(t, err)
	require.Equal(t, []string{`* 1 FETCH (FLAGS (\Flagged \Seen) UID 10 MODSEQ (7))`}, responseStrings(res))

	// The mod-sequence alone is reported as well.
	res, _, err = NewFetch(id, imap.NewFlagSet(imap.FlagFlagged), false, false, false, FetchFlagOpAdd, 9).handle(context.Background(), snap, 0)
	require.NoError(t, err)
	require.Equal(t, []string{`* 1 FETCH (FLAGS (\Flagged \Seen) UID 10 MODSEQ (9))`}, responseStrings(res))

	// Nothing is reported if the snapshot is up to date already.
	res, _, err = NewFetch(id, imap.NewFlagSet(imap.FlagFlagged), false, false, false, FetchFlagOpAdd, 9).handle(context.Background(), snap, 0)
	require.NoError(t, err)
	require.Empty(t, res)

	res, _, err = NewFetch(id, imap.NewFlagSet(imap.FlagFlagged), false, false, false, FetchFlagOpAdd, 0).handle(context.Background(), snap, 0)
	require.NoError(t, err)
	require.Empty(t, res)

	require.Equal(t, imap.ModSeq(9), snap.highestModSeq)

	// Silent updates leave out the flags but report the mod-sequence.
	res, _, err = NewFetch(id, imap.NewFlagSet(imap.FlagAnswered), true, true, false, FetchFlagOpAdd, 12).handle(context.Background(), snap, 0)
	require.NoError(t, err)
	require.Equal(t, []string{`* 1 FETCH (UID 10 MODSEQ (12))`}, responseStrings(res))

	// A lower mod-sequence never decreases the one of the snapshot.
	res, _, err = NewFetch(id, imap.NewFlagSet(imap.FlagDraft), false, false, false, FetchFlagOpAdd, 3).handle(context.Background(), snap, 0)
	require.NoError(t, err)
	require.Equal(t, []string{`* 1 FETCH (FLAGS (\Answered \Draft \Flagged \Seen) UID 10 MODSEQ (12))`}, responseStrings(res))
	require.Equal(t, imap.ModSeq(12), snap.highestModSeq)
}

func TestExpungeResponderRaisesHighestModSeq(t *testing.T) {
	snap, id := newTestSnapshot(t, true, imap.NewFlagSet(), 5)

	res, _, err := NewExpunge(id, 8).handle(context.Background(), snap, 0)
	require.NoError(t, err)
	require.Equal(t, []string{"* 1 EXPUNGE"}, responseStrings(res))
	require.Equal(t, imap.ModSeq(8), snap.highestModSeq)
}

func TestExistsResponderRaisesHighestModSeq(t *testing.T) {
	snap, _ := newTestSnapshot(t, true, imap.NewFlagSet(), 5)

	id := imap.NewInternalMessageID()

	responder := &targetedExists{resp: newExists(messageIDPair(id, "2"), 20, imap.NewFlagSet(), 9)}

	_, _, err := responder.handle(context.Background(), snap, 0)
	require.NoError(t, err)
	require.Equal(t, imap.ModSeq(9), snap.highestModSeq)

	modSeq, err := snap.getMessageModSeq(id)
	require.NoError(t, err)
	require.Equal(t, imap.ModSeq(9), modSeq)
}

func TestPopRespondersHoldsBackAfterExpunge(t *testing.T) {
	expungeID := imap.NewInternalMessageID()

	newResponders := func() []Responder {
		return []Responder{
			NewFetch(imap.NewInternalMessageID(), imap.NewFlagSet(), false, false, false, FetchFlagOpAdd, 1),
			NewExpunge(expungeID, 2),
			NewFetch(imap.NewInternalMessageID(), imap.NewFlagSet(), false, false, false, FetchFlagOpAdd, 3),
			&targetedExists{resp: newExists(messageIDPair(imap.NewInternalMessageID(), "x"), 20, imap.NewFlagSet(), 4)},
		}
	}

	t.Run("without CONDSTORE only the expunge is held back", func(t *testing.T) {
		state := &State{res: newResponders()}

		popped := state.popResponders(false)

		require.Len(t, popped, 3)
		require.Len(t, state.res, 1)
		require.IsType(t, &expunge{}, state.res[0])
	})

	t.Run("with CONDSTORE responders with a higher mod-sequence are held back", func(t *testing.T) {
		state := &State{res: newResponders()}
		state.EnableCondStore()

		popped := state.popResponders(false)

		require.Len(t, popped, 1)
		require.IsType(t, &fetch{}, popped[0])

		// The order is kept.
		require.Len(t, state.res, 3)
		require.IsType(t, &expunge{}, state.res[0])
		require.IsType(t, &fetch{}, state.res[1])
		require.IsType(t, &targetedExists{}, state.res[2])
	})

	t.Run("with CONDSTORE responders with a lower mod-sequence are not held back, the same one is", func(t *testing.T) {
		// The change with the lower mod-sequence comes after the expunge in the list.
		state := &State{res: []Responder{
			NewExpunge(expungeID, 5),
			NewFetch(imap.NewInternalMessageID(), imap.NewFlagSet(), false, false, false, FetchFlagOpAdd, 3),
			NewFetch(imap.NewInternalMessageID(), imap.NewFlagSet(), false, false, false, FetchFlagOpAdd, 6),
			NewFetch(imap.NewInternalMessageID(), imap.NewFlagSet(), false, false, false, FetchFlagOpAdd, 0),
			NewFetch(imap.NewInternalMessageID(), imap.NewFlagSet(), false, false, false, FetchFlagOpAdd, 5),
		}}
		state.EnableCondStore()

		popped := state.popResponders(false)

		// A client that records the mod-sequence of the expunge would not ask for it again.
		require.Len(t, popped, 2)
		require.Equal(t, imap.ModSeq(3), popped[0].(*fetch).modSeq)
		require.Equal(t, imap.ModSeq(0), popped[1].(*fetch).modSeq)

		require.Len(t, state.res, 3)
		require.IsType(t, &expunge{}, state.res[0])
		require.Equal(t, imap.ModSeq(6), state.res[1].(*fetch).modSeq)
		require.Equal(t, imap.ModSeq(5), state.res[2].(*fetch).modSeq)
	})

	t.Run("expunges are permitted", func(t *testing.T) {
		state := &State{res: newResponders()}
		state.EnableCondStore()

		require.Len(t, state.popResponders(true), 4)
		require.Empty(t, state.res)
	})
}

func TestFlagModSeqs(t *testing.T) {
	first := imap.NewInternalMessageID()
	second := imap.NewInternalMessageID()

	const (
		mbox1 = imap.InternalMailboxID(1)
		mbox2 = imap.InternalMailboxID(2)
	)

	modSeqs := newFlagModSeqs()

	modSeqs.add(5, db.MailboxMessageIDs{mbox1: {first}, mbox2: {first}})
	modSeqs.add(4, db.MailboxMessageIDs{mbox1: {first, second}})
	modSeqs.add(7, db.MailboxMessageIDs{mbox2: {first}})

	// The highest mod-sequence of a mailbox wins.
	require.Equal(t, imap.ModSeq(5), modSeqs.get(mbox1, first))
	require.Equal(t, imap.ModSeq(4), modSeqs.get(mbox1, second))
	require.Equal(t, imap.ModSeq(7), modSeqs.get(mbox2, first))

	// The database did not bump the message in the mailbox, or at all.
	require.Zero(t, modSeqs.get(mbox2, second))
	require.Zero(t, modSeqs.get(imap.InternalMailboxID(3), first))
	require.Zero(t, modSeqs.get(mbox1, imap.NewInternalMessageID()))
}

// queueRecorder is an update that records the order in which the states see it.
type queueRecorder struct {
	id   int
	seen *[]int
}

func (u *queueRecorder) Filter(*State) bool {
	*u.seen = append(*u.seen, u.id)

	return false
}

func (u *queueRecorder) Apply(context.Context, db.Transaction, *State) error {
	return nil
}

func (u *queueRecorder) String() string {
	return "queueRecorder"
}

func TestApplyQueuedUpdates(t *testing.T) {
	state := NewState(nil, "/", limits.DefaultLimits(), async.NoopPanicHandler{})

	var seen []int

	state.QueueUpdates(&queueRecorder{id: 1, seen: &seen}, &queueRecorder{id: 2, seen: &seen})

	require.NoError(t, state.ApplyQueuedUpdates(context.Background()))
	require.Equal(t, []int{1, 2}, seen)

	// Nothing is left in the queue, the barrier is not seen by anyone else.
	state.QueueUpdates(&queueRecorder{id: 3, seen: &seen})

	require.NoError(t, state.ApplyQueuedUpdates(context.Background()))
	require.Equal(t, []int{1, 2, 3}, seen)

	select {
	case update := <-state.GetStateUpdatesCh():
		t.Fatalf("unexpected update: %v", update)

	case <-time.After(50 * time.Millisecond):
	}

	// A closed queue is not waited for.
	state.closeUpdateQueue()

	require.NoError(t, state.ApplyQueuedUpdates(context.Background()))

	// A canceled context stops the call.
	other := NewState(nil, "/", limits.DefaultLimits(), async.NoopPanicHandler{})
	ctx, cancel := context.WithCancel(context.Background())

	cancel()

	require.ErrorIs(t, other.ApplyQueuedUpdates(ctx), context.Canceled)
}

func TestHeldBackModSeqLimit(t *testing.T) {
	state := &State{}

	_, ok := state.heldBackModSeqLimit()
	require.False(t, ok)

	state.res = []Responder{
		NewFetch(imap.NewInternalMessageID(), imap.NewFlagSet(), false, false, false, FetchFlagOpAdd, 3),
		NewExpunge(imap.NewInternalMessageID(), 9),
		NewExpunge(imap.NewInternalMessageID(), 6),
	}

	limit, ok := state.heldBackModSeqLimit()
	require.True(t, ok)
	require.Equal(t, imap.ModSeq(5), limit)
}
