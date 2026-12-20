package command

import (
	"bytes"
	"testing"

	"github.com/ProtonMail/gluon/imap"
	"github.com/ProtonMail/gluon/rfcparser"
	"github.com/stretchr/testify/require"
)

func modSeqPtr(v imap.ModSeq) *imap.ModSeq {
	return &v
}

func testParseModSeq(t *testing.T, input string, f func(p *rfcparser.Parser) (imap.ModSeq, error)) (imap.ModSeq, error) {
	t.Helper()

	p := rfcparser.NewParser(rfcparser.NewScanner(bytes.NewReader(toIMAPLine(input))))
	require.NoError(t, p.Advance())

	return f(p)
}

func TestParseModSeqValue(t *testing.T) {
	for input, expected := range map[string]imap.ModSeq{
		"1":                   1,
		"917162500":           917162500,
		"9223372036854775807": 9223372036854775807,
	} {
		v, err := testParseModSeq(t, input, ParseModSeqValue)
		require.NoError(t, err, input)
		require.Equal(t, expected, v, input)
	}

	for _, input := range []string{"0", "9223372036854775808", "99999999999999999999999", "-1", "abc", ""} {
		_, err := testParseModSeq(t, input, ParseModSeqValue)
		require.Error(t, err, input)
		require.True(t, rfcparser.IsError(err), input)
	}
}

func TestParseModSeqValzer(t *testing.T) {
	for input, expected := range map[string]imap.ModSeq{
		"0":                   0,
		"12":                  12,
		"9223372036854775807": 9223372036854775807,
	} {
		v, err := testParseModSeq(t, input, ParseModSeqValzer)
		require.NoError(t, err, input)
		require.Equal(t, expected, v, input)
	}

	for _, input := range []string{"9223372036854775808", "18446744073709551616", "x"} {
		_, err := testParseModSeq(t, input, ParseModSeqValzer)
		require.Error(t, err, input)
		require.True(t, rfcparser.IsError(err), input)
	}
}

func TestParser_EnableCommand(t *testing.T) {
	cmd, err := testParseCommand(`tag ENABLE CONDSTORE qresync`)
	require.NoError(t, err)
	require.Equal(t, Command{Tag: "tag", Payload: &Enable{Capabilities: []string{"CONDSTORE", "qresync"}}}, cmd)

	cmd, err = testParseCommand(`tag ENABLE UTF8=ACCEPT`)
	require.NoError(t, err)
	require.Equal(t, Command{Tag: "tag", Payload: &Enable{Capabilities: []string{"UTF8=ACCEPT"}}}, cmd)
}

func TestParser_EnableCommandInvalid(t *testing.T) {
	for _, input := range []string{`tag ENABLE`, `tag ENABLE `, `tag ENABLE  CONDSTORE`, `tag ENABLE (CONDSTORE)`} {
		_, err := testParseCommand(input)
		require.Error(t, err, input)
	}
}

func TestParser_SelectCondStore(t *testing.T) {
	cmd, err := testParseCommand(`tag SELECT INBOX (CONDSTORE)`)
	require.NoError(t, err)
	require.Equal(t, Command{Tag: "tag", Payload: &Select{Mailbox: "INBOX", CondStore: true}}, cmd)
}

func TestParser_ExamineCondStore(t *testing.T) {
	cmd, err := testParseCommand(`tag EXAMINE "Foo bar" (condstore)`)
	require.NoError(t, err)
	require.Equal(t, Command{Tag: "tag", Payload: &Examine{Mailbox: "Foo bar", CondStore: true}}, cmd)
}

func TestParser_SelectQResync(t *testing.T) {
	cmd, err := testParseCommand(`tag SELECT INBOX (QRESYNC (67890007 90060115205545359))`)
	require.NoError(t, err)
	require.Equal(t, Command{Tag: "tag", Payload: &Select{
		Mailbox: "INBOX",
		QResync: &QResyncParams{UIDValidity: 67890007, ModSeq: 90060115205545359},
	}}, cmd)
}

func TestParser_SelectQResyncKnownUIDs(t *testing.T) {
	cmd, err := testParseCommand(`tag SELECT INBOX (QRESYNC (67890007 90060115205545359 41,43:211,214:541))`)
	require.NoError(t, err)
	require.Equal(t, Command{Tag: "tag", Payload: &Select{
		Mailbox: "INBOX",
		QResync: &QResyncParams{
			UIDValidity: 67890007,
			ModSeq:      90060115205545359,
			KnownUIDs:   []SeqRange{{Begin: 41, End: 41}, {Begin: 43, End: 211}, {Begin: 214, End: 541}},
		},
	}}, cmd)
}

