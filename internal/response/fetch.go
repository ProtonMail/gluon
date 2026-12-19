package response

import (
	"fmt"

	"github.com/ProtonMail/gluon/imap"
)

type fetch struct {
	seq   imap.SeqID
	items []Item
}

func Fetch(seq imap.SeqID) *fetch {
	return &fetch{
		seq: seq,
	}
}

func (r *fetch) WithItems(items ...Item) *fetch {
	r.items = append(r.items, items...)
	return r
}

func (r *fetch) Send(s Session) error {
	return s.WriteResponse(r.String())
}

func (r *fetch) String() string {
	var items []string

	for _, item := range r.items {
		items = append(items, item.String())
	}

	return fmt.Sprintf(`* %v FETCH (%v)`, r.seq, join(items))
}

func (r *fetch) canSkip(other Response) bool {
	otherExists, isExists := other.(*exists)
	if isExists && r.seq < otherExists.count {
		return true
	}

	_, isRecent := other.(*recent)
	if isRecent {
		return true
	}

	otherFetch, isFetch := other.(*fetch)
	if isFetch && otherFetch.seq != r.seq {
		return true
	}

	return false
}

func (r *fetch) mergeWith(other Response) Response {
	otherFetch, ok := other.(*fetch)
	if !ok || otherFetch.seq != r.seq {
		return nil
	}

	// A newer response that reports a mod-sequence without FLAGS (e.g. for a silent STORE) must not be folded into an
	// older response that has FLAGS. The result would pair the old FLAGS with the new mod-sequence, and the client
	// would cache a state the message was never in.
	if fetchHasItem[*itemModSeq](r) && !fetchHasItem[*itemFlags](r) && fetchHasItem[*itemFlags](otherFetch) {
		return nil
	}

	for _, item := range r.items {
		otherFetch.items = appendOrMergeItem(otherFetch.items, item)
	}

	return otherFetch
}

// fetchHasItem reports whether the response has an item of the given type.
func fetchHasItem[T Item](r *fetch) bool {
	for _, item := range r.items {
		if _, ok := item.(T); ok {
			return true
		}
	}

	return false
}
