package command

import (
	"fmt"

	"github.com/ProtonMail/gluon/imap"
	"github.com/ProtonMail/gluon/rfcparser"
)

const (
	maxModSeq   = uint64(1<<63 - 1)
	maxUIDValue = uint64(1<<32 - 1)
)

// parseUint64Limited parses a sequence of digits into an unsigned number that must not exceed the given limit.
func parseUint64Limited(p *rfcparser.Parser, limit uint64, what string) (uint64, error) {
	if err := p.Consume(rfcparser.TokenTypeDigit, fmt.Sprintf("expected valid digit for %v", what)); err != nil {
		return 0, err
	}

	number := uint64(rfcparser.ByteToInt(p.PreviousToken().Value))

	for p.Check(rfcparser.TokenTypeDigit) {
		digit := uint64(rfcparser.ByteToInt(p.CurrentToken().Value))

		if number > (limit-digit)/10 {
			return 0, p.MakeErrorAtOffset(fmt.Sprintf("%v out of range", what), p.CurrentToken().Offset)
		}

		if err := p.Advance(); err != nil {
			return 0, err
		}

		number = number*10 + digit
	}

	return number, nil
}

// ParseModSeqValzer parses a mod-sequence-valzer (0 to 2^63-1) as defined in RFC 7162.
func ParseModSeqValzer(p *rfcparser.Parser) (imap.ModSeq, error) {
	// mod-sequence-valzer = "0" / mod-sequence-value
	num, err := parseUint64Limited(p, maxModSeq, "mod-sequence")
	if err != nil {
		return 0, err
	}

	return imap.ModSeq(num), nil
}

// ParseModSeqValue parses a mod-sequence-value (1 to 2^63-1) as defined in RFC 7162.
func ParseModSeqValue(p *rfcparser.Parser) (imap.ModSeq, error) {
	// mod-sequence-value = 1*DIGIT
	//                      ; Positive unsigned 63-bit integer
	//                      ; (mod-sequence)
	//                      ; (1 <= n <= 9,223,372,036,854,775,807)
	num, err := ParseModSeqValzer(p)
	if err != nil {
		return 0, err
	}

	if num == 0 {
		return 0, p.MakeError("expected non zero mod-sequence")
	}

	return num, nil
}

// parseUIDValue parses an nz-number that fits into a 32 bit UID.
func parseUIDValue(p *rfcparser.Parser) (imap.UID, error) {
	num, err := parseUint64Limited(p, maxUIDValue, "uid")
	if err != nil {
		return 0, err
	}

	if num == 0 {
		return 0, p.MakeError("expected non zero number")
	}

	return imap.UID(num), nil
}
