package session

import (
	"context"

	"github.com/ProtonMail/gluon/imap/command"
	"github.com/ProtonMail/gluon/internal/contexts"
	"github.com/ProtonMail/gluon/internal/response"
	"github.com/ProtonMail/gluon/internal/state"
	"github.com/ProtonMail/gluon/profiling"
)

func (s *Session) handleExpunge(ctx context.Context, tag string, cmd *command.Expunge, mailbox *state.Mailbox, ch chan response.Response) (response.Response, error) {
	profiling.Start(ctx, profiling.CmdTypeExpunge)
	defer profiling.Stop(ctx, profiling.CmdTypeExpunge)

	if mailbox.ReadOnly() {
		return nil, ErrReadOnly
	}

	if err := mailbox.Expunge(ctx, nil); err != nil {
		return nil, err
	}

	issued := mailbox.ExpungeIssued()

	if err := flush(ctx, mailbox, true, ch); err != nil {
		return nil, err
	}

	items, err := s.highestModSeqAfterExpunge(ctx, mailbox, issued)
	if err != nil {
		return nil, err
	}

	return response.Ok(tag).WithItems(items...).WithMessage("EXPUNGE"), nil
}

func (s *Session) handleUIDExpunge(ctx context.Context, tag string, cmd *command.UIDExpunge, mailbox *state.Mailbox, ch chan response.Response) (response.Response, error) {
	profiling.Start(ctx, profiling.CmdTypeExpunge)
	defer profiling.Stop(ctx, profiling.CmdTypeExpunge)

	ctx = contexts.AsUID(ctx)

	if mailbox.ReadOnly() {
		return nil, ErrReadOnly
	}

	if err := mailbox.Expunge(ctx, cmd.SeqSet); err != nil {
		return nil, err
	}

	issued := mailbox.ExpungeIssued()

	if err := flush(ctx, mailbox, true, ch); err != nil {
		return nil, err
	}

	items, err := s.highestModSeqAfterExpunge(ctx, mailbox, issued)
	if err != nil {
		return nil, err
	}

	return response.Ok(tag).WithItems(items...).WithMessage("EXPUNGE"), nil
}

// highestModSeqAfterExpunge returns the HIGHESTMODSEQ item for the tagged OK of a command that expunged messages from
// the selected mailbox. A client that enabled QRESYNC learns the new highest mod-sequence from it (RFC 7162
// section 3.2.7), because VANISHED carries no mod-sequence.
func (s *Session) highestModSeqAfterExpunge(ctx context.Context, mailbox *state.Mailbox, issued bool) ([]response.Item, error) {
	if !issued || !s.state.QResyncEnabled() {
		return nil, nil
	}

	modSeq, err := mailbox.HighestModSeq(ctx)
	if err != nil {
		return nil, err
	}

	return []response.Item{highestModSeqItem(modSeq)}, nil
}
