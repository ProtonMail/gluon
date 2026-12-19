package command

import (
	"fmt"
	"strings"

	"github.com/ProtonMail/gluon/imap"
	"github.com/ProtonMail/gluon/rfcparser"
)

// QResyncSeqMatchData is the optional message sequence match data of the QRESYNC select parameter.
type QResyncSeqMatchData struct {
	KnownSeqSet []SeqRange
	KnownUIDSet []SeqRange
}

// QResyncParams are the parameters of the QRESYNC select parameter as defined in RFC 7162.
type QResyncParams struct {
	UIDValidity imap.UID
	ModSeq      imap.ModSeq

	// KnownUIDs is nil if the client did not send a known-uids set.
	KnownUIDs []SeqRange

	// SeqMatchData is nil if the client did not send seq-match-data.
	SeqMatchData *QResyncSeqMatchData
}

func (q QResyncParams) String() string {
	var sb strings.Builder

	fmt.Fprintf(&sb, "QRESYNC (%v %v", q.UIDValidity, q.ModSeq)

	if q.KnownUIDs != nil {
		fmt.Fprintf(&sb, " %v", q.KnownUIDs)
	}

	if q.SeqMatchData != nil {
		fmt.Fprintf(&sb, " (%v %v)", q.SeqMatchData.KnownSeqSet, q.SeqMatchData.KnownUIDSet)
	}

	sb.WriteString(")")

	return sb.String()
}

type Select struct {
	Mailbox string

	// CondStore is true if the CONDSTORE select parameter was given.
	CondStore bool

	// QResync is nil if the QRESYNC select parameter was not given.
	QResync *QResyncParams
}

func selectParamsString(condStore bool, qresync *QResyncParams) string {
	var params []string

	if condStore {
		params = append(params, "CONDSTORE")
	}

	if qresync != nil {
		params = append(params, qresync.String())
	}

	if len(params) == 0 {
		return ""
	}

	return fmt.Sprintf(" (%v)", strings.Join(params, " "))
}

func (l Select) String() string {
	return fmt.Sprintf("SELECT '%v'%v", l.Mailbox, selectParamsString(l.CondStore, l.QResync))
}

func (l Select) SanitizedString() string {
	return fmt.Sprintf("SELECT '%v'%v", sanitizeString(l.Mailbox), selectParamsString(l.CondStore, l.QResync))
}

type SelectCommandParser struct{}

func (SelectCommandParser) FromParser(p *rfcparser.Parser) (Payload, error) {
	// select          = "SELECT" SP mailbox [SP "(" select-param *(SP select-param) ")"]
	if err := p.Consume(rfcparser.TokenTypeSP, "expected space after command"); err != nil {
		return nil, err
	}

	mailbox, err := ParseMailbox(p)
	if err != nil {
		return nil, err
	}

	condStore, qresync, err := parseOptionalSelectParams(p)
	if err != nil {
		return nil, err
	}

	return &Select{
		Mailbox:   mailbox.Value,
		CondStore: condStore,
		QResync:   qresync,
	}, nil
}

