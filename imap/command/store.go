package command

import (
	"fmt"

	"github.com/ProtonMail/gluon/imap"
	"github.com/ProtonMail/gluon/rfcparser"
)

type StoreAction int

const (
	StoreActionAddFlags StoreAction = iota
	StoreActionRemFlags
	StoreActionSetFlags
)

func (s StoreAction) String() string {
	switch s {
	case StoreActionAddFlags:
		return "+FLAGS"
	case StoreActionRemFlags:
		return "+FLAGS"
	case StoreActionSetFlags:
		return "FLAGS"
	default:
		return "UNKNOWN"
	}
}

type Store struct {
	SeqSet []SeqRange
	Action StoreAction
	Flags  []string
	Silent bool

	// UnchangedSince is the value of the UNCHANGEDSINCE store modifier, nil if the modifier was not given.
	UnchangedSince *imap.ModSeq
}

func (s Store) String() string {
	silentStr := ""
	if s.Silent {
		silentStr = ".SILENT"
	}

	unchangedSinceStr := ""
	if s.UnchangedSince != nil {
		unchangedSinceStr = fmt.Sprintf("(UNCHANGEDSINCE %v) ", *s.UnchangedSince)
	}

	return fmt.Sprintf("STORE %v %v%v%v %v", s.SeqSet, unchangedSinceStr, s.Action.String(), silentStr, s.Flags)
}

func (s Store) SanitizedString() string {
	return s.String()
}

type StoreCommandParser struct{}

func (StoreCommandParser) FromParser(p *rfcparser.Parser) (Payload, error) {
	//nolint:dupword
	// store           = "STORE" SP sequence-set SP [store-modifiers SP] store-att-flags
	// store-att-flags = (["+" / "-"] "FLAGS" [".SILENT"]) SP
	//                  (flag-list / (flag *(SP flag)))
	if err := p.Consume(rfcparser.TokenTypeSP, "expected space after command"); err != nil {
		return nil, err
	}

	seqSet, err := ParseSeqSet(p)
	if err != nil {
		return nil, err
	}

	if err := p.Consume(rfcparser.TokenTypeSP, "expected space after sequence set"); err != nil {
		return nil, err
	}

	var unchangedSince *imap.ModSeq

	if ok, err := p.Matches(rfcparser.TokenTypeLParen); err != nil {
		return nil, err
	} else if ok {
		// store-modifiers = "(" store-modifier *(SP store-modifier) ")"
		// store-modifier  = "UNCHANGEDSINCE" SP mod-sequence-valzer
		modSeq, err := parseUnchangedSince(p)
		if err != nil {
			return nil, err
		}

		unchangedSince = &modSeq

		if err := p.Consume(rfcparser.TokenTypeSP, "expected space after store modifiers"); err != nil {
			return nil, err
		}
	}

	var action StoreAction

	if ok, err := p.Matches(rfcparser.TokenTypePlus); err != nil {
		return nil, err
	} else if !ok {
		if ok, err := p.Matches(rfcparser.TokenTypeMinus); err != nil {
			return nil, err
		} else if ok {
			action = StoreActionRemFlags
		} else {
			action = StoreActionSetFlags
		}
	} else {
		action = StoreActionAddFlags
	}

	if err := p.ConsumeBytesFold('F', 'L', 'A', 'G', 'S'); err != nil {
		return nil, err
	}

	var silent bool

	if ok, err := p.Matches(rfcparser.TokenTypePeriod); err != nil {
		return nil, err
	} else if ok {
		if err := p.ConsumeBytesFold('S', 'I', 'L', 'E', 'N', 'T'); err != nil {
			return nil, err
		}

		silent = true
	}

	if err := p.Consume(rfcparser.TokenTypeSP, "expected space after FLAGS"); err != nil {
		return nil, err
	}

	flags, err := parseStoreFlags(p)
	if err != nil {
		return nil, err
	}

	return &Store{
		SeqSet: seqSet,
		Action: action,
		Flags:  flags,
		Silent: silent,

		UnchangedSince: unchangedSince,
	}, nil
}

func parseUnchangedSince(p *rfcparser.Parser) (imap.ModSeq, error) {
	name, err := p.CollectBytesWhileMatches(rfcparser.TokenTypeChar)
	if err != nil {
		return 0, err
	}

	if nameStr := name.IntoString().ToLower(); nameStr.Value != "unchangedsince" {
		return 0, p.MakeErrorAtOffset(fmt.Sprintf("unknown store modifier '%v'", nameStr.Value), nameStr.Offset)
	}

	if err := p.Consume(rfcparser.TokenTypeSP, "expected space after UNCHANGEDSINCE"); err != nil {
		return 0, err
	}

	modSeq, err := ParseModSeqValzer(p)
	if err != nil {
		return 0, err
	}

	if err := p.Consume(rfcparser.TokenTypeRParen, "expected ) for store modifiers end"); err != nil {
		return 0, err
	}

	return modSeq, nil
}

func parseStoreFlags(p *rfcparser.Parser) ([]string, error) {
	//                  (flag-list / (flag *(SP flag)))
	fl, ok, err := TryParseFlagList(p)
	if err != nil {
		return nil, err
	} else if ok {
		return fl, nil
	}

	var flags []string

	// first flag.
	{
		f, err := ParseFlag(p)
		if err != nil {
			return nil, err
		}

		flags = append(flags, f)
	}

	// remaining.
	for {
		if ok, err := p.Matches(rfcparser.TokenTypeSP); err != nil {
			return nil, err
		} else if !ok {
			break
		}

		f, err := ParseFlag(p)
		if err != nil {
			return nil, err
		}

		flags = append(flags, f)
	}

	return flags, nil
}
