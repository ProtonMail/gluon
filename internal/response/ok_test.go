package response

import (
	"testing"

	"github.com/ProtonMail/gluon/imap"
	"github.com/stretchr/testify/assert"
)

func TestOkUntagged(t *testing.T) {
	assert.Equal(t, `* OK`, Ok().String())
}

func TestOkTagged(t *testing.T) {
	assert.Equal(t, `tag OK`, Ok("tag").String())
}

func TestOkUnseen(t *testing.T) {
	assert.Equal(t, `* OK [UNSEEN 17]`, Ok().WithItems(ItemUnseen(17)).String())
}

func TestOkPermanentFlags(t *testing.T) {
	assert.Equal(t, `* OK [PERMANENTFLAGS (\Deleted)]`, Ok().WithItems(ItemPermanentFlags(imap.NewFlagSet(`\Deleted`))).String())
}

func TestOkUIDNext(t *testing.T) {
	assert.Equal(t, `* OK [UIDNEXT 4392]`, Ok().WithItems(ItemUIDNext(4392)).String())
}

func TestOkUIDValidity(t *testing.T) {
	assert.Equal(t, `* OK [UIDVALIDITY 3857529045]`, Ok().WithItems(ItemUIDValidity(3857529045)).String())
}

func TestOkReadOnly(t *testing.T) {
	assert.Equal(t, `* OK [READ-ONLY]`, Ok().WithItems(ItemReadOnly()).String())
}

func TestOkHighestModSeq(t *testing.T) {
	assert.Equal(t, `* OK [HIGHESTMODSEQ 715194045007]`, Ok().WithItems(ItemHighestModSeq(715194045007)).String())
}

func TestOkHighestModSeqWithMessage(t *testing.T) {
	assert.Equal(
		t,
		`* OK [HIGHESTMODSEQ 12] Highest`,
		Ok().WithItems(ItemHighestModSeq(12)).WithMessage("Highest").String(),
	)
}

func TestOkClosed(t *testing.T) {
	assert.Equal(t, `* OK [CLOSED] Previous mailbox is now closed`, Ok().WithItems(ItemClosed()).WithMessage("Previous mailbox is now closed").String())
}

func TestOkModified(t *testing.T) {
	assert.Equal(
		t,
		`tag OK [MODIFIED 7,9:11] Conditional STORE failed`,
		Ok("tag").WithItems(ItemModified([]imap.UID{7, 9, 10, 11})).WithMessage("Conditional STORE failed").String(),
	)
}
