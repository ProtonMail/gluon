package response

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSearch(t *testing.T) {
	assert.Equal(
		t,
		`* SEARCH 2 3 6`,
		Search(2, 3, 6).String(),
	)
}

func TestSearchEmpty(t *testing.T) {
	assert.Equal(
		t,
		`* SEARCH`,
		Search().String(),
	)
}

func TestSearchModSeq(t *testing.T) {
	assert.Equal(
		t,
		`* SEARCH 2 5 (MODSEQ 917162500)`,
		Search(5, 2).WithModSeq(917162500).String(),
	)
}

func TestSearchModSeqNotRenderedWithoutResults(t *testing.T) {
	assert.Equal(t, `* SEARCH`, Search().WithModSeq(917162500).String())
}

func TestSearchModSeqNotRenderedWhenZero(t *testing.T) {
	assert.Equal(t, `* SEARCH 2 5`, Search(2, 5).WithModSeq(0).String())
}
