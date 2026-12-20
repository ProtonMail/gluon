package command

import (
	"fmt"
	"strings"

	"github.com/ProtonMail/gluon/imap"
	"github.com/ProtonMail/gluon/rfcparser"
)

type FetchAttribute interface {
	String() string
}

type Fetch struct {
	SeqSet     []SeqRange
	Attributes []FetchAttribute

	// ChangedSince is the value of the CHANGEDSINCE fetch modifier, nil if the modifier was not given.
	ChangedSince *imap.ModSeq

	// Vanished is true if the VANISHED fetch modifier was given.
	Vanished bool
}

func (f Fetch) String() string {
	result := fmt.Sprintf("FETCH %v %v", f.SeqSet, f.Attributes)

	if f.ChangedSince != nil || f.Vanished {
		var modifiers []string

		if f.Vanished {
			modifiers = append(modifiers, "VANISHED")
		}

		if f.ChangedSince != nil {
			modifiers = append(modifiers, fmt.Sprintf("CHANGEDSINCE %v", *f.ChangedSince))
		}

		result += fmt.Sprintf(" (%v)", strings.Join(modifiers, " "))
	}

	return result
}

func (f Fetch) SanitizedString() string {
	return f.String()
}

type FetchCommandParser struct{}

func (FetchCommandParser) FromParser(p *rfcparser.Parser) (Payload, error) {
	//fetch           = "FETCH" SP sequence-set SP ("ALL" / "FULL" / "FAST" /
	//                  fetch-att / "(" fetch-att *(SP fetch-att) ")")
	//                  [SP "(" fetch-modifier *(SP fetch-modifier) ")"]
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

	var attributes []FetchAttribute

	if p.Check(rfcparser.TokenTypeLParen) {
		// Multiple list of attributes.
		attr, err := parseFetchAttributes(p)
		if err != nil {
			return nil, err
		}

		attributes = attr
	} else {
		// One single attribute.
		attribute, err := parseFetchAttributeName(p)
		if err != nil {
			return nil, err
		}

		switch attribute.Value {
		case "all":
			attributes = []FetchAttribute{&FetchAttributeAll{}}
		case "full":
			attributes = []FetchAttribute{&FetchAttributeFull{}}
		case "fast":
			attributes = []FetchAttribute{&FetchAttributeFast{}}
		default:
			attr, err := handleFetchAttribute(attribute, p)
			if err != nil {
				return nil, err
			}

			attributes = []FetchAttribute{attr}
		}
	}

	result := &Fetch{SeqSet: seqSet, Attributes: attributes}

	if ok, err := p.Matches(rfcparser.TokenTypeSP); err != nil {
		return nil, err
	} else if ok {
		if err := parseFetchModifiers(p, result); err != nil {
			return nil, err
		}
	}

	return result, nil
}

func parseFetchModifiers(p *rfcparser.Parser, fetch *Fetch) error {
	// fetch-modifiers = "(" fetch-modifier *(SP fetch-modifier) ")"
	// fetch-modifier  = chgsince-fetch-mod / "VANISHED"
	// chgsince-fetch-mod = "CHANGEDSINCE" SP mod-sequence-value
	if err := p.Consume(rfcparser.TokenTypeLParen, "expected ( for fetch modifiers start"); err != nil {
		return err
	}

	for {
		name, err := parseFetchAttributeName(p)
		if err != nil {
			return err
		}

		switch name.Value {
		case "changedsince":
			if fetch.ChangedSince != nil {
				return p.MakeErrorAtOffset("duplicate fetch modifier 'CHANGEDSINCE'", name.Offset)
			}

			if err := p.Consume(rfcparser.TokenTypeSP, "expected space after CHANGEDSINCE"); err != nil {
				return err
			}

			// Some clients send CHANGEDSINCE 0 even though the RFC requires a non zero value, so be lenient.
			modSeq, err := ParseModSeqValzer(p)
			if err != nil {
				return err
			}

			fetch.ChangedSince = &modSeq

		case "vanished":
			if fetch.Vanished {
				return p.MakeErrorAtOffset("duplicate fetch modifier 'VANISHED'", name.Offset)
			}

			fetch.Vanished = true

		default:
			return p.MakeErrorAtOffset(fmt.Sprintf("unknown fetch modifier '%v'", name.Value), name.Offset)
		}

		if ok, err := p.Matches(rfcparser.TokenTypeSP); err != nil {
			return err
		} else if !ok {
			break
		}
	}

	return p.Consume(rfcparser.TokenTypeRParen, "expected ) for fetch modifiers end")
}

func parseFetchAttributeName(p *rfcparser.Parser) (rfcparser.String, error) {
	att, err := p.CollectBytesWhileMatches(rfcparser.TokenTypeChar)
	if err != nil {
		return rfcparser.String{}, err
	}

	return att.IntoString().ToLower(), nil
}