func TestParser_SelectQResyncSeqMatchData(t *testing.T) {
	cmd, err := testParseCommand(`tag SELECT INBOX (QRESYNC (67890007 90060115205545359 1:29997 (1,5,10:12 100,1000:1002)))`)
	require.NoError(t, err)
	require.Equal(t, Command{Tag: "tag", Payload: &Select{
		Mailbox: "INBOX",
		QResync: &QResyncParams{
			UIDValidity: 67890007,
			ModSeq:      90060115205545359,
			KnownUIDs:   []SeqRange{{Begin: 1, End: 29997}},
			SeqMatchData: &QResyncSeqMatchData{
				KnownSeqSet: []SeqRange{{Begin: 1, End: 1}, {Begin: 5, End: 5}, {Begin: 10, End: 12}},
				KnownUIDSet: []SeqRange{{Begin: 100, End: 100}, {Begin: 1000, End: 1002}},
			},
		},
	}}, cmd)
}

func TestParser_SelectQResyncSeqMatchDataWithoutKnownUIDs(t *testing.T) {
	cmd, err := testParseCommand(`tag SELECT INBOX (QRESYNC (1 2 (3:4 5:*)))`)
	require.NoError(t, err)
	require.Equal(t, Command{Tag: "tag", Payload: &Select{
		Mailbox: "INBOX",
		QResync: &QResyncParams{
			UIDValidity: 1,
			ModSeq:      2,
			SeqMatchData: &QResyncSeqMatchData{
				KnownSeqSet: []SeqRange{{Begin: 3, End: 4}},
				KnownUIDSet: []SeqRange{{Begin: 5, End: SeqNumValueAsterisk}},
			},
		},
	}}, cmd)
}

func TestParser_SelectCondStoreAndQResync(t *testing.T) {
	cmd, err := testParseCommand(`tag SELECT INBOX (CONDSTORE QRESYNC (1 2))`)
	require.NoError(t, err)
	require.Equal(t, Command{Tag: "tag", Payload: &Select{
		Mailbox:   "INBOX",
		CondStore: true,
		QResync:   &QResyncParams{UIDValidity: 1, ModSeq: 2},
	}}, cmd)
}

func TestParser_ExamineQResync(t *testing.T) {
	cmd, err := testParseCommand(`tag EXAMINE INBOX (QRESYNC (7 8 1:3))`)
	require.NoError(t, err)
	require.Equal(t, Command{Tag: "tag", Payload: &Examine{
		Mailbox: "INBOX",
		QResync: &QResyncParams{UIDValidity: 7, ModSeq: 8, KnownUIDs: []SeqRange{{Begin: 1, End: 3}}},
	}}, cmd)
}

func TestParser_SelectParamsInvalid(t *testing.T) {
	for _, input := range []string{
		`tag SELECT INBOX ()`,
		`tag SELECT INBOX (FOO)`,
		`tag SELECT INBOX (CONDSTORE CONDSTORE)`,
		`tag SELECT INBOX (QRESYNC (1 2) QRESYNC (1 2))`,
		`tag SELECT INBOX (CONDSTORE`,
		`tag SELECT INBOX (CONDSTORE )`,
		`tag SELECT INBOX CONDSTORE`,
		`tag SELECT INBOX (QRESYNC)`,
		`tag SELECT INBOX (QRESYNC 1 2)`,
		`tag SELECT INBOX (QRESYNC (1))`,
		`tag SELECT INBOX (QRESYNC (0 2))`,
		`tag SELECT INBOX (QRESYNC (1 0))`,
		`tag SELECT INBOX (QRESYNC (4294967296 2))`,
		`tag SELECT INBOX (QRESYNC (1 9223372036854775808))`,
		`tag SELECT INBOX (QRESYNC (1 2 3 4))`,
		`tag SELECT INBOX (QRESYNC (1 2 (3)))`,
		`tag SELECT INBOX (QRESYNC (1 2 (3 4) 5))`,
		`tag SELECT INBOX (QRESYNC (1 2)`,
		`tag EXAMINE INBOX (FOO)`,
	} {
		_, err := testParseCommand(input)
		require.Error(t, err, input)
	}
}

