package session

import (
	"context"
	"errors"

	"github.com/ProtonMail/gluon/imap"
	"github.com/ProtonMail/gluon/imap/command"
	"github.com/ProtonMail/gluon/internal/contexts"
	"github.com/ProtonMail/gluon/internal/response"
	"github.com/ProtonMail/gluon/internal/state"
	"github.com/ProtonMail/gluon/observability"
	"github.com/ProtonMail/gluon/observability/metrics"
	"github.com/ProtonMail/gluon/profiling"
	"github.com/bradenaw/juniper/xslices"
)

func (s *Session) handleStore(ctx context.Context, tag string, cmd *command.Store, mailbox *state.Mailbox, ch chan response.Response) (response.Response, error) {
	if contexts.IsUID(ctx) {
		profiling.Start(ctx, profiling.CmdTypeUIDStore)
		defer profiling.Stop(ctx, profiling.CmdTypeUIDStore)
	} else {
		profiling.Start(ctx, profiling.CmdTypeStore)
		defer profiling.Stop(ctx, profiling.CmdTypeStore)
	}

	if cmd.Silent {
		ctx = contexts.AsSilent(ctx)
	}

	if mailbox.ReadOnly() {
		return nil, ErrReadOnly
	}

	flags, err := validateStoreFlags(cmd.Flags)
	if err != nil {
		return response.Bad(tag).WithError(err), nil
	}

	if cmd.UnchangedSince != nil {
		if err := s.enableCondStore(ch); err != nil {
			return response.Bad(tag).WithError(err), nil
		}
	}

	rejected, err := mailbox.Store(ctx, cmd.SeqSet, cmd.Action, flags, cmd.UnchangedSince)
	if errors.Is(err, state.ErrNoSuchMessage) {
		return response.Bad(tag).WithError(err), nil
	} else if err != nil {
		// A result of either a failed request (API unreachable), or the message does not exist on remote.
		observability.AddMessageRelatedMetric(ctx, metrics.GenerateFailedToStoreFlagsOnMessages())

		return nil, err
	}

	// The FETCH response of a UID STORE must not be held back (RFC 7162 section 3.1.3).
	if err := flush(ctx, mailbox, contexts.IsUID(ctx) && s.state.CondStoreEnabled(), ch); err != nil {
		return nil, err
	}

	var items []response.Item

	if len(rejected) > 0 {
		// The client has to learn about the messages that were not modified (RFC 7162 section 3.1.3).
		for _, res := range mailbox.RejectionResponses(rejected, cmd.Silent) {
			ch <- res
		}

		items = append(items, modifiedItem(ctx, rejected))
	} else if mailbox.ExpungeIssued() {
		items = append(items, response.ItemExpungeIssued())
	}

	return response.Ok(tag).
		WithItems(items...).
		WithMessage(okMessage(ctx)), nil
}

// modifiedItem creates the MODIFIED response code. It lists UIDs for UID STORE and message sequence numbers otherwise.
func modifiedItem(ctx context.Context, rejected []state.StoreRejection) response.Item {
	if contexts.IsUID(ctx) {
		return response.ItemModified(xslices.Map(rejected, func(r state.StoreRejection) imap.UID { return r.UID }))
	}

	return response.ItemModified(xslices.Map(rejected, func(r state.StoreRejection) imap.SeqID { return r.Seq }))
}
