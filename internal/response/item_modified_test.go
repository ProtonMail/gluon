package response

import (
	"testing"

	"github.com/ProtonMail/gluon/imap"
	"github.com/stretchr/testify/assert"
)

func TestItemModified(t *testing.T) {
	assert.Equal(t, `MODIFIED 7,9:11`, ItemModified([]imap.UID{7, 9, 10, 11}).String())
	assert.Equal(t, `MODIFIED 4`, ItemModified([]imap.SeqID{4}).String())
}

func TestItemModifiedSortsAndDeduplicates(t *testing.T) {
	ids := []imap.UID{11, 7, 9, 10, 7}

	assert.Equal(t, `MODIFIED 7,9:11`, ItemModified(ids).String())
	assert.Equal(t, []imap.UID{11, 7, 9, 10, 7}, ids, "input must not be modified")
}

func TestItemModifiedMaxValue(t *testing.T) {
	assert.Equal(t, `MODIFIED 4294967294:4294967295`, ItemModified([]imap.UID{4294967295, 4294967294}).String())
}

func TestItemModSeq(t *testing.T) {
	assert.Equal(t, `MODSEQ (12121231000)`, ItemModSeq(12121231000).String())
}

func TestItemHighestModSeq(t *testing.T) {
	assert.Equal(t, `HIGHESTMODSEQ 715194045007`, ItemHighestModSeq(715194045007).String())
}

func TestItemClosed(t *testing.T) {
	assert.Equal(t, `CLOSED`, ItemClosed().String())
}
