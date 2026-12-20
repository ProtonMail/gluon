package command

import (
	"fmt"

	"github.com/ProtonMail/gluon/rfcparser"
)

type Examine struct {
	Mailbox string

	// CondStore is true if the CONDSTORE select parameter was given.
	CondStore bool

	// QResync is nil if the QRESYNC select parameter was not given.
	QResync *QResyncParams
}

func (l Examine) String() string {
	return fmt.Sprintf("EXAMINE '%v'%v", l.Mailbox, selectParamsString(l.CondStore, l.QResync))
}

func (l Examine) SanitizedString() string {
	return fmt.Sprintf("EXAMINE '%v'%v", sanitizeString(l.Mailbox), selectParamsString(l.CondStore, l.QResync))
}

type ExamineCommandParser struct{}

func (ExamineCommandParser) FromParser(p *rfcparser.Parser) (Payload, error) {
	// examine         = "EXAMINE" SP mailbox [SP "(" select-param *(SP select-param) ")"]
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

	return &Examine{
		Mailbox:   mailbox.Value,
		CondStore: condStore,
		QResync:   qresync,
	}, nil
}
