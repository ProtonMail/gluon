package response

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestStatus(t *testing.T) {
	assert.Equal(
		t,
		`* STATUS "blurdybloop" (MESSAGES 231 UIDNEXT 44292)`,
		Status().
			WithMailbox(`blurdybloop`).
			WithItems(ItemMessages(231)).
			WithItems(ItemUIDNext(44292)).
			String(),
	)
}

func TestStatusHighestModSeq(t *testing.T) {
	assert.Equal(
		t,
		`* STATUS "blurdybloop" (UIDNEXT 4392 HIGHESTMODSEQ 7011231777)`,
		Status().WithMailbox("blurdybloop").WithItems(ItemUIDNext(4392), ItemHighestModSeq(7011231777)).String(),
	)
}
