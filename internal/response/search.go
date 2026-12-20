package response

import (
	"strconv"

	"slices"

	"github.com/ProtonMail/gluon/imap"
)

type search struct {
	seqs   []uint32
	modSeq imap.ModSeq
}

func Search(seqs ...uint32) *search {
	slices.Sort(seqs)

	return &search{
		seqs: seqs,
	}
}

// WithModSeq adds the highest mod-sequence of the matched messages. It is only rendered if there are results and the
// value is greater than zero.
func (r *search) WithModSeq(modSeq imap.ModSeq) *search {
	r.modSeq = modSeq
	return r
}

func (r *search) Send(s Session) error {
	return s.WriteResponse(r.String())
}

func (r *search) String() string {
	parts := []string{"*", "SEARCH"}

	if len(r.seqs) > 0 {
		var seqs []string

		for _, seq := range r.seqs {
			seqs = append(seqs, strconv.Itoa(int(seq)))
		}

		parts = append(parts, join(seqs))

		if r.modSeq > 0 {
			parts = append(parts, "(MODSEQ "+strconv.FormatUint(uint64(r.modSeq), 10)+")")
		}
	}

	return join(parts)
}
