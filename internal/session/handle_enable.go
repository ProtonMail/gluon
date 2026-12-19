package session

import (
	"context"
	"strings"

	"github.com/ProtonMail/gluon/imap"
	"github.com/ProtonMail/gluon/imap/command"
	"github.com/ProtonMail/gluon/internal/response"
)

// handleEnable handles the ENABLE command (RFC 5161). Capabilities that are unknown or cannot be enabled are ignored
// and the response only lists the capabilities this command enabled.
func (s *Session) handleEnable(ctx context.Context, tag string, cmd *command.Enable, ch chan response.Response) error {
	// ENABLE is offered together with CONDSTORE only.
	if !s.condStoreAvailable {
		return response.Bad(tag).WithError(ErrEnableUnavailable)
	}

	var (
		enabled []string

		// condStoreNew is true if CONDSTORE was enabled by this command, no matter by which capability.
		condStoreNew bool
	)

	// QRESYNC implies CONDSTORE. Both are reported if the client asked for both, no matter in which order, so that
	// ENABLE QRESYNC CONDSTORE and ENABLE CONDSTORE QRESYNC lead to the same state (RFC 7162 section 3.2.3).
	requested := make(map[imap.Capability]struct{}, len(cmd.Capabilities))

	for _, name := range cmd.Capabilities {
		requested[imap.Capability(strings.ToUpper(name))] = struct{}{}
	}

	if _, ok := requested[imap.QRESYNC]; ok {
		if s.state.EnableCondStore() {
			condStoreNew = true
		}

		if s.state.EnableQResync() {
			enabled = append(enabled, string(imap.QRESYNC))
		}
	}

	if _, ok := requested[imap.CONDSTORE]; ok {
		if s.state.EnableCondStore() {
			condStoreNew = true
		}

		if condStoreNew {
			enabled = append(enabled, string(imap.CONDSTORE))
		}
	}

	if condStoreNew {
		if err := sendSelectedHighestModSeq(ctx, s, ch, true); err != nil {
			return err
		}
	}

	ch <- response.Enabled(enabled...)

	ch <- response.Ok(tag).WithMessage("ENABLE")

	return nil
}
