package session

import (
	"errors"

	"github.com/ProtonMail/gluon/imap"
	"github.com/ProtonMail/gluon/imap/command"
	"github.com/ProtonMail/gluon/internal/response"
)

var (
	ErrCondStoreUnavailable = errors.New("CONDSTORE is not available")
	ErrQResyncNotEnabled    = errors.New("QRESYNC is not enabled")
	ErrEnableUnavailable    = errors.New("ENABLE is not available")

	ErrVanishedWithoutUID          = errors.New("the VANISHED modifier requires UID FETCH")
	ErrVanishedWithoutChangedSince = errors.New("the VANISHED modifier requires CHANGEDSINCE")
)

// requireCondStore enables CONDSTORE for the session without telling the client about it. It returns
// ErrCondStoreUnavailable if the capability is not offered, e.g. because it was turned off via feature flag.
// It returns true if CONDSTORE was not enabled before.
func (s *Session) requireCondStore() (bool, error) {
	if !s.condStoreAvailable {
		return false, ErrCondStoreUnavailable
	}

	return s.state.EnableCondStore(), nil
}

// enableCondStore enables CONDSTORE for the session as a side effect of a command that implicitly enables it. If a
// mailbox is selected and CONDSTORE was not enabled before, the highest mod-sequence of the mailbox is reported as
// required by RFC 7162 section 3.1.
func (s *Session) enableCondStore(ch chan response.Response) error {
	newlyEnabled, err := s.requireCondStore()
	if err != nil {
		return err
	}

	if newlyEnabled {
		sendSelectedHighestModSeq(s, ch)
	}

	return nil
}

func sendSelectedHighestModSeq(s *Session, ch chan response.Response) {
	if modSeq, ok := s.state.SelectedHighestModSeq(); ok {
		ch <- response.Ok().WithItems(highestModSeqItem(modSeq)).WithMessage("Highest")
	}
}

// highestModSeqItem creates the HIGHESTMODSEQ item. Mod-sequences start at 1, an empty mailbox reports 1 as well.
func highestModSeqItem(modSeq imap.ModSeq) response.Item {
	return response.ItemHighestModSeq(max(modSeq, 1))
}

// searchKeysUseModSeq reports whether any of the search keys, including nested ones, is a MODSEQ search key.
func searchKeysUseModSeq(keys []command.SearchKey) bool {
	for _, key := range keys {
		switch key := key.(type) {
		case *command.SearchKeyModSeq:
			return true

		case *command.SearchKeyNot:
			if searchKeysUseModSeq([]command.SearchKey{key.Key}) {
				return true
			}

		case *command.SearchKeyOr:
			if searchKeysUseModSeq([]command.SearchKey{key.Key1, key.Key2}) {
				return true
			}

		case *command.SearchKeyList:
			if searchKeysUseModSeq(key.Keys) {
				return true
			}
		}
	}

	return false
}

// checkSelectParams validates the select parameters of SELECT and EXAMINE and enables CONDSTORE if it was requested.
// The HIGHESTMODSEQ of the newly selected mailbox is sent by the command itself, so the implicit report of
// enableCondStore, which refers to the previously selected mailbox, is not wanted here. It returns a tagged BAD
// response as error.
func (s *Session) checkSelectParams(tag string, condStore, qResync bool) error {
	// The QRESYNC parameter is only valid after the client enabled QRESYNC (RFC 7162 section 3.2.3). Enabling QRESYNC
	// also enabled CONDSTORE.
	if qResync && !s.state.QResyncEnabled() {
		return response.Bad(tag).WithError(ErrQResyncNotEnabled)
	}

	if condStore {
		if _, err := s.requireCondStore(); err != nil {
			return response.Bad(tag).WithError(err)
		}
	}

	return nil
}
