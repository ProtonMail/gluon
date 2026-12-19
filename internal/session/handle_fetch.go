package session

import (
	"context"
	"errors"

	"github.com/ProtonMail/gluon/imap/command"
	"github.com/ProtonMail/gluon/internal/contexts"
	"github.com/ProtonMail/gluon/internal/response"
	"github.com/ProtonMail/gluon/internal/state"
	"github.com/ProtonMail/gluon/profiling"
	"github.com/ProtonMail/gluon/reporter"
)

func (s *Session) handleFetch(ctx context.Context, tag string, cmd *command.Fetch, mailbox *state.Mailbox, ch chan response.Response) (response.Response, error) {
	if contexts.IsUID(ctx) {
		profiling.Start(ctx, profiling.CmdTypeUIDFetch)
		defer profiling.Stop(ctx, profiling.CmdTypeUIDFetch)
	} else {
		profiling.Start(ctx, profiling.CmdTypeFetch)
		defer profiling.Stop(ctx, profiling.CmdTypeFetch)
	}

	if cmd.Vanished {
		// The VANISHED modifier is only valid for UID FETCH with CHANGEDSINCE once QRESYNC is enabled (RFC 7162
		// section 3.2.6).
		switch {
		case !s.state.QResyncEnabled():
			return response.Bad(tag).WithError(ErrQResyncNotEnabled), nil

		case !contexts.IsUID(ctx):
			return response.Bad(tag).WithError(ErrVanishedWithoutUID), nil

		case cmd.ChangedSince == nil:
			return response.Bad(tag).WithError(ErrVanishedWithoutChangedSince), nil
		}
	}

	if fetchEnablesCondStore(cmd) {
		if err := s.enableCondStore(ctx, ch, contexts.IsUID(ctx)); err != nil {
			return response.Bad(tag).WithError(err), nil
		}
	}

	if err := mailbox.Fetch(ctx, cmd, ch); errors.Is(err, state.ErrNoSuchMessage) {
		return response.Bad(tag).WithError(err), nil
	} else if err != nil {
		if shouldReportIMAPCommandError(err) {
			// there's no events like this in sentry so far.
			reporter.MessageWithContext(ctx,
				"Failed to fetch messages",
				reporter.Context{"error": err},
			)
		}

		return nil, err
	}

	var items []response.Item

	if mailbox.ExpungeIssued() {
		items = append(items, response.ItemExpungeIssued())
	}

	return response.Ok(tag).
		WithItems(items...).
		WithMessage(okMessage(ctx)), nil
}

// fetchEnablesCondStore reports whether the FETCH command enables CONDSTORE (RFC 7162 section 3.1).
func fetchEnablesCondStore(cmd *command.Fetch) bool {
	if cmd.ChangedSince != nil {
		return true
	}

	for _, attribute := range cmd.Attributes {
		if _, ok := attribute.(*command.FetchAttributeModSeq); ok {
			return true
		}
	}

	return false
}