func TestParser_FetchModSeqAttribute(t *testing.T) {
	cmd, err := testParseCommand(`tag FETCH 1:* (FLAGS MODSEQ)`)
	require.NoError(t, err)
	require.Equal(t, Command{Tag: "tag", Payload: &Fetch{
		SeqSet:     []SeqRange{{Begin: 1, End: SeqNumValueAsterisk}},
		Attributes: []FetchAttribute{&FetchAttributeFlags{}, &FetchAttributeModSeq{}},
	}}, cmd)

	cmd, err = testParseCommand(`tag FETCH 1 modseq`)
	require.NoError(t, err)
	require.Equal(t, Command{Tag: "tag", Payload: &Fetch{
		SeqSet:     []SeqRange{{Begin: 1, End: 1}},
		Attributes: []FetchAttribute{&FetchAttributeModSeq{}},
	}}, cmd)
}

func TestParser_FetchChangedSince(t *testing.T) {
	cmd, err := testParseCommand(`tag FETCH 1:* (FLAGS) (CHANGEDSINCE 12345)`)
	require.NoError(t, err)
	require.Equal(t, Command{Tag: "tag", Payload: &Fetch{
		SeqSet:       []SeqRange{{Begin: 1, End: SeqNumValueAsterisk}},
		Attributes:   []FetchAttribute{&FetchAttributeFlags{}},
		ChangedSince: modSeqPtr(12345),
	}}, cmd)
}

func TestParser_FetchChangedSinceSingleAttribute(t *testing.T) {
	cmd, err := testParseCommand(`tag FETCH 1:* FLAGS (CHANGEDSINCE 12345)`)
	require.NoError(t, err)
	require.Equal(t, Command{Tag: "tag", Payload: &Fetch{
		SeqSet:       []SeqRange{{Begin: 1, End: SeqNumValueAsterisk}},
		Attributes:   []FetchAttribute{&FetchAttributeFlags{}},
		ChangedSince: modSeqPtr(12345),
	}}, cmd)
}

func TestParser_FetchChangedSinceMacro(t *testing.T) {
	cmd, err := testParseCommand(`tag FETCH 1:* FAST (CHANGEDSINCE 7)`)
	require.NoError(t, err)
	require.Equal(t, Command{Tag: "tag", Payload: &Fetch{
		SeqSet:       []SeqRange{{Begin: 1, End: SeqNumValueAsterisk}},
		Attributes:   []FetchAttribute{&FetchAttributeFast{}},
		ChangedSince: modSeqPtr(7),
	}}, cmd)
}

func TestParser_FetchChangedSinceZero(t *testing.T) {
	cmd, err := testParseCommand(`tag FETCH 1 (UID) (CHANGEDSINCE 0)`)
	require.NoError(t, err)
	require.Equal(t, Command{Tag: "tag", Payload: &Fetch{
		SeqSet:       []SeqRange{{Begin: 1, End: 1}},
		Attributes:   []FetchAttribute{&FetchAttributeUID{}},
		ChangedSince: modSeqPtr(0),
	}}, cmd)
}

func TestParser_UIDFetchVanishedFirst(t *testing.T) {
	cmd, err := testParseCommand(`tag UID FETCH 1:* UID (VANISHED CHANGEDSINCE 5)`)
	require.NoError(t, err)
	require.Equal(t, Command{Tag: "tag", Payload: &UID{Command: &Fetch{
		SeqSet:       []SeqRange{{Begin: 1, End: SeqNumValueAsterisk}},
		Attributes:   []FetchAttribute{&FetchAttributeUID{}},
		ChangedSince: modSeqPtr(5),
		Vanished:     true,
	}}}, cmd)
}

func TestParser_UIDFetchChangedSinceThenVanished(t *testing.T) {
	cmd, err := testParseCommand(`tag UID FETCH 1:* (FLAGS MODSEQ) (changedsince 5 vanished)`)
	require.NoError(t, err)
	require.Equal(t, Command{Tag: "tag", Payload: &UID{Command: &Fetch{
		SeqSet:       []SeqRange{{Begin: 1, End: SeqNumValueAsterisk}},
		Attributes:   []FetchAttribute{&FetchAttributeFlags{}, &FetchAttributeModSeq{}},
		ChangedSince: modSeqPtr(5),
		Vanished:     true,
	}}}, cmd)
}

func TestParser_FetchVanishedWithoutChangedSinceIsParsed(t *testing.T) {
	cmd, err := testParseCommand(`tag UID FETCH 1:* (UID) (VANISHED)`)
	require.NoError(t, err)
	require.Equal(t, Command{Tag: "tag", Payload: &UID{Command: &Fetch{
		SeqSet:     []SeqRange{{Begin: 1, End: SeqNumValueAsterisk}},
		Attributes: []FetchAttribute{&FetchAttributeUID{}},
		Vanished:   true,
	}}}, cmd)
}

