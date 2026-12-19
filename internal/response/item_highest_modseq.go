package response

import (
	"fmt"

	"github.com/ProtonMail/gluon/imap"
)

type itemHighestModSeq struct {
	modSeq imap.ModSeq
}

func ItemHighestModSeq(n imap.ModSeq) *itemHighestModSeq {
	return &itemHighestModSeq{modSeq: n}
}

func (c *itemHighestModSeq) String() string {
	return fmt.Sprintf("HIGHESTMODSEQ %v", c.modSeq)
}
