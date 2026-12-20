package response

import (
	"fmt"

	"github.com/ProtonMail/gluon/imap"
)

type itemModSeq struct {
	modSeq imap.ModSeq
}

func ItemModSeq(n imap.ModSeq) *itemModSeq {
	return &itemModSeq{modSeq: n}
}

func (c *itemModSeq) String() string {
	return fmt.Sprintf("MODSEQ (%v)", c.modSeq)
}

// mergeWith keeps the larger of the two mod-sequences, as a FETCH response must not contain MODSEQ twice.
func (c *itemModSeq) mergeWith(other Item) Item {
	otherModSeq, ok := other.(*itemModSeq)
	if !ok {
		return nil
	}

	return ItemModSeq(max(c.modSeq, otherModSeq.modSeq))
}