func TestParser_FetchBodyPeekThenChangedSince(t *testing.T) {
	cmd, err := testParseCommand(`tag FETCH 1 BODY.PEEK[HEADER.FIELDS (From To)] (CHANGEDSINCE 3)`)
	require.NoError(t, err)
	require.Equal(t, Command{Tag: "tag", Payload: &Fetch{
		SeqSet: []SeqRange{{Begin: 1, End: 1}},
		Attributes: []FetchAttribute{&FetchAttributeBodySection{
			Peek:    true,
			Section: &BodySectionHeaderFields{Fields: []string{"From", "To"}},
		}},
		ChangedSince: modSeqPtr(3),
	}}, cmd)
}

func TestParser_FetchModifiersInvalid(t *testing.T) {
	for _, input := range []string{
		`tag FETCH 1 (UID) (CHANGEDSINCE)`,
		`tag FETCH 1 (UID) (CHANGEDSINCE x)`,
		`tag FETCH 1 (UID) (CHANGEDSINCE 9223372036854775808)`,
		`tag FETCH 1 (UID) (CHANGEDSINCE 1 CHANGEDSINCE 2)`,
		`tag FETCH 1 (UID) (VANISHED VANISHED)`,
		`tag FETCH 1 (UID) (FOO)`,
		`tag FETCH 1 (UID) ()`,
		`tag FETCH 1 (UID) CHANGEDSINCE 1`,
		`tag FETCH 1 (UID) (CHANGEDSINCE 1`,
		`tag FETCH 1 (UID) `,
		`tag FETCH 1 UID FLAGS`,
	} {
		_, err := testParseCommand(input)
		require.Error(t, err, input)
	}
}

func TestParser_StoreUnchangedSince(t *testing.T) {
	cmd, err := testParseCommand(`tag STORE 1:3 (UNCHANGEDSINCE 12) +FLAGS.SILENT (\Seen)`)
	require.NoError(t, err)
	require.Equal(t, Command{Tag: "tag", Payload: &Store{
		SeqSet:         []SeqRange{{Begin: 1, End: 3}},
		Action:         StoreActionAddFlags,
		Flags:          []string{`\Seen`},
		Silent:         true,
		UnchangedSince: modSeqPtr(12),
	}}, cmd)
}

func TestParser_StoreUnchangedSinceZero(t *testing.T) {
	cmd, err := testParseCommand(`tag UID STORE 7 (unchangedsince 0) FLAGS Foo`)
	require.NoError(t, err)
	require.Equal(t, Command{Tag: "tag", Payload: &UID{Command: &Store{
		SeqSet:         []SeqRange{{Begin: 7, End: 7}},
		Action:         StoreActionSetFlags,
		Flags:          []string{"Foo"},
		UnchangedSince: modSeqPtr(0),
	}}}, cmd)
}

func TestParser_StoreUnchangedSinceInvalid(t *testing.T) {
	for _, input := range []string{
		`tag STORE 1 (UNCHANGEDSINCE) +FLAGS Foo`,
		`tag STORE 1 (UNCHANGEDSINCE x) +FLAGS Foo`,
		`tag STORE 1 (UNCHANGEDSINCE 9223372036854775808) +FLAGS Foo`,
		`tag STORE 1 (FOO 1) +FLAGS Foo`,
		`tag STORE 1 (UNCHANGEDSINCE 1 UNCHANGEDSINCE 2) +FLAGS Foo`,
		`tag STORE 1 (UNCHANGEDSINCE 1)+FLAGS Foo`,
		`tag STORE 1 (UNCHANGEDSINCE 1`,
		`tag STORE 1 ()  +FLAGS Foo`,
	} {
		_, err := testParseCommand(input)
		require.Error(t, err, input)
	}
}

func TestParser_StatusHighestModSeq(t *testing.T) {
	cmd, err := testParseCommand(`tag STATUS Foo (UIDNEXT HIGHESTMODSEQ)`)
	require.NoError(t, err)
	require.Equal(t, Command{Tag: "tag", Payload: &Status{
		Mailbox:    "Foo",
		Attributes: []StatusAttribute{StatusAttributeUIDNext, StatusAttributeHighestModSeq},
	}}, cmd)

	require.Equal(t, "HIGHESTMODSEQ", StatusAttributeHighestModSeq.String())
}

func TestParser_SearchModSeq(t *testing.T) {
	cmd, err := testParseCommand(`tag SEARCH MODSEQ 12`)
	require.NoError(t, err)
	require.Equal(t, Command{Tag: "tag", Payload: &Search{
		Keys: []SearchKey{&SearchKeyModSeq{Value: 12}},
	}}, cmd)
}

