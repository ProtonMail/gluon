package command

import (
	"fmt"

	"github.com/ProtonMail/gluon/rfcparser"
)

type Enable struct {
	// Capabilities are the requested capability names exactly as sent by the client.
	Capabilities []string
}

func (e Enable) String() string {
	return fmt.Sprintf("ENABLE %v", e.Capabilities)
}

func (e Enable) SanitizedString() string {
	return e.String()
}

type EnableCommandParser struct{}

func (EnableCommandParser) FromParser(p *rfcparser.Parser) (Payload, error) {
	// enable-command = "ENABLE" 1*(SP capability)
	var capabilities []string

	for {
		if err := p.Consume(rfcparser.TokenTypeSP, "expected space after command or capability"); err != nil {
			return nil, err
		}

		capability, err := p.ParseAtom()
		if err != nil {
			return nil, err
		}

		capabilities = append(capabilities, capability)

		if !p.Check(rfcparser.TokenTypeSP) {
			break
		}
	}

	return &Enable{Capabilities: capabilities}, nil
}