func parseFetchAttributes(p *rfcparser.Parser) ([]FetchAttribute, error) {
	var attributes []FetchAttribute

	if err := p.Consume(rfcparser.TokenTypeLParen, "expected ( for fetch attribute list start"); err != nil {
		return nil, err
	}

	// First attribute.
	{
		attribute, err := parseFetchAttribute(p)
		if err != nil {
			return nil, err
		}

		attributes = append(attributes, attribute)
	}

	// Remaining.
	for {
		if ok, err := p.Matches(rfcparser.TokenTypeSP); err != nil {
			return nil, err
		} else if !ok {
			break
		}

		attribute, err := parseFetchAttribute(p)
		if err != nil {
			return nil, err
		}

		attributes = append(attributes, attribute)
	}

	if err := p.Consume(rfcparser.TokenTypeRParen, "expected ) for fetch attribute list end"); err != nil {
		return nil, err
	}

	return attributes, nil
}

func parseFetchAttribute(p *rfcparser.Parser) (FetchAttribute, error) {
	attribute, err := parseFetchAttributeName(p)
	if err != nil {
		return nil, err
	}

	attr, err := handleFetchAttribute(attribute, p)
	if err != nil {
		return nil, err
	}

	return attr, nil
}

func handleFetchAttribute(name rfcparser.String, p *rfcparser.Parser) (FetchAttribute, error) {
	/*
	 fetch-att       = "ENVELOPE" / "FLAGS" / "INTERNALDATE" /
	                    "RFC822" [".HEADER" / ".SIZE" / ".TEXT"] /
	                    "BODY" ["STRUCTURE"] / "UID" /
	                    "BODY" section ["<" number "." nz-number ">"] /
	                    "MODSEQ" /
	                    "BODY.PEEK" section ["<" number "." nz-number ">"]
	*/
	switch name.Value {
	case "envelope":
		return &FetchAttributeEnvelope{}, nil
	case "flags":
		return &FetchAttributeFlags{}, nil
	case "internaldate":
		return &FetchAttributeInternalDate{}, nil
	case "bodystructure":
		return &FetchAttributeBodyStructure{}, nil
	case "uid":
		return &FetchAttributeUID{}, nil
	case "modseq":
		return &FetchAttributeModSeq{}, nil
	case "rfc":
		return handleRFC822FetchAttribute(p)
	case "body":
		return handleBodyFetchAttribute(p)
	default:
		return nil, p.MakeErrorAtOffset(fmt.Sprintf("unknown fetch attribute '%v'", name.Value), name.Offset)
	}
}

func handleRFC822FetchAttribute(p *rfcparser.Parser) (FetchAttribute, error) {
	if err := p.ConsumeBytesFold('8', '2', '2'); err != nil {
		return nil, err
	}

	if ok, err := p.Matches(rfcparser.TokenTypePeriod); err != nil {
		return nil, err
	} else if !ok {
		return &FetchAttributeRFC822{}, nil
	}

	attribute, err := parseFetchAttributeName(p)
	if err != nil {
		return nil, err
	}

	switch attribute.Value {
	case "header":
		return &FetchAttributeRFC822Header{}, nil
	case "size":
		return &FetchAttributeRFC822Size{}, nil
	case "text":
		return &FetchAttributeRFC822Text{}, nil
	default:
		return nil, p.MakeErrorAtOffset(fmt.Sprintf("unknown fetch attribute 'RFC822.%v", attribute.Value), attribute.Offset)
	}
}

func handleBodyFetchAttribute(p *rfcparser.Parser) (FetchAttribute, error) {
	// Check if we are dealing with BODY only
	if !p.Check(rfcparser.TokenTypeLBracket) && !p.Check(rfcparser.TokenTypePeriod) {
		return &FetchAttributeBody{}, nil
	}

	var readOnly = false

	if ok, err := p.Matches(rfcparser.TokenTypePeriod); err != nil {
		return nil, err
	} else if ok {
		if err := p.ConsumeBytesFold('P', 'E', 'E', 'K'); err != nil {
			return nil, err
		}

		readOnly = true
	}

	if err := p.Consume(rfcparser.TokenTypeLBracket, "expected [ for body section start"); err != nil {
		return nil, err
	}

	var section BodySection

	if !p.Check(rfcparser.TokenTypeRBracket) {
		s, err := parseSectionSpec(p)
		if err != nil {
			return nil, err
		}

		section = s
	}

	if err := p.Consume(rfcparser.TokenTypeRBracket, "expected ] for body section end"); err != nil {
		return nil, err
	}

	var partial *BodySectionPartial

	if ok, err := p.Matches(rfcparser.TokenTypeLess); err != nil {
		return nil, err
	} else if ok {
		offset, err := p.ParseNumber()
		if err != nil {
			return nil, err
		}

		if err := p.Consume(rfcparser.TokenTypePeriod, "expected '.' after partial start"); err != nil {
			return nil, err
		}

		count, err := ParseNZNumber(p)
		if err != nil {
			return nil, err
		}

		if err := p.Consume(rfcparser.TokenTypeGreater, "expected > for end of partial specification"); err != nil {
			return nil, err
		}

		partial = &BodySectionPartial{
			Offset: int64(offset),
			Count:  int64(count),
		}
	}

	return &FetchAttributeBodySection{Peek: readOnly, Section: section, Partial: partial}, nil
}

