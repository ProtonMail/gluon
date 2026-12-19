package session

import (
	"context"

	"github.com/ProtonMail/gluon/imap/command"
	"github.com/ProtonMail/gluon/internal/contexts"
	"github.com/ProtonMail/gluon/internal/response"
	"github.com/ProtonMail/gluon/internal/state"
	"github.com/ProtonMail/gluon/profiling"
	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/ianaindex"
)

func (s *Session) handleSearch(ctx context.Context, tag string, cmd *command.Search, mailbox *state.Mailbox, ch chan response.Response) (response.Response, error) {
	if contexts.IsUID(ctx) {
		profiling.Start(ctx, profiling.CmdTypeUIDSearch)
		defer profiling.Stop(ctx, profiling.CmdTypeUIDSearch)
	} else {
		profiling.Start(ctx, profiling.CmdTypeSearch)
		defer profiling.Stop(ctx, profiling.CmdTypeSearch)
	}

	var decoder *encoding.Decoder

	if len(cmd.Charset) != 0 {
		encoding, err := ianaindex.IANA.Encoding(cmd.Charset)
		if err != nil {
			return nil, response.No(tag).WithItems(response.ItemBadCharset())
		}

		decoder = encoding.NewDecoder()
	} else {
		decoder = encoding.Nop.NewDecoder()
	}

	usesModSeq := searchKeysUseModSeq(cmd.Keys)

	if usesModSeq {
		if err := s.enableCondStore(ctx, ch, false); err != nil {
			return response.Bad(tag).WithError(err), nil
		}
	}

	seq, modSeq, err := mailbox.Search(ctx, cmd.Keys, decoder)
	if err != nil {
		return nil, err
	}

	searchResponse := response.Search(seq...)

	if usesModSeq {
		searchResponse = searchResponse.WithModSeq(modSeq)
	}

	select {
	case ch <- searchResponse:

	case <-ctx.Done():
		return nil, ctx.Err()
	}

	var items []response.Item

	if mailbox.ExpungeIssued() {
		items = append(items, response.ItemExpungeIssued())
	}

	return response.Ok(tag).
		WithItems(items...).
		WithMessage(okMessage(ctx)), nil
}
