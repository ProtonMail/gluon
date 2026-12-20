package response

import (
	"fmt"
	"slices"

	"github.com/ProtonMail/gluon/imap"
)

type itemModified struct {
	set imap.SeqSet
}

// ItemModified creates the MODIFIED response code for the given UIDs or message sequence numbers. The values are
// sorted and compressed into ranges.
func ItemModified[T ~uint32](ids []T) *itemModified {
	return &itemModified{set: compressIDs(ids)}
}

func (c *itemModified) String() string {
	return fmt.Sprintf("MODIFIED %v", c.set)
}

// compressIDs sorts the given values, removes duplicates and compresses them into ranges.
func compressIDs[T ~uint32](ids []T) imap.SeqSet {
	sorted := slices.Clone(ids)
	slices.Sort(sorted)
	sorted = slices.Compact(sorted)

	var set imap.SeqSet

	for _, id := range sorted {
		if n := len(set); n > 0 && uint32(set[n-1].End)+1 == uint32(id) {
			set[n-1].End = imap.SeqID(id)
		} else {
			set = append(set, imap.SeqVal{Begin: imap.SeqID(id), End: imap.SeqID(id)})
		}
	}

	return set
}