func parseSectionSpec(p *rfcparser.Parser) (BodySection, error) {
	// section-spec    = section-msgtext / (section-part ["." section-text])
	if p.Check(rfcparser.TokenTypeDigit) {
		part, err := parseSectionPart(p)
		if err != nil {
			return nil, err
		}

		var textSection BodySection

		if p.Check(rfcparser.TokenTypeChar) {
			// Note: trailing . is consumed by parserSectionPart().
			text, err := parseSectionText(p)
			if err != nil {
				return nil, err
			}

			textSection = text
		}

		return &BodySectionPart{Part: part, Section: textSection}, nil
	}

	return parseSectionMsgText(p)
}

func parseSectionPart(p *rfcparser.Parser) ([]int, error) {
	// section-part    = nz-number *("." nz-number)
	//                     ; body part nesting
	var result []int

	{
		num, err := ParseNZNumber(p)
		if err != nil {
			return nil, err
		}

		result = append(result, num)
	}

	for {
		if ok, err := p.Matches(rfcparser.TokenTypePeriod); err != nil {
			return nil, err
		} else if !ok {
			break
		}

		// If there is section-text after the section-part we can continue with number processing.
		if !p.Check(rfcparser.TokenTypeDigit) {
			break
		}

		num, err := ParseNZNumber(p)
		if err != nil {
			return nil, err
		}

		result = append(result, num)
	}

	return result, nil
}

func parseSectionText(p *rfcparser.Parser) (BodySection, error) {
	// section-text    = section-msgtext / "MIME"
	//                    ; text other than actual body part (headers, etc.)
	text, err := p.CollectBytesWhileMatches(rfcparser.TokenTypeChar)
	if err != nil {
		return nil, err
	}

	textStr := text.IntoString().ToLower()

	if textStr.Value == "mime" {
		return &BodySectionMIME{}, nil
	}

	return handleSectionMessageText(textStr, p)
}

func parseSectionMsgText(p *rfcparser.Parser) (BodySection, error) {
	text, err := p.CollectBytesWhileMatches(rfcparser.TokenTypeChar)
	if err != nil {
		return nil, err
	}

	textStr := text.IntoString().ToLower()

	return handleSectionMessageText(textStr, p)
}

func handleSectionMessageText(text rfcparser.String, p *rfcparser.Parser) (BodySection, error) {
	// section-msgtext = "HEADER" / "HEADER.FIELDS" [".NOT"] SP header-list /
	//                   "TEXT"
	//                    ; top-level or MESSAGE/RFC822 part
	switch text.Value {
	case "header":
		if ok, err := p.Matches(rfcparser.TokenTypePeriod); err != nil {
			return nil, err
		} else if !ok {
			return &BodySectionHeader{}, nil
		}

		return parseHeaderFieldsSectionMessageText(p)

	case "text":
		return &BodySectionText{}, nil
	default:
		return nil, p.MakeErrorAtOffset(fmt.Sprintf("unknown section msg text value '%v'", text.Value), text.Offset)
	}
}

func parseHeaderFieldsSectionMessageText(p *rfcparser.Parser) (BodySection, error) {
	// Read fields bit
	{
		text, err := collectBodySectionText(p)
		if err != nil {
			return nil, err
		}

		if text != "fields" {
			return nil, p.MakeError("expected 'FIELDS' after 'HEADER.'")
		}
	}

	var negate bool

	if ok, err := p.Matches(rfcparser.TokenTypePeriod); err != nil {
		return nil, err
	} else if ok {
		text, err := collectBodySectionText(p)
		if err != nil {
			return nil, err
		}

		if text != "not" {
			return nil, p.MakeError("expected 'NOT'")
		}

		negate = true
	}

	if err := p.Consume(rfcparser.TokenTypeSP, "expected space"); err != nil {
		return nil, err
	}

	headerList, err := parseHeaderList(p)
	if err != nil {
		return nil, err
	}

	return &BodySectionHeaderFields{
		Negate: negate,
		Fields: headerList,
	}, nil
}

func collectBodySectionText(p *rfcparser.Parser) (string, error) {
	text, err := p.CollectBytesWhileMatches(rfcparser.TokenTypeChar)
	if err != nil {
		return "", err
	}

	return strings.ToLower(string(text.Value)), nil
}

func parseHeaderList(p *rfcparser.Parser) ([]string, error) {
	var result []string

	if err := p.Consume(rfcparser.TokenTypeLParen, "expected ( for header list start"); err != nil {
		return nil, err
	}

	{
		header, err := p.ParseAString()
		if err != nil {
			return nil, err
		}

		result = append(result, header.Value)
	}

	for {
		if ok, err := p.Matches(rfcparser.TokenTypeSP); err != nil {
			return nil, err
		} else if !ok {
			break
		}

		header, err := p.ParseAString()
		if err != nil {
			return nil, err
		}

		result = append(result, header.Value)
	}

	if err := p.Consume(rfcparser.TokenTypeRParen, "expected ) for header list end"); err != nil {
		return nil, err
	}

	return result, nil
}
