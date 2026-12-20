package response

import (
	"slices"
	"strings"

	"github.com/ProtonMail/gluon/imap"
)

// maxVanishedSetLength is the maximum length of the known UID set of one VANISHED line. RFC 7162 recommends to keep
// lines shorter than 8192 characters.
const maxVanishedSetLength = 4000

type vanished struct {
	uids    []imap.UID
	earlier bool
}

// Vanished creates a VANISHED response for the given UIDs. The UIDs are sorted and deduplicated.
func Vanished(uids []imap.UID) *vanished {
	sorted := slices.Clone(uids)
	slices.Sort(sorted)

	return &vanished{uids: slices.Compact(sorted)}
}

// WithEarlier turns the response into a VANISHED (EARLIER) response.
func (r *vanished) WithEarlier() *vanished {
	r.earlier = true
	return r
}

// Send writes the response. Large sets are split into multiple lines. Nothing is written if there are no UIDs.
func (r *vanished) Send(s Session) error {
	var (
		line   strings.Builder
		length int
	)

	flush := func() error {
		if line.Len() == 0 {
			return nil
		}

		err := s.WriteResponse(r.prefix() + line.String())

		line.Reset()

		length = 0

		return err
	}

	for _, val := range compressIDs(r.uids) {
		part := val.String()

		if length > 0 && length+1+len(part) > maxVanishedSetLength {
			if err := flush(); err != nil {
				return err
			}
		}

		if length > 0 {
			line.WriteByte(',')

			length++
		}

		line.WriteString(part)

		length += len(part)
	}

	return flush()
}

// String renders the whole response on a single line.
func (r *vanished) String() string {
	return strings.TrimSuffix(r.prefix()+compressIDs(r.uids).String(), " ")
}

func (r *vanished) prefix() string {
	if r.earlier {
		return "* VANISHED (EARLIER) "
	}

	return "* VANISHED "
}

// canSkip is always false because VANISHED changes the message sequence numbers of the client, so no response can
// be moved across it.
func (r *vanished) canSkip(Response) bool {
	return false
}

// mergeWith merges two directly consecutive non EARLIER responses.
func (r *vanished) mergeWith(other Response) Response {
	otherVanished, ok := other.(*vanished)
	if !ok || r.earlier || otherVanished.earlier {
		return nil
	}

	return Vanished(slices.Concat(otherVanished.uids, r.uids))
}
