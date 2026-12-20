package session

import (
	"context"

	"github.com/ProtonMail/gluon/imap"
	"github.com/ProtonMail/gluon/imap/command"
	"github.com/ProtonMail/gluon/internal/response"
	"github.com/ProtonMail/gluon/internal/state"
	"github.com/ProtonMail/gluon/profiling"
)

func (s *Session) handleStatus(ctx context.Context, tag string, cmd *command.Status, ch chan response.Response) error {
	profiling.Start(ctx, profiling.CmdTypeStatus)
	defer profiling.Stop(ctx, profiling.CmdTypeStatus)

	for _, att := range cmd.Attributes {
		if att != command.StatusAttributeHighestModSeq {
			continue
		}

		if err := s.enableCondStore(ctx, ch, true); err != nil {
			return response.Bad(tag).WithError(err)
		}

		break
	}

	nameUTF8, err := s.decodeMailboxName(cmd.Mailbox)
	if err != nil {
		return err
	}

	// The status of a mailbox that is not selected is read with aggregate queries instead of loading all its messages.
	status, unselected, err := s.state.MailboxStatus(ctx, nameUTF8)
	if err != nil {
		return err
	}

	if unselected {
		responses, err := s.state.Flush(ctx, true)
		if err != nil {
			return err
		}

		for _, res := range responses {
			ch <- res
		}

		var items []response.Item

		for _, att := range cmd.Attributes {
			switch att {
			case command.StatusAttributeMessages:
				items = append(items, response.ItemMessages(status.Messages))

			case command.StatusAttributeRecent:
				items = append(items, response.ItemRecent(status.Recent))

			case command.StatusAttributeUIDNext:
				items = append(items, response.ItemUIDNext(status.UIDNext))

			case command.StatusAttributeUIDValidity:
				items = append(items, response.ItemUIDValidity(status.UIDValidity))

			case command.StatusAttributeUnseen:
				items = append(items, response.ItemUnseen(uint32(status.Unseen)))

			case command.StatusAttributeHighestModSeq:
				items = append(items, highestModSeqItem(status.HighestModSeq))
			}
		}

		ch <- response.Status().WithMailbox(cmd.Mailbox).WithItems(items...)
	} else if err := s.state.Mailbox(ctx, nameUTF8, func(mailbox *state.Mailbox) error {
		if mailbox.Selected() {
			if err := flush(ctx, mailbox, true, ch); err != nil {
				return err
			}
		}

		var items []response.Item

		for _, att := range cmd.Attributes {
			switch att {
			case command.StatusAttributeMessages:
				items = append(items, response.ItemMessages(mailbox.Count()))

			case command.StatusAttributeRecent:
				items = append(items, response.ItemRecent(mailbox.GetMessagesWithFlagCount(imap.FlagRecent)))

			case command.StatusAttributeUIDNext:
				uidNext, err := mailbox.UIDNext(ctx)
				if err != nil {
					return err
				}

				items = append(items, response.ItemUIDNext(uidNext))

			case command.StatusAttributeUIDValidity:
				items = append(items, response.ItemUIDValidity(mailbox.UIDValidity()))

			case command.StatusAttributeUnseen:
				items = append(items, response.ItemUnseen(uint32(mailbox.GetMessagesWithoutFlagCount(imap.FlagSeen))))

			case command.StatusAttributeHighestModSeq:
				highestModSeq, err := mailbox.HighestModSeq(ctx)
				if err != nil {
					return err
				}

				items = append(items, highestModSeqItem(highestModSeq))
			}
		}

		ch <- response.Status().WithMailbox(cmd.Mailbox).WithItems(items...)

		return nil
	}); err != nil {
		return err
	}

	ch <- response.Ok(tag).WithMessage("STATUS")

	return nil
}