func TestParser_SearchModSeqZero(t *testing.T) {
	cmd, err := testParseCommand(`tag SEARCH modseq 0`)
	require.NoError(t, err)
	require.Equal(t, Command{Tag: "tag", Payload: &Search{
		Keys: []SearchKey{&SearchKeyModSeq{Value: 0}},
	}}, cmd)
}

func TestParser_SearchModSeqEntry(t *testing.T) {
	cmd, err := testParseCommand(`tag SEARCH MODSEQ "/flags/\\draft" ALL 620162338`)
	require.NoError(t, err)
	require.Equal(t, Command{Tag: "tag", Payload: &Search{
		Keys: []SearchKey{&SearchKeyModSeq{EntryName: `/flags/\draft`, EntryType: "all", Value: 620162338}},
	}}, cmd)

	for _, entryType := range []string{"priv", "shared", "all"} {
		cmd, err = testParseCommand(`tag SEARCH MODSEQ "/flags/\\seen" ` + entryType + ` 5`)
		require.NoError(t, err)
		require.Equal(t, Command{Tag: "tag", Payload: &Search{
			Keys: []SearchKey{&SearchKeyModSeq{EntryName: `/flags/\seen`, EntryType: entryType, Value: 5}},
		}}, cmd)
	}
}

func TestParser_SearchModSeqCombined(t *testing.T) {
	cmd, err := testParseCommand(`tag SEARCH (MODSEQ 5 SEEN) NOT MODSEQ 7 OR MODSEQ 8 UNSEEN`)
	require.NoError(t, err)
	require.Equal(t, Command{Tag: "tag", Payload: &Search{
		Keys: []SearchKey{
			&SearchKeyList{Keys: []SearchKey{&SearchKeyModSeq{Value: 5}, &SearchKeySeen{}}},
			&SearchKeyNot{Key: &SearchKeyModSeq{Value: 7}},
			&SearchKeyOr{Key1: &SearchKeyModSeq{Value: 8}, Key2: &SearchKeyUnseen{}},
		},
	}}, cmd)
}

func TestParser_UIDSearchUIDThenModSeq(t *testing.T) {
	cmd, err := testParseCommand(`tag UID SEARCH UID 1:5,7 MODSEQ 12`)
	require.NoError(t, err)
	require.Equal(t, Command{Tag: "tag", Payload: &UID{Command: &Search{
		Keys: []SearchKey{
			&SearchKeyUID{SeqSet: []SeqRange{{Begin: 1, End: 5}, {Begin: 7, End: 7}}},
			&SearchKeyModSeq{Value: 12},
		},
	}}}, cmd)
}

func TestParser_SearchModSeqInvalid(t *testing.T) {
	for _, input := range []string{
		`tag SEARCH MODSEQ`,
		`tag SEARCH MODSEQ x`,
		`tag SEARCH MODSEQ -1`,
		`tag SEARCH MODSEQ 9223372036854775808`,
		`tag SEARCH MODSEQ "/flags/\\seen" 5`,
		`tag SEARCH MODSEQ "/flags/\\seen" foo 5`,
		`tag SEARCH MODSEQ "/flags/\\seen" all`,
	} {
		_, err := testParseCommand(input)
		require.Error(t, err, input)
	}
}

func TestSearchKeyModSeq_String(t *testing.T) {
	require.Equal(t, "MODSEQ 12", SearchKeyModSeq{Value: 12}.String())
	require.Equal(t, `MODSEQ "/flags/\\draft" all 12`, SearchKeyModSeq{EntryName: `/flags/\draft`, EntryType: "all", Value: 12}.SanitizedString())
}

func TestCondStoreCommandStrings(t *testing.T) {
	require.Equal(t, "SELECT 'INBOX' (CONDSTORE QRESYNC (1 2 [1:3]))", Select{
		Mailbox:   "INBOX",
		CondStore: true,
		QResync:   &QResyncParams{UIDValidity: 1, ModSeq: 2, KnownUIDs: []SeqRange{{Begin: 1, End: 3}}},
	}.String())
	require.Equal(t, "EXAMINE 'INBOX'", Examine{Mailbox: "INBOX"}.String())
	require.Equal(t, "ENABLE [CONDSTORE]", Enable{Capabilities: []string{"CONDSTORE"}}.String())
	require.Equal(t, "ENABLE [CONDSTORE]", Enable{Capabilities: []string{"CONDSTORE"}}.SanitizedString())
	require.Contains(t, Fetch{ChangedSince: modSeqPtr(5), Vanished: true}.String(), "(VANISHED CHANGEDSINCE 5)")
	require.Contains(t, Store{UnchangedSince: modSeqPtr(5)}.String(), "(UNCHANGEDSINCE 5)")
}
