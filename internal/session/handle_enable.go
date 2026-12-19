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
func (s *Session) handleEnable(_ context.Context, tag string, cmd *command.Enable, ch chan response.Response) error {
	// ENABLE is offered together with CONDSTORE only.
	if !s.condStoreAvailable {
		return response.Bad(tag).WithError(ErrEnableUnavailable)
	}

	var enabled []string

	for _, name := range cmd.Capabilities {
		if imap.Capability(strings.ToUpper(name)) == imap.CONDSTORE && s.state.EnableCondStore() {
			enabled = append(enabled, string(imap.CONDSTORE))
		}
	}

	if len(enabled) > 0 {
		sendSelectedHighestModSeq(s, ch)
	}

	ch <- response.Enabled(enabled...)

	ch <- response.Ok(tag).WithMessage("ENABLE")

	return nil
}