// parseOptionalSelectParams parses the optional select parameter list of SELECT and EXAMINE.
func parseOptionalSelectParams(p *rfcparser.Parser) (bool, *QResyncParams, error) {
	// select-params   = SP "(" select-param *(SP select-param) ")"
	// select-param    = "CONDSTORE" / "QRESYNC" SP "(" ... ")"
	if ok, err := p.Matches(rfcparser.TokenTypeSP); err != nil {
		return false, nil, err
	} else if !ok {
		return false, nil, nil
	}

	if err := p.Consume(rfcparser.TokenTypeLParen, "expected ( for select parameters start"); err != nil {
		return false, nil, err
	}

	var (
		condStore bool
		qresync   *QResyncParams
	)

	for {
		name, err := p.CollectBytesWhileMatches(rfcparser.TokenTypeChar)
		if err != nil {
			return false, nil, err
		}

		nameStr := name.IntoString().ToLower()

		switch nameStr.Value {
		case "condstore":
			if condStore {
				return false, nil, p.MakeErrorAtOffset("duplicate select parameter 'CONDSTORE'", nameStr.Offset)
			}

			condStore = true

		case "qresync":
			if qresync != nil {
				return false, nil, p.MakeErrorAtOffset("duplicate select parameter 'QRESYNC'", nameStr.Offset)
			}

			if err := p.Consume(rfcparser.TokenTypeSP, "expected space after QRESYNC"); err != nil {
				return false, nil, err
			}

			params, err := parseQResyncParams(p)
			if err != nil {
				return false, nil, err
			}

			qresync = params

		default:
			return false, nil, p.MakeErrorAtOffset(fmt.Sprintf("unknown select parameter '%v'", nameStr.Value), nameStr.Offset)
		}

		if ok, err := p.Matches(rfcparser.TokenTypeSP); err != nil {
			return false, nil, err
		} else if !ok {
			break
		}
	}

	if err := p.Consume(rfcparser.TokenTypeRParen, "expected ) for select parameters end"); err != nil {
		return false, nil, err
	}

	return condStore, qresync, nil
}

func parseQResyncParams(p *rfcparser.Parser) (*QResyncParams, error) {
	// select-param    =/ "QRESYNC" SP "(" uidvalidity SP mod-sequence-value [SP known-uids]
	//                    [SP seq-match-data] ")"
	// seq-match-data  = "(" known-sequence-set SP known-uid-set ")"
	if err := p.Consume(rfcparser.TokenTypeLParen, "expected ( for QRESYNC parameters start"); err != nil {
		return nil, err
	}

	var result QResyncParams

	uidValidity, err := parseUIDValue(p)
	if err != nil {
		return nil, err
	}

	result.UIDValidity = uidValidity

	if err := p.Consume(rfcparser.TokenTypeSP, "expected space after UID validity"); err != nil {
		return nil, err
	}

	modSeq, err := ParseModSeqValue(p)
	if err != nil {
		return nil, err
	}

	result.ModSeq = modSeq

	if ok, err := p.Matches(rfcparser.TokenTypeSP); err != nil {
		return nil, err
	} else if ok {
		if !p.Check(rfcparser.TokenTypeLParen) {
			knownUIDs, err := ParseSeqSet(p)
			if err != nil {
				return nil, err
			}

			result.KnownUIDs = knownUIDs

			if ok, err := p.Matches(rfcparser.TokenTypeSP); err != nil {
				return nil, err
			} else if ok {
				data, err := parseQResyncSeqMatchData(p)
				if err != nil {
					return nil, err
				}

				result.SeqMatchData = data
			}
		} else {
			data, err := parseQResyncSeqMatchData(p)
			if err != nil {
				return nil, err
			}

			result.SeqMatchData = data
		}
	}

	if err := p.Consume(rfcparser.TokenTypeRParen, "expected ) for QRESYNC parameters end"); err != nil {
		return nil, err
	}

	return &result, nil
}

func parseQResyncSeqMatchData(p *rfcparser.Parser) (*QResyncSeqMatchData, error) {
	if err := p.Consume(rfcparser.TokenTypeLParen, "expected ( for sequence match data start"); err != nil {
		return nil, err
	}

	knownSeqSet, err := ParseSeqSet(p)
	if err != nil {
		return nil, err
	}

	if err := p.Consume(rfcparser.TokenTypeSP, "expected space after known sequence set"); err != nil {
		return nil, err
	}

	knownUIDSet, err := ParseSeqSet(p)
	if err != nil {
		return nil, err
	}

	if err := p.Consume(rfcparser.TokenTypeRParen, "expected ) for sequence match data end"); err != nil {
		return nil, err
	}

	return &QResyncSeqMatchData{KnownSeqSet: knownSeqSet, KnownUIDSet: knownUIDSet}, nil
}
